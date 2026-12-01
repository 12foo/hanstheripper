# Design

This document describes the design of a home server that rips DVD and Blu-ray discs with
MakeMKV, transcodes the result with ffmpeg, and publishes it into a Jellyfin-compatible
library on NAS storage.

The sections describe the intended behaviour of the whole system. A section that is not
implemented yet says so, and the implementation status below records where the code stands.

## Purpose and scope

The intended use is that a person inserts a disc, the system does the rest, and the person
inserts the next disc. The system keeps a small amount of state in SQLite so that it can
resume after a restart, show progress in a web interface, and let the operator correct
metadata when automatic matching fails.

The system does the following things:

1. Receive a notification that a disc was inserted.
2. Identify the disc by content and analyze its titles.
3. Look up movie or show metadata and decide which title is which episode or which movie.
4. Rip the selected titles with MakeMKV.
5. Transcode each ripped title with ffmpeg.
6. Move the result into the movie or TV library folder and delete the working files.

The system keeps the disc record in the database after the files are gone, so that the same
disc is recognized if it is inserted again.

## Non-goals

The following are explicitly out of scope:

- Ripping audio CDs or data discs. These are recognized and rejected.
- Handling more than one optical drive at a time.
- Stitching content that spans multiple playlists or multiple discs.
- Managing the NAS itself. The NAS is assumed to be mounted by the operating system and to
  appear as an ordinary directory.
- Multiple users, permissions, or remote access. The web interface is for a single operator
  on the local network.
- Providing any clip-level editing. Output files are always complete movies or episodes.
- Ripping extras, trailers, and other bonus material. These titles are always ignored. There
  is no configuration option for them.

## Implementation status

The server starts, reads and writes its configuration, serves the interface, scans a disc,
and maps it by hand. A scan mounts the disc read-only, computes the identity hash from the
navigation files, runs `makemkvcon -r --minlength=0 info`, and writes the disc and its titles
to the database. Nothing looks the disc up in a metadata service: the operator says what the
disc holds, either a movie with one main feature, or a series with a season and one episode
per title. That decision is stored with a library path for every produced title, and the disc
becomes `ready`.

The stream decision is part of the mapping. The rule is generated from the configured
languages, the interface shows per track whether the rule keeps it, and a disc whose produced
titles would be ripped without audio stays in `needs_info` with the reason `stream_selection`.
No screen asks the operator to choose streams.

The interface shows the drive, the last scan, and every recorded disc with its titles,
durations, chapter counts, streams, and the decision that was made about them. It follows the
server through the event stream.

The rip stage is implemented. It writes the selection rule into the MakeMKV settings file under
`makemkv_home`, resolves the title index from a fresh info run by source file name, rips each
produced title into its own staging directory, verifies the duration with ffprobe, retries a
failure up to three times, waits when the staging disk is full, and ejects the disc when no rip
is left. Startup recovery puts a title that a shutdown interrupted back to pending.

The MakeMKV key is managed. A key entered as `makemkv_key` is written to `settings.conf` and
overrides the beta key. Without a configured key, the server fetches the current beta key from
the MakeMKV forum when MakeMKV rejects the stored key or reports that the evaluation period
expired, writes it to `settings.conf`, and retries the failed operation once. The fetches are
throttled, and a key that is accepted is not replaced.

The dashboard shows each produced title's rip, encode, and publish state and the progress of
a running rip or encode. A disc that is waiting for staging space is only reported in the
log so far.

The metadata lookup, the split and remap actions, the manual eject action, and the notes
field are not implemented; their endpoints answer 501. The split and remap actions are
deliberately not planned. The hook endpoint and the `hook` command exist; the udev rule that
calls them is not part of the repository.

## Terminology

- **Disc**: one physical disc, identified by a content hash. The record persists forever.
- **Title**: one entry in MakeMKV's title list. On DVD and Blu-ray this corresponds to a
  playlist (a PGC in DVD terms). A title is the unit that MakeMKV can rip.
- **Artifact**: one complete episode or movie that should exist in the library.
  In this design an artifact is always produced from exactly one title, so artifact and
  title are the same row in the database. The one exception is the manual split described
  later, where several database rows share one ripped file.
- **Play all**: a playlist that contains several episodes in sequence. It is an authoring
  artifact of the disc and is never published.
- **Segment map**: the list of media segments a playlist references. Two playlists with the
  same segment map contain the same content.

## Pipeline overview

```
udev hook or manual scan
        |
        v
   [analyze]  mount disc, hash it, read makeMKV info, query TMDB, assign episodes
        |
        +--> needs_info  (operator resolves mapping or stream selection)
        |
        v
   [rip]       one makeMKV process per title, one MKV file per title
        |
        +--> eject disc as soon as all rips are finished
        |
        v
   [encode]    one ffmpeg process per title, one output file per title
        |
        v
   [publish]   copy to the library path, then rename, then delete working files
```

Ripping and encoding are independent. While one disc is being encoded, the next disc can be
ripped. Both stages are driven by database state, so a restart at any point resumes where
the system left off.

## Disc identity

The identity of a disc is a single SHA-256 hash over the disc's navigation files, which are
not encrypted by CSS or AACS and can be read by mounting the disc read-only:

- DVD: every file in `VIDEO_TS` ending in `.IFO`.
- Blu-ray: `BDMV/index.bdmv`, `BDMV/MovieObject.bdmv`, and every file in `BDMV/PLAYLIST`
  ending in `.mpls`.

The hash is computed over the sorted list of `(relative path, SHA-256 of file content)`
pairs. The resulting hex digest is the primary key of the disc record. It does not change
when the disc is reinserted, it does not depend on the MakeMKV version, and it does not
require decrypting anything.

If mounting or hashing fails, the system still creates a disc record with a provisional
identifier built from the volume label and the current time. Such a disc goes to
`needs_info` with the reason recorded, and the operator can retry. There is no fallback
identity algorithm, no second fuzzy signature, and no notion of a fingerprint version.

If the computed hash already exists in the database, the existing record is reused. If that
record is `done`, the interface reports that the disc was already ripped and offers a forced
re-rip.

### Rejected alternative

An earlier draft used a structured fingerprint with component hashes, a version number, and
a separate fuzzy signature for suggesting matches. That is unnecessary. The navigation files
are small and their content is stable, so a single hash is enough, and a re-analysis can
simply recompute it.

## Analysis

Analysis is one job that runs while the disc is in the drive. It performs these steps in
order:

1. Mount the disc read-only and compute the disc hash.
2. Run `makemkvcon -r info` and parse the title list and the stream list per title. Keep the
   raw output in the log file for the disc.
3. Query TMDB once and store the result. For a movie this is the movie record. For a show
   this is the show record plus the episode list for the relevant season.
4. Assign a role, an episode number, and an output path to each title where the assignment
   is unambiguous.
5. Resolve the stream selection and check that it produces a usable result.
6. Set the disc state to `ready` if everything resolved, otherwise to `needs_info`.

Steps 3 to 6 are not implemented as written. A scan performs steps 1 and 2 and stops. Step 4
is what the operator does in the review form, step 5 is checked when the mapping is applied,
and step 6 follows from that check.

MakeMKV's own default title selection is never used. The system passes `--minlength=0` and
decides on its own which titles to rip. MakeMKV's defaults sometimes select a play-all
playlist on television discs, and its title indices are not stable across versions or
settings.

MakeMKV title indices are never used as identifiers. The source file name that MakeMKV
reports for a title (the playlist name on Blu-ray, the PGC identifier on DVD) is used
instead, because the indices shift when the minimum title length setting changes.

Mounting goes through udisks (`udisksctl mount -b <device> --options ro`), which needs no
root-owned helper when the operator's session is allowed to manage removable media. The
mount is held only while the navigation files are read for the hash; MakeMKV reads the block
device directly. A device that is already mounted is used where it is and left mounted
afterwards, so an operator's own mount is not disturbed.

A scan request that arrives while a rip is running is dropped rather than queued. The disc
being ripped has already been scanned and cannot change while it stays in the drive, so
waiting for the rip would only delay the scan until it could say nothing new. A scan that is
already running when a rip starts still holds the drive, and the rip waits for it.

## Metadata lookup

TMDB is queried once per disc during analysis, and once per show season. Results are stored:

- `discs.tmdb_json` holds the raw response for the movie or for the disc's parent record.
- `shows` holds one row per show, reused by every disc of that show.
- `seasons` holds one row per `(show, season)` with the episode list, including episode
  titles and runtimes. Every disc of the same season reuses this row, so a ten-disc season
  results in one season request rather than ten.

There is a manual refresh action per disc that repeats the lookup and replaces the stored
data.

## Choosing the main feature and episodes

### Manual mapping

The metadata lookup is not implemented, so mapping is manual. The review view asks what the
disc holds and turns the answer into the rows the rest of the pipeline reads.

The first question is the kind. A movie disc needs a title, a year, and exactly one main
feature; every other title on it is ignored. A television disc needs a series name, a year, a
season, and at least one title with an episode number; a title with no episode number is
ignored. An episode may carry a title, which is optional and reaches the library path. With
no metadata there is nothing to fill it from.

The year is required for both kinds, and the paths always carry it. Jellyfin uses the year to
tell a remake from the original, and a template that sometimes emits a year would place the
same work in two directories depending on what the operator typed. For a series the year is
the year the show started, not the year the episode aired.

The form is prefilled, and the operator corrects what the suggestion got wrong:

- Movie: the longest title is suggested as the main feature, everything else as ignored.
  Ties go to the first title in source file name order, so two scans of one disc suggest the
  same thing.
- Television: titles shorter than `min_title_seconds` are suggested as ignored. Of the rest,
  a play-all (a title whose segment set is a strict superset of another title's segment set)
  and a duplicate (a title whose segment set equals one that was already kept) are ignored,
  and the remaining titles are numbered from one in source file name order.

Those two segment rules are applied to the candidates only, and only when the report carries
segment maps. A title whose report has no segment map takes part in no comparison, because an
empty set would look like a subset of everything.

Applying the mapping sends the whole decision at once and stores it in one transaction: the
disc fields, the role, episode number, episode title, and library path of every title, and
the disc state. A decision for some titles and not others would leave a disc that looks
resolved while a title is still undecided, so an incomplete decision is rejected instead of
stored. It is rejected while any title has left the pending state as well, because a rip that
has already happened cannot be redirected to a different library path.

### Identifying the work

The volume label and, on Blu-ray, the disc name from `BDMV/META/DL/*.xml` are used only as
candidate generators for the TMDB search. Both are stored in the disc record for display and
are never treated as authoritative.

On Blu-ray the disc name is tried first, because it is authored text rather than a filesystem
constraint. The volume label is tried second. DVD labels are frequently generic (`DVD_VIDEO`,
`NEW`, `UNTITLED`, empty, or a date), so a check for generic labels skips label-based
matching for those discs, and they go straight to review.

Neither source is part of the disc identity hash. The same content can carry different labels
across regions and pressings, and including the label would create a second disc record for
content the system has already processed. If a distinction between pressings with identical
playlist structure ever matters, the list of content file sizes (`.m2ts` or `.vob` sizes) is
the component to add, not the label. That is not done in the current design.

### Movies

The longest title on the disc is treated as the main feature if all of these hold:

- It is at least 1.3 times as long as the second longest title.
- Its duration is within 10 percent of the TMDB runtime.
- The TMDB result came from a title and year match, not from a loose title-only search.

Otherwise the disc goes to `needs_info` with the titles listed and their durations, and the
operator picks the main feature.

All other titles are set to `ignore`. Extras, trailers, and similar material are never
ripped.

### Television

The first problem is identifying the show and season. This uses the candidate sources
described above, confirmed against TMDB by episode count and runtimes. If no candidate
matches, the disc goes to `needs_info` and the operator searches by name.

The second problem is ordering the episodes. The rules are:

1. Take all titles that are at least as long as the configured minimum title length.
2. Remove play-alls: any title whose segment set is a strict superset of another title's
   segment set.
3. Remove duplicates: titles with an identical segment set to an already kept title.
4. Order the remaining titles by source file name.
5. Match their durations against the episode runtimes stored for that season, allowing a
   tolerance of 3 minutes or 8 percent.
6. Assign episode numbers starting after the highest episode number already assigned to that
   show and season.

The assignment is applied automatically only if every remaining title matched exactly one
episode and the count is consistent. Otherwise the disc goes to `needs_info` with the titles
ordered and pre-filled, and the operator confirms or corrects.

Step 6 has a known weakness: if the discs of a season are inserted out of order, the episode
numbers will be wrong. This is accepted for now. The fix is the remap action described under
publishing, which renames already published files without re-encoding.

### Play-all discs

Some discs do not contain separate per-episode playlists. The disc is authored as one
continuous program and the episode boundaries exist only as chapter marks. On such a disc
MakeMKV reports a single long title, and there is nothing to map to individual episodes.

This case is not resolved automatically. If the analysis finds exactly one candidate title
whose duration is close to the sum of the remaining episode runtimes, the disc goes to
`needs_info` with the reason `single_long_title`. The only supported outcome for such a disc
is the split action described below, which produces one file per episode. Publishing the long
title as a single file is not supported, because the target library always contains complete
individual episodes.

### Rejected alternative

An earlier draft modelled the disc as a tree of disc, artifact, and title, where an artifact
could consist of several titles with chapter ranges. That was dropped once it was decided
that the library only ever contains complete episodes and movies. With that
constraint an artifact is one title, and the tree collapses into a single table. The split
case is handled with a small special case instead of a general data model.

## Stream selection

Stream selection happens at rip time, so that MakeMKV writes only the audio and subtitle
tracks that the configured policy wants. This reduces staging space and rip write time.

MakeMKV has no command-line option for selecting streams within a title. Selection is
controlled by the `app_DefaultSelectionString` setting in `settings.conf`, which MakeMKV
reads from `$HOME/.MakeMKV/settings.conf`. The server writes that file from its own
configuration and points the MakeMKV process at the directory by setting `HOME`.

The rule is generated from the configuration, always keeps untagged tracks, and always keeps
forced subtitles:

```
+sel:all,
-sel:audio&!(eng|ger)&!(nolang),
+sel:audio&(nolang),
-sel:sub&!(forced)&!(eng|ger)&!(nolang),
+sel:sub&(forced),
+sel:sub&(nolang)
```

The clauses select everything first and then remove what the policy does not want, with the
protection clauses last, because MakeMKV applies the clauses in order and the last clause that
matches a track decides it. An earlier draft protected untagged tracks and forced subtitles
before the removal clause, which under that rule order would have dropped a forced subtitle in
a language the configuration does not list. Written this way, a wrong assumption about the
order keeps too much rather than too little, which the pipeline tolerates.

Language codes are normalized before the rule is written, because discs use both `ger` and
`deu`, both `fre` and `fra`, and similar variants.

The rule keeps what it can and the rip proceeds with what the disc has. A language the disc
does not carry is simply not selected; the disc is not sent back to the operator for a stream
decision it cannot make. The one case that stops the mapping is a title whose rule keeps no
audio track at all, because every encoded file must carry audio. Such a disc goes to
`needs_info` with the reason `stream_selection`, and the message names the languages the disc
carries and the languages the configuration asks for. The operator adds a language to
`audio_langs` and applies the mapping again; nothing was ripped, so the disc does not have to
be reinserted, and every later disc gets the corrected rule.

The kept set is not stored. The API computes, per track, whether the rule keeps it, from the
stored MakeMKV report and the configuration in force, every time a disc is read. That is what
the interface shows before ripping, and it stays correct when the language list changes. It
also means the rip stage must check the rule again for the disc it is about to rip, rather
than trusting what was stored.

The rule prunes by language only, never by channel layout or codec. The audio target
resolution in the encode stage needs several source tracks to work with, for example a
lossless 5.1 track and a native 2.0 track in the same language, and it cannot use tracks that
were never ripped.

Discs often carry a lossy 5.1 compatibility track next to the lossless 5.1 track. Both survive
language pruning, and the encode stage ignores the lossy one, so some staging space is paid
for a track that is never used. Removing it would need codec-aware selection in the MakeMKV
rule. That is not implemented.

The configuration option `rip_all_streams` overrides the rule with `+sel:all` for every disc.
There is no per-disc option: it existed to let the operator widen the selection for one disc
while reviewing that disc's streams, and the operator no longer reviews streams.

### Rejected alternative

Ripping all streams and pruning in ffmpeg was considered. It would keep every decision on the
command line, and since audio is interleaved with video in the same container file, it costs
mostly staging space rather than rip time. It was rejected as the default because the
staging savings are free and the case where the decision must be revised is rare. The
escape hatch above covers that case without changing the default.

## Data model

Three tables plus a small settings-free configuration file. No event table, no job table, no
lease table.

```sql
-- One row per physical disc. Deleted only by the delete action.
CREATE TABLE discs (
    id               TEXT PRIMARY KEY,   -- SHA-256 hex, or provisional id
    format           TEXT NOT NULL,      -- dvd | bluray | unknown
    label            TEXT,
    state            TEXT NOT NULL,      -- analyzing | needs_info | ready | active | done | error
    state_reason     TEXT,               -- e.g. mapping, stream_selection, single_long_title
    kind             TEXT,               -- movie | tv | unknown
    title            TEXT,
    year             INTEGER,
    tmdb_id          INTEGER,
    tmdb_json        TEXT,
    show_id          INTEGER REFERENCES shows(id),
    season           INTEGER,
    selection_rule   TEXT,               -- rule string used for this disc
    last_seen_at     TEXT,
    analyze_attempt  INTEGER NOT NULL DEFAULT 0,
    analyze_error    TEXT,
    analyze_log_path TEXT,
    notes            TEXT,
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

-- One row per show, shared by all its discs.
CREATE TABLE shows (
    id        INTEGER PRIMARY KEY,
    name      TEXT NOT NULL,
    year      INTEGER,
    tmdb_id   INTEGER UNIQUE
);

-- One row per show season, shared by all discs of that season.
CREATE TABLE seasons (
    id           INTEGER PRIMARY KEY,
    show_id      INTEGER NOT NULL REFERENCES shows(id),
    season       INTEGER NOT NULL,
    episodes_json TEXT NOT NULL,
    fetched_at   TEXT NOT NULL,
    UNIQUE(show_id, season)
);

-- One row per complete artifact: one movie or one episode.
CREATE TABLE titles (
    id             INTEGER PRIMARY KEY,
    disc_id        TEXT NOT NULL REFERENCES discs(id),
    source_file_name TEXT NOT NULL,     -- playlist or PGC name reported by MakeMKV
    duration_ms    INTEGER NOT NULL,
    size_bytes     INTEGER,
    role           TEXT NOT NULL,       -- main | episode | ignore | unknown
    episode        INTEGER,
    episode_title  TEXT,                -- optional, entered by the operator
    info_json      TEXT,                -- MakeMKV report: chapters, segments, streams
    config_json    TEXT,                -- only used by split rows: source title and trim range

    rip_state      TEXT NOT NULL,       -- pending | ripping | ripped | failed | skipped
    rip_attempt    INTEGER NOT NULL DEFAULT 0,
    rip_error      TEXT,
    rip_log_path   TEXT,
    rip_path       TEXT,
    streams_json   TEXT,                -- ffprobe output of the ripped file

    pub_state      TEXT NOT NULL,       -- pending | encoding | encoded | publishing | published | failed | skipped
    pub_attempt    INTEGER NOT NULL DEFAULT 0,
    pub_error      TEXT,
    pub_log_path   TEXT,
    out_path       TEXT,                -- final library path, computed before encoding
    published_path TEXT,

    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);

CREATE UNIQUE INDEX titles_out_path
    ON titles(disc_id, out_path) WHERE out_path IS NOT NULL;
```

Notes on the schema:

- `out_path` is computed during mapping, before anything is ripped or encoded, so the
  interface can show where the file will end up. The unique index catches two titles being
  mapped to the same output file.
- `published_path` is kept because the remap action renames published files in place.
- `streams_json` is the result of `ffprobe` on the ripped file, not the MakeMKV report. It
  describes what actually exists, and it is what the encode stage reads, so a re-encode does
  not have to probe the rip again.
- `info_json` holds the MakeMKV report for the title, so that the interface can show the
  chapters, the segment map, and the streams of a scanned disc without reading a log file.
  The MakeMKV title index inside it is only ever valid for the run that produced it.
- There is no separate artifact record. A title with `role = 'ignore'` is a title that can be
  ripped but is never published; a title with any other role is an artifact.
- `episode_title` holds what the operator typed in the review form. Nothing looks it up, and
  it is empty unless they filled it in, in which case the file name ends after the episode
  number.
- `shows` and `seasons` are only written by a metadata lookup, which does not exist yet. Until
  then a manually mapped television disc carries the series name, the year, and the season on
  its own row. The consequence is that the discs of one season do not know about each other,
  which is why the episode numbers of a hand-mapped season are corrected by hand.
- There is no per-disc stream override column. The rule comes from the configuration for every
  disc, and the absence of a column is what keeps it that way.

## State machines

Two independent state machines, one per stage, plus a coarse disc state for list rendering.

### Rip state

`pending -> ripping -> ripped`

Failure goes to `failed` with an error message and a log path. `skipped` is used for titles
with `role = 'ignore'`.

### Publish state

`pending -> encoding -> encoded -> publishing -> published`

Failure goes to `failed`. `skipped` is used for titles with `role = 'ignore'`. A failed
attempt that will be retried puts the title back to `encoded`, not to `pending`, so a repeated
publish never encodes the file again. Encoding and publishing share the `pub_attempt` column;
the encode resets it when it succeeds, so each half is allowed three attempts of its own.

Encoding may only start when `rip_state = 'ripped'`. Publishing may only start when
`pub_state = 'encoded'`. Nothing else links the two machines.

### Disc state

The disc state is derived and stored as a column for cheap list rendering. It is recomputed
by the single function that changes a title state, so it never diverges.

- `analyzing`: analysis is running or waiting.
- `needs_info`: a human decision is required. `state_reason` says which one.
- `ready`: analysis is complete, nothing has started.
- `active`: at least one title has not reached a terminal state.
- `done`: every title is `published` or `skipped`. A `failed` title prevents this state until
  the operator retries it or deletes the disc, because the staging directory is deleted when
  the disc reaches `done`.
- `error`: the disc could not be analyzed after retries, or the disc cannot be read.

## Scheduling

All work is selected by querying the database. There is no queue table and no separate job
record.

Three loops:

- **Rip loop, one worker.** Claims the oldest title with `rip_state = 'pending'` and
  `role != 'ignore'` that belongs to the disc currently in the drive, and only if the
  staging disk has enough free space. Ripping is serial because the drive is a single
  resource.
- **Encode loop, `encode_workers` workers, default 1.** Claims the oldest title with
  `rip_state = 'ripped'` and `pub_state = 'pending'`.
- **Publish loop, one worker.** Claims the oldest title with `pub_state = 'encoded'`.

Every claim is a conditional update, for example:

```sql
UPDATE titles SET rip_state = 'ripping', rip_attempt = rip_attempt + 1
WHERE id = ? AND rip_state = 'pending';
```

The number of affected rows tells the worker whether it actually acquired the item. This is
the entire concurrency control. With a single process and SQLite in WAL mode with a busy
timeout, it is sufficient.

Workers do not rely on polling alone. Every state change signals the in-process workers, and
each worker also wakes on a thirty-second ticker. The signal makes the normal path immediate;
the ticker is the fallback for a row that was changed outside this process or that a crash
left behind.

### Startup recovery

A shutdown or a crash can leave rows in a running state. Before any worker starts, the server
performs one recovery pass.

A title in `ripping` or `encoding` goes back to `pending`. The attempt counter was already
incremented when the row was claimed, so the three-attempt limit still applies and a title
that keeps killing the process ends up `failed` instead of looping forever.

A title in `publishing` is not reset blindly, because the rename that makes it visible may
already have happened. The publish stage uses a deterministic temporary name built from the
output path and the title id. Recovery uses the presence of the two files to decide what is
left to do. If the destination exists and the temporary name does not, the publish finished.
If both exist, the copy finished and only the rename is missing. If only the temporary name
exists, the copy is incomplete and is repeated. If neither exists, the publish starts over.

The disc currently in the drive is tracked in memory, set during analysis and cleared when
the disc is ejected. After a restart, a startup scan re-detects whatever disc is present.

Ejection happens as soon as no title of the disc has `rip_state` in `pending` or `ripping`.
Encoding continues in the background, so the operator can insert the next disc.

## Rip stage

The title index that analysis recorded is not used to rip. Before the first rip of a disc,
the server runs the info pass again and builds a map from source file name to index for the
disc that is actually in the drive. Title indices shift when the minimum title length setting
or the MakeMKV version changes, while the source file name does not. A source file name that
appears twice fails the rip with an error that names it, instead of picking one of the two.

Each title rips into its own directory, so the file MakeMKV writes is unambiguous even though
MakeMKV chooses the file name itself. For each title, the server runs MakeMKV once:

```
HOME=<makemkv-config-dir> makemkvcon -r \
    --messages=<log> --progress=-same --minlength=0 \
    mkv dev:/dev/sr0 <title_id> <staging>/<disc_id>/titles/<title_id>
```

The result is one MKV file per title. The file is recorded in `rip_path`.

The rip is verified before the title is marked `ripped`: `ffprobe` is run on the file and its
duration is compared with the duration MakeMKV reported for the title, with a tolerance of
1 percent. A mismatch is treated as a failed rip, which catches truncated files before
encoding time is spent on them.

The staging layout is `staging/<disc_id>/titles/<title_id>/` for rips and
`staging/<disc_id>/out/` for encoded files.

## Encode stage

Each title is encoded with exactly one ffmpeg invocation with exactly one input file. The
output contains one video stream, the subtitle tracks that survived the rip, and one audio
track per configured target for each kept language.

The video is chosen from a fixed table of formats, and the audio is described by settings.
Both are turned into flags by the encoder, which is what lets it reason about the result: it
knows whether the picture may be filtered and how tall it is allowed to become.

```toml
[encode]
custom_args = []        # non-empty: replaces every generated content argument

[encode.video]
format = "hevc-quality" # one of the formats the encoder offers
```

A format is a tuple of four things: an ID, the video flags, a height cap, and the flags that
scale the picture down to that cap. The table is hardcoded in the encoder, because it is
ffmpeg argument data and nothing else; the configuration file only names a format. The
formats in the table are H.265 and H.264 at a constant quality, each with and without a
1080p cap, and a `copy` format that carries the source picture unchanged.

The height cap is information rather than a flag: the scaling arguments carry the concrete
height. A source that is not taller than the cap is encoded as it is, so the decision needs
neither an ffmpeg run nor any parsing of the arguments. It is a pure function of the source
height that `ffprobe` reported and the cap, and it returns either the cap or nothing. The
filter is `-vf scale=-2:{height}`: the width is left to ffmpeg so that the aspect ratio
survives and the width comes out even, which 4:2:0 encoding requires. A format must not have
a cap without scaling arguments or scaling arguments without a cap, and the `copy` format has
neither, because ffmpeg cannot filter a stream it copies.

`custom_args` is the escape hatch, for the cases no format covers. The editor keeps it
folded behind a warning line while it is empty, so that a box nobody needs does not invite
filling it by accident, and shows it open with the warning visible once it is used. A
non-empty list is the whole encode argument list: the format, the audio flags, and the
subtitle arguments are all dropped. The encoder still adds the arguments that no argument
list can do without, namely the input, the trim, the chapter mapping, the progress output,
and the output path. The list is otherwise opaque, so the only rule that can be enforced for
it is that it must not open its own input.

The `[encode.hardware]` table is reserved for hardware-accelerated encoding. Nothing reads it
yet, and `enabled = true` is rejected: a configuration file must not claim an acceleration
the program does not perform. The fields are there so that adding support later is a code
change and does not change the file format again.

The audio is described the same way, as a set of targets rather than an argument list. The
configuration declares the audio formats that must be present in the finished file, so that
Jellyfin and Plex do not have to transcode on the fly for the devices the operator actually
uses:

```toml
[[audio_targets]]
codec    = "aac"
channels = 2
bitrate  = "192k"
default  = false
title    = "Stereo"

[[audio_targets]]
codec    = "ac3"
channels = 6
bitrate  = "640k"
default  = true
title    = "5.1"
```

The audio arguments are generated from the stream list that `ffprobe` reports for the ripped
file, not from the indices that MakeMKV reported, so a disc with an unexpected stream order
degrades into a correct result instead of a broken one. For each kept language and each
target, the source track is chosen as follows:

1. A track in that language whose channel count equals the target's. This matters for stereo:
   a native 2.0 mix is generally better than a downmix of the 5.1, and most discs ship one.
2. Otherwise the track with the highest channel count in that language. If it has more
   channels than the target it is downmixed; if it has fewer it is encoded at its own layout
   and a warning is recorded. Channels are never invented, because a 5.1 track produced by
   upmixing a mono source is worse than a 2.0 track that the receiver spreads.
3. If two candidates tie, the lossless one wins, since the audio is re-encoded anyway.

Subtitles are not configured. Every subtitle stream whose language matches one of the kept
audio languages is copied into the output, and a language without such streams contributes
none. Text subtitles cost almost no space, and a file without subtitles in a language it has
audio for is a worse file for no gain. The rip still decides which subtitle streams exist:
the language list for subtitles filters them before the encode sees them.

The generated command for one kept language with both targets:

```
ffmpeg -nostdin -y -i {in} [-ss {start} -t {duration}] \
       -map 0:v:0 [-vf scale=-2:{height}] -c:v libx265 -crf 22 -preset medium \
       -map 0:a:0 -c:a:0 aac -ac:a:0 2 -b:a:0 192k \
         -metadata:s:a:0 language=eng -metadata:s:a:0 title=Stereo -disposition:a:0 0 \
       -map 0:a:0 -c:a:1 ac3 -ac:a:1 6 -b:a:1 640k \
         -metadata:s:a:1 language=eng -metadata:s:a:1 title=5.1 -disposition:a:1 default \
       -map 0:s? -c:s copy \
       -map_chapters {0|-1} -progress pipe:1 -nostats {out}.tmp.mkv
```

The example uses the default H.265 format without a cap, so the bracketed scaling filter is
absent. With a format that has a cap, the filter is present when the source is taller than
the cap and `{height}` is the value the scaling decision returned; otherwise the video flags
are unchanged. With `copy` they become `-c:v copy`. With `custom_args` set, the video, audio,
and subtitle groups are the operator's list; the rest of the line stays.

Exactly one target may set `default = true`; a configuration with zero or several defaults
is rejected at startup. With several kept languages the full target set is produced for each
language, ordered by language preference and then by the order of the targets.

Rules that are enforced at startup rather than assumed:

- `encode.video.format` is the ID of one of the formats the encoder offers. A stale ID from
  an older version is rejected rather than silently falling back.
- Every format in the table has either both a height cap and scaling arguments or neither,
  and a cap is even. The table is covered by a test, because it is code and not input.
- `custom_args` may not contain its own `-i`. The single input is always `{in}`.
- `enabled = true` in `[encode.hardware]` is rejected, since hardware encoding is not
  implemented.
- Trims use `-ss` before `-i` and `-t` for the duration. `-to` is not used because its
  interpretation relative to an input seek is easy to get wrong.
- `-map_chapters 0` is used for full-length titles so chapters survive the transcode.
  `-map_chapters -1` is used for split rows, because ffmpeg keeps the source chapter list
  with original timestamps, which is wrong after a trim.
- The output is written to a temporary file and renamed only after the encode succeeds.

The encode is verified with `ffprobe`:

- The output duration matches the expected duration (the title duration, or the trim duration
  for split rows) within 1 percent.
- The output contains a video stream. With a format it also has the height the scaling
  decision produced: the cap when the source was taller, the source height otherwise.
- The output contains one audio track per kept language and target combination, with the
  declared codec and language. A channel count difference is a warning rather than a failure,
  because a mono source legitimately produces fewer channels than requested.
- Every subtitle stream that was copied is still a subtitle stream of the output.
- If the source had chapters and the output has none, a warning is written to the log. Chapter
  loss is acceptable; a silent or truncated file is not.

With `custom_args` the encoder cannot know the codec, the height, or the track set of the
result, so the codec, height, and audio checks are skipped and recorded as skipped in the
log. The duration, the presence of a video stream, and the chapter warning still apply.

Progress is read from ffmpeg's `-progress` output. The percentage is the reported output time
divided by the expected duration. Because one run belongs to one title row, progress is
attributed to that row without any inference.

## Split action

The split action exists only for the case described under play-all discs, where a single
title contains several episodes and no separate playlists exist.

The operator selects the source title and the number of episodes, and the system creates
additional title rows that share the source title's file:

- The source row keeps its rip and appears in the database as usual.
- Each additional row references the same file through `config_json`, which holds the source
  title and a trim range, and has `rip_state = 'ripped'` from the start.
- Each row is encoded by its own ffmpeg invocation with its own trim, so the one-input rule
  still holds.
- Chapter boundaries come from `ffprobe` on the ripped file. If the chapter count does not
  match the number of episodes, the operator adjusts the boundaries in the interface.

The source file is removed with the rest of the staging directory when the disc reaches
`done`.

## Publishing

Output paths follow Jellyfin conventions and are built from the configured library roots.

- Movie: `<movies_root>/<Title> (<Year>)/<Title> (<Year>).mkv`
- Episode: `<tv_root>/<Show> (<Year>)/Season <NN>/<Show> - S<NN>E<NN> - <Episode Title>.mkv`

All names pass through a single sanitizing function that removes characters that are illegal
on SMB shares, collapses whitespace, strips leading and trailing dots and spaces, and enforces
a length limit. Leading dots are stripped as well because a name that starts with one is a
hidden file on Unix and is skipped by the scanner, and a film title may legitimately start
with an ellipsis. A name that sanitizes to nothing becomes a fixed placeholder instead of an
error. The function has tests with fixed expected output.

A path component is limited to 120 runes, and a file name built from several parts to 200
bytes, so that a long show name and a long episode title cannot exceed what a filesystem or
an SMB share accepts.

Publishing one file works like this:

1. Create the target directory if it does not exist.
2. Copy the encoded file to the target directory under a deterministic temporary name built
   from the output path and the title id, so that startup recovery can tell a half-finished
   copy from a file that was already in the library.
3. Flush the file to disk.
4. Rename the temporary name to `out_path`. This is the atomic step.
5. Record `published_path`.
6. Delete the encoded temporary file. Rip files are not deleted here.

If a file already exists at `out_path`, the title is not overwritten. The title fails with a
`collision` error and the operator decides what to do with the existing file. Retrying
cannot help while it is there. The check happens when the publish is claimed, not at the
end, so the failure appears while the operator is still able to correct the mapping.

When the disc reaches `done`, the whole staging directory for that disc is removed, including
the rips and the logs. A crash between the last publish and that removal leaves the directory
behind, so the publish stage also removes the staging directories of discs that are already
`done` when it starts. `failed` is not terminal for this purpose: a disc with a failed title
stays in `active` until the operator retries the title or deletes the disc. This keeps the
rip available for recovery while the disc is still being processed.

The remap action is not planned. A published file whose name is wrong is moved by hand, and
the disc record is deleted if the disc has to be produced again.

## Failure handling and backpressure

- Each stage allows three attempts. After that the title is marked `failed` with a message
  and the path to its log. Retrying a failed title resets the stage that did not finish and
  gives it a fresh set of attempts; which stage is reset follows what is still on disk, so a
  publish that failed after a successful encode copies the file again instead of encoding
  it. A disc-level retry resets every failed title of that disc.
- Deleting a disc removes its titles, the disc record, and the staging directory, so the
  same disc can be scanned and mapped again from scratch. Files that were already published
  stay in the library. A disc with a title that is ripping, encoding, or publishing cannot
  be deleted.
- Every external process runs with a timeout and in its own process group. On timeout the
  group is killed. A scratched disc can make MakeMKV hang, and an unattended pipeline must
  not stall on it.
- Before a rip is claimed, the server checks free space on the staging filesystem. If there
  is not enough space for the disc's largest title plus a margin, the rip loop does nothing.
  The interface shows that the disc is waiting for space. This is the only backpressure
  mechanism. The margin is a fixed 2 GiB, because the encoded output and the container
  overhead are not known before the rip; it is not a configuration option.
- If the disc cannot be read at all, the disc goes to `error` and the drive is not ejected,
  so the operator can retry.

## Configuration

One TOML file, read at startup. The file is optional: when it is missing, the server starts
from built-in defaults and writes nothing until the editor saves. Running the binary with no
arguments starts the server, so a fresh copy needs no initialization step.

The configuration file and every writable directory live beside the executable:
`hanstheripper.toml`, `hanstheripper.db`, `staging/`, `makemkv/`, `completed/movies`, and
`completed/tv`. A path passed with `-config` can point anywhere, which is what a system
service does with a file under `/etc`.

The optical drive is named by `device`. Like `db_path` it is read once at startup, because
the device is opened once; changing it requires a restart. The command-line flag `-device`
overrides the file for one run.

A missing TMDB API key does not prevent startup. The key is needed only when a disc has to
be identified, and the interface reports the problem there.

The MakeMKV key is optional as well. `makemkv_key` holds a key the operator entered, and it
overrides the beta key the pipeline can fetch. When `makemkv_key` is empty, MakeMKV uses the
key already in `settings.conf`, which may be a key the operator put there or a beta key a
previous job fetched. If MakeMKV reports that the key is invalid or that the evaluation
period has expired, the server fetches the current beta key from the MakeMKV forum, writes it
to `settings.conf`, and retries the failed info or rip once. A fetch is not repeated more than
once every five minutes, and a configured key is never replaced automatically. The forum is
not contacted while the key in force is accepted.

The web interface can read and write the file, but the running process keeps the
configuration it started with. A saved change is reported as requiring a restart; there is
no live reload.

The editor never receives the TMDB or MakeMKV key. The API reports only whether a key is
stored, and an empty field in the editor means that the stored key is kept. The other values
are sent as they are.

The example below describes a system installation with a NAS. A default installation, with
no file at all, uses the paths beside the executable instead.

```toml
device        = "/dev/sr0"
db_path       = "/var/lib/hanstheripper/hanstheripper.db"
staging_dir   = "/var/lib/hanstheripper/staging"
movies_root   = "/mnt/nas/movies"
tv_root       = "/mnt/nas/tv"
makemkvcon    = "/usr/bin/makemkvcon"
makemkv_home  = "/var/lib/hanstheripper/makemkv"
makemkv_key   = ""
ffmpeg        = "/usr/bin/ffmpeg"
ffprobe       = "/usr/bin/ffprobe"
tmdb_api_key  = "..."

min_title_seconds = 600
encode_workers    = 1
rip_all_streams   = false

audio_langs    = ["eng", "ger"]
subtitle_langs = ["eng", "ger"]

# Each external process runs with its own timeout and its own process group.
probe_timeout  = "2m"
info_timeout   = "5m"
rip_timeout    = "6h"
encode_timeout = "8h"

[encode]
custom_args = []

[encode.video]
format = "hevc-quality-1080p"

# Reserved; nothing reads these fields yet.
[encode.hardware]
enabled = false
device  = ""

[[audio_targets]]
codec    = "aac"
channels = 2
bitrate  = "192k"
default  = false
title    = "Stereo"

[[audio_targets]]
codec    = "ac3"
channels = 6
bitrate  = "640k"
default  = true
title    = "5.1"
```

## Hooks and disc insertion

The udev rule does as little as possible. It calls the server binary with a `hook` argument,
which sends a POST request to `POST /api/hook/disc-inserted` with the device path:

```
SUBSYSTEM=="block", KERNEL=="sr0", ACTION=="change", \
  RUN+="/usr/local/bin/hanstheripper hook %k"
```

The device is not necessarily ready when the event fires, so analysis retries the mount and
the MakeMKV info call with backoff for a short period before treating it as a failure.

The server also scans the drive at startup, so a disc that is already inserted when the
service starts is handled. There is a manual scan action in the interface as well.

Data CDs, audio CDs, and other non-video media are rejected during analysis and reported in
the interface without creating a disc record.

## API and interface

The server is one Go binary with the compiled frontend embedded. When a directory named
`frontend` sits next to the executable, its files are served instead of the embedded copy,
file by file, so the interface can be edited without a rebuild. The embedded copy stays as
the fallback for every file the directory does not contain. SQLite runs in WAL mode with a
busy timeout, and writes are serialized.

Endpoints:

```
GET    /api/drive                   drive state, the last scan, and its error
GET    /api/config                  configuration as the editor sees it
PUT    /api/config                  validate and write the configuration file
POST   /api/hook/disc-inserted
POST   /api/discs/scan
GET    /api/discs?state=            list, with derived progress summary
GET    /api/discs/{id}              disc detail with titles
GET    /api/discs/{id}/mapping      suggested mapping for the review form
PUT    /api/discs/{id}/mapping      apply the whole mapping of one disc
GET    /api/discs/{id}/log          analysis log
PATCH  /api/discs/{id}              notes
POST   /api/titles/{id}/split       create split rows
POST   /api/titles/{id}/retry       retry one failed title
POST   /api/discs/{id}/retry        retry every failed title of a disc
POST   /api/discs/{id}/remap
POST   /api/discs/{id}/eject
DELETE /api/discs/{id}              delete the record and any working files
GET    /api/events                  server-sent events for state changes and progress
POST   /api/dev/simulate-disc       development only, injects a fake disc
```

The frontend is a Mithril application with four views:

- **Dashboard**: drive state, the current disc, per-title rows for that disc with rip,
  encode, and publish state and progress, staging disk free space, and the retry and delete
  actions of each disc.
- **Review**: discs in `needs_info` with the reason, the prefilled mapping, the streams the
  configuration selects, and the form that applies the mapping.
- **History**: finished discs, with their published files.
- **Configuration**: the editor for the TOML file. It shows whether a restart is required
  and lists the validation problems from the server instead of accepting a file that would
  not start.

Roles and episode numbers are only set through `PUT /api/discs/{id}/mapping`, never one
field at a time. A mapping that is written incrementally would leave the disc with a library
path for one title and no decision for another, and it would make a form that was sent twice
behave differently from a form that was sent once.

Progress arrives over the event stream and is throttled to one update per second.

Shutting down has to cancel the event streams explicitly. `http.Server.Shutdown` stops
accepting connections and waits for the requests that are still running, but it does not
cancel their contexts, and a stream has no reason of its own to end. The handler therefore
watches a shutdown signal from the process and returns when it fires; without that, every
browser with the interface open keeps the server from stopping until the shutdown deadline
and turns a clean stop into an error.

## Testing

- Fake `makemkvcon`, `ffmpeg`, and `ffprobe` executables behind a runner interface, so the
  whole pipeline can be exercised without a drive.
- Recorded robot-mode `info` output used as fixtures for the parser, including a disc with a
  play-all and duplicate playlists.
- Fixed expected output for the naming and sanitizing functions.
- Tests for the two mapping rules using recorded durations.

## Decisions and rejected alternatives

Recorded so that a later reader does not reopen a question whose reasoning is already known.

- **Disc identity is one content hash.** Rejected: structured fingerprints, version numbers,
  and a fuzzy secondary signature. The navigation files are small and stable, so one hash is
  enough.
- **One table for artifacts.** Rejected: a disc/artifact/title tree with chapter ranges.
  Because only complete artifacts are ever published, an artifact is one title. The rare
  exception is handled by split rows sharing a ripped file.
- **Two state columns on one row.** Rejected: a job table with rows per stage. Two columns
  give the same resumability with less machinery, and the per-title row is what the operator
  looks at.
- **Per-file publishing.** Rejected: staging into a directory and swapping it in at the end.
  Television seasons share one directory across discs, so a directory-level swap is not
  possible, and per-file publishing lets the library grow while a disc is still encoding.
- **Stream selection at rip time, by language only.** Rejected: ripping everything and
  pruning in ffmpeg as the default. Selection at rip time saves staging space at no cost in
  drive time. Pruning by channel layout or codec is also rejected, because the audio targets
  need several source tracks to choose from. The per-disc `rip_all_streams` option remains as
  an escape hatch.
- **Audio formats are declared, not copied.** The configuration lists the audio formats that
  must exist in the finished file, and the encode stage builds one track per target for each
  kept language. Rejected: one fixed audio format for every file, because the operator's
  devices differ, and rejected: copying the source audio, because it leaves the library with
  a mix of formats that some clients cannot play directly.
- **Extras are never ripped.** Rejected: an `off | always | ask` setting. Extras add drive
  time, have no good Jellyfin location on television discs, and almost never carry usable
  names.
- **The staging directory is deleted when the disc reaches `done`.** Rejected: deleting each
  rip as soon as its output is published. Deleting per title frees space earlier but removes
  the ability to re-encode while the disc is still in the drive, and it needs reference
  counting for split rows.
- **The volume label is not part of the disc identity.** Rejected: including the label in the
  hash. The same content can carry different labels across regions and pressings, so the
  label would create a second disc record for content that was already processed. If more
  discrimination is ever needed, content file sizes are the component to add.
- **The split action is manual.** Rejected: splitting a single long title automatically when
  its duration matches the sum of the remaining episodes. A wrong split is not obvious until
  the file is watched, so the action is offered in review with the boundaries pre-computed
  and the operator confirms it. Analysis increments a counter when the heuristic fires, so
  the frequency can be measured.
- **One ffmpeg input per invocation.** Rejected: concatenating titles with the concat
  demuxer or a filter graph. Content that only exists split across playlists is left
  unsupported, which is a deliberate trade for a simpler encode stage.
- **Chapters are preserved, not managed.** Chapters pass through when the whole file is
  encoded and are dropped when a trim is applied. No chapter data is stored or edited, except
  optionally when splitting.

- **Workers are woken by a signal and polled as a fallback.** Rejected: passing work between
  stages over channels. A channel loses its contents when the process dies, so a restart
  would forget a rip that had already been accepted. The database row is the only handoff.
- **The MakeMKV title index is resolved at rip time.** Rejected: storing the index from the
  analysis run. Indices shift when the minimum title length setting or the MakeMKV version
  changes, so a stored index can address a different title on the next insertion. The source
  file name is the stable key.
- **Each rip gets its own directory.** Rejected: ripping every title of a disc into one
  directory. MakeMKV chooses its own file names, so in a shared directory the file that
  belongs to a title would have to be guessed.
- **Publishing uses a deterministic temporary name.** Rejected: a random temporary name. With
  a deterministic name, startup recovery can tell a half-finished copy from a file that was
  already in the library, without a second database column.
- **The SQLite driver is a pure-Go implementation.** Rejected: the cgo driver. The server is
  one binary with the frontend embedded, and a cgo dependency would make that binary depend
  on a C toolchain and a matching system SQLite.

- **The configuration editor never sees the TMDB or MakeMKV key.** Rejected: sending the
  keys to the browser for display. An empty field keeps the stored key, which is what an
  operator expects from a password field, and the secret does not end up in a page that may
  be screenshotted or cached.
- **The MakeMKV beta key is fetched only after MakeMKV rejects the key.** Rejected: fetching
  it before every job, as ARM does. A successful fetch is written to `settings.conf` and
  reused, so the forum is contacted only when the key in force stops working. A key entered
  in the configuration file overrides the beta key and is never replaced automatically;
  the operator who entered it decides what it should be. Rejected: shipping a beta key in
  the binary, which would be stale by the next month.
- **The video format is a name from a table in the encoder.** Rejected: storing the codec,
  quality, speed, and height cap as separate fields. Those fields were a second copy of the
  format table, and keeping them in step with the flags the encoder emits was work with no
  result: the editor had to derive which preset the stored values matched, and the encoder
  had to reject combinations such as a height cap with a copied picture. A format ID is one
  value with one meaning, and the table is covered by a test instead of by validation code.
  The price is that changing a format means changing code, which is the intended place for
  argument data.
- **Custom arguments replace the generated ones.** A non-empty `custom_args` list is used as
  the whole content argument list instead of being appended to it. Rejected: appending it.
  An operator who writes the flags themselves writes the codec flags too, and appending would
  emit `-c:v` twice and leave the result to ffmpeg's last-one-wins rule. Replacing makes the
  file mean what it says; the cost is that the encoder cannot verify the output as closely,
  which is why the checks that need a known format are skipped and logged.
- **Subtitles follow the audio languages.** Rejected: a subtitle mode and a separate
  subtitle language list in the encode settings. A file without subtitles in a language it
  has audio for is a worse file, and text subtitles cost almost no space, so there is nothing
  for the operator to decide here. The rip still filters by language, so the rule reads "copy
  what survived, when its language is one we keep audio for".
- **The frontend has no build step.** Rejected: a bundler that generates an asset directory.
  The files are plain ES modules and one stylesheet, embedded with `go:embed`, so a change
  is a file edit and the binary stays self-contained.
- **Mapping is manual until the metadata lookup exists.** Rejected: writing the TMDB client
  first and leaving the disc unusable until it works. The pipeline needs a decided role and a
  library path for every produced title, and an operator who knows what the disc holds can
  supply both. The automatic rules stay as the shape the metadata lookup will feed.
- **The mapping is stored as one decision.** Rejected: `PATCH` endpoints that set one title's
  role at a time. A disc is either mapped or it is not, and only a whole decision can be
  checked for an incomplete form, two main features, or two titles mapped to one file before
  anything is written.
- **The kept stream set is derived, never stored.** Rejected: recording per-track kept flags
  or the resolved selection rule per title. The rule is a pure function of the stored stream
  list and the configuration, so a stored copy would be a second answer that goes stale the
  moment a language is added.
- **Only a title with no selectable audio stops the mapping.** Rejected: the earlier rule that
  also asked the operator when no preferred-language track was found on a multi-language disc.
  That question had to be answered per disc, which is exactly what "the configuration decides"
  must not do. The rule now keeps what it can and the disc proceeds with the languages it has.
- **The selection rule removes before it protects.** Rejected: the earlier order that
  protected untagged tracks and forced subtitles before the removal clause. MakeMKV applies
  the clauses in order, and the last match wins, so a protection written before a removal is
  undone by it. The clauses are ordered so that a wrong assumption about the order keeps too
  much rather than too little.
- **The year is required and always part of the path.** Rejected: a path without a year when
  the operator leaves the box empty. Jellyfin tolerates it and then matches on the name alone,
  which is how a remake and the original become one entry, and a template with two forms would
  rename files that are already in the library once the rule changed.

## Known limitations

- Discs whose episodes exist only as chapters of one long title require a manual split after
  the rip. There is no automatic fallback and no single-file option for those discs.
- A movie split across two playlists or across two physical discs is not stitched. Such a
  disc has to be skipped, because the design has no way to publish two files as one movie.
- Commentary tracks cannot be identified reliably. A commentary track in a preferred
  language is kept.
- Extras, trailers, and bonus material are never ripped.
- Navigation-only hashing could in principle produce the same hash for two pressings that
  have identical playlist structure but different encodings. This has not been observed. If it
  happens, content file sizes are the component to add.
- Inserting the discs of a season out of order produces wrong episode numbers. The remap
  action fixes the names without re-encoding.
- The discs of a season are also numbered independently while the mapping is manual: each disc
  starts at episode one and the operator corrects the numbers. Nothing relates one disc of a
  season to another until a metadata lookup creates a show record.
- A title with no audio track at all cannot be produced, because every encoded file carries
  audio. Such a disc stays in review, and the message says that the title has no audio; there
  is no setting that would produce a silent file.
- Only one drive is supported.
- Hardware-accelerated encoding is not implemented. The `[encode.hardware]` table exists so
  that the file format does not have to change when it is; until then, enabling it is an
  error rather than a setting that is silently ignored.
- Staging must be large enough to hold a rip plus its encoded output, and the pipeline stops
  ripping when it is not.
- The NAS is assumed to support atomic rename within a directory. Publishing is implemented
  as copy to a temporary name followed by rename, in the target directory.

## Open questions

These are not yet decided and should be settled before implementation reaches the relevant
code.

1. **Audio targets for every kept language, or only the first one?** The current design
   produces the full target set for each kept language. That gives, for example, a German
   viewer the same device compatibility as an English one, at the cost of one extra set of
   tracks per language. The alternative is a setting that applies targets to the first kept
   language only.
2. **How often does the single-long-title case occur?** The estimate is under 5 percent of
   television Blu-rays and roughly 5 to 15 percent of television DVDs. That estimate comes
   from how discs are authored, not from measurement. Analysis increments a counter when the
   heuristic fires, and the answer should be reviewed after about twenty discs.
