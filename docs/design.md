# Design

This document describes a home server that rips DVD and Blu-ray discs with MakeMKV, encodes
the result with ffmpeg, and publishes it into a Jellyfin-compatible library on NAS storage.

The document describes the behaviour that exists. Features that are only planned are marked
as not implemented, so that a reader does not mistake a proposal for working code.

## External programs

The service shells out to programs it does not ship. Everything below has to be installed on
the machine that runs the server, in `PATH`, unless the configuration key names an absolute
path.

| Program | Used for | Configured by |
| --- | --- | --- |
| `makemkvcon` | Reading a disc's title list and ripping | `makemkvcon` |
| `ffprobe` | Checking a ripped and an encoded file | `ffprobe` |
| `ffmpeg` | Encoding a ripped title | `ffmpeg` |
| `udisksctl` | Mounting the disc read-only and unmounting it again for the identity hash | not configurable |
| `udevadm` | Asking the drive whether it holds media | not configurable |
| `blockdev` | Reading the device size | not configurable |
| `eject` | Ejecting the disc once nothing is left to rip | not configurable |
| `nvidia-smi` | Reading the graphics card's compute capability for a hardware preset | not configurable |

`udisksctl` is the one that is easy to miss. It belongs to the udisks2 package but is
usually installed with a desktop environment, so a minimal or headless install does not have
it, and a scan fails at the mount step with an error naming the program. `udevadm` comes with
systemd. `blockdev` comes with util-linux. `eject` is its own package on some distributions.

`nvidia-smi` ships with the NVIDIA driver and is only needed for a `hardware` preset. When it
is absent, the server reports no graphics capability: a hardware format then fails with a
message saying so, and a software format is unaffected. It is queried once per process, so a
missing program costs nothing after the first answer.

`makemkvcon`, `ffmpeg`, and `ffprobe` are checked at startup, and a missing one is logged as a
warning. The other programs are not checked ahead of time; a missing one fails the operation
that needs it.

## Purpose and scope

A person inserts a disc, the system identifies it and scans its titles, the operator maps the
titles to a movie or to episodes, and the system rips, encodes, and publishes the files. The
operator can then insert the next disc while encoding continues in the background.

The pipeline does these things:

1. Receive a scan request from the udev hook, the interface, or startup.
2. Mount the disc read-only, hash its navigation files, and read the MakeMKV title list.
3. Look up the disc on TMDB and apply the mapping when the metadata and the title durations
   confirm it. Otherwise ask the operator which title is the movie or which titles are
   episodes.
4. Rip the produced titles with MakeMKV.
5. Encode each ripped title with ffmpeg.
6. Publish each encoded file into the library and remove the disc's staging directory.

The database keeps the newest ten completed discs for the history. Older completed records
are deleted together with their staging directories. Published library files are never
deleted by the service; the library is the permanent collection.

## Non-goals

- Ripping audio CDs or data discs. They are recognized and rejected before a disc record is
  created.
- Handling more than one optical drive at a time.
- Stitching content that spans multiple playlists or multiple physical discs.
- Managing the NAS. It is assumed to be mounted and to behave like an ordinary directory.
- Multiple users, permissions, or remote access. The interface is for one operator on the
  local network.
- Clip-level editing. Published files are complete movies or complete episodes.
- Ripping extras, trailers, and bonus material. They are mapped as ignored.

## Current status

Implemented:

- Configuration reading and writing, with live reload for all settings except `db_path` and
  `device`.
- The web interface, embedded into the binary and optionally served from disk.
- Disc scanning, content hashing, MakeMKV info parsing, and analysis logs.
- TMDB metadata lookup, with automatic movie assignment when the runtime confirms the result.
  Television discs are never assigned automatically; the operator reviews every one.
- A manual TMDB search in the review view for the discs that wait in review. Selecting a
  result prefills the mapping; the operator still saves it.
- Manual movie and television mapping, including prefill suggestions, for the discs that the
  lookup leaves unresolved.
- Language-based stream selection, written into MakeMKV's `settings.conf`.
- The rip, encode, and publish stages, including retries and startup recovery.
- History with the newest ten completed discs and a manual delete action.
- MakeMKV beta-key refresh after a rejected key.
- The udev insertion rule in `99-hanstheripper.rules`.

Not implemented:

- The split action for a single long play-all title.
- Remapping a published disc.
- Editing notes and manual ejection from the interface.
- The development endpoint that injects a fake disc.

The split, remap, notes, eject, and simulate endpoints answer `501`.

## Terminology

- **Disc**: one physical disc, identified by a hash of its navigation files.
- **Title**: one entry in MakeMKV's title list. On DVD this is a PGC; on Blu-ray it is a
  playlist.
- **Angle**: one of several versions of the same program on a DVD, selected with the player's
  angle button. Angle one is the version a player shows unless someone presses that button,
  so it is the copy that plays normally. MakeMKV reports one title per angle under the same
  source file id, and the parse appends the angle to a repeated name (`C1#1`, `C1#2`) so that
  the source file name stays an identifier. A title that is not part of a multi-angle program
  carries no angle and keeps its name. A disc is mapped and ripped with one angle throughout:
  the review form shows the titles of one angle and switches all of them together, and the
  automatic lookup uses the first angle.
- **Produced title**: a title whose role is `main` or `episode`. It becomes one library file.
  A title with role `ignore` is never ripped or published.
- **Play all**: a title that plays several episodes one after another. It is an authoring
  artifact and is never published.
- **Segment map**: the list of media segments a playlist references, in the order the playlist
  references them. On Blu-ray a segment is a file name and is unique on the disc, so two
  titles with the same map contain the same content. On DVD a segment is a cell number within
  one title set, so the same map in two different title sets says nothing; only the durations
  show that the content differs.
- **Staging**: the working area below `staging_dir`. It holds ripped files, encoded files,
  logs, and per-disc state that is not needed after completion.
- **Library**: the permanent collection below `movies_root` and `tv_root`.

## Pipeline overview

```
udev hook, manual scan, or startup scan
        |
        v
   [analyze]  mount, hash, run MakeMKV info, look up TMDB, map the titles
        |
        +--> needs_info  (operator maps the unresolved titles or fixes stream selection)
        |
        v
   [rip]      one MakeMKV process per produced title into staging
        |
        +--> eject when no rip is pending or running
        |
        v
   [encode]   one ffmpeg process per title into staging
        |
        v
   [publish]  copy to a temporary name in the library, rename, record it
        |
        v
      history  newest ten completed discs; staging removed
```

Ripping and encoding are independent. While one disc is encoded, the next disc can be ripped.
All stages are driven by database state, so a restart resumes from the rows that are still
claimable.

## Disc identity and scanning

The identity of a disc is a SHA-256 hash over its navigation files. These files are not
encrypted by CSS or AACS and can be read from a read-only mount:

- DVD: every `.IFO` file in `VIDEO_TS`.
- Blu-ray: `BDMV/index.bdmv`, `BDMV/MovieObject.bdmv`, and every `.mpls` file in
  `BDMV/PLAYLIST`.

The hash is computed over the sorted list of `(relative path, SHA-256 of file content)`
pairs. The hex digest is the primary key of the disc record. It does not depend on the
MakeMKV version, and reinserting the same content produces the same key.

A scan does the following:

1. Check that the drive reports media, with `udevadm info` on the device.
2. Mount the disc read-only with `udisksctl mount` and identify its format.
3. Compute the identity hash.
4. If the hash belongs to a completed disc that is still in the history, stop. The disc is
   not scanned again, its titles are not rewritten, and its last-seen time is not changed.
5. If the hash belongs to an unfinished disc, refresh its format and last-seen time, make it
   the current disc, and stop. Its stored titles, streams, and work are reused without another
   `makemkvcon -r --minlength=0 info` run.
6. Otherwise run `makemkvcon -r --minlength=0 info` and record the titles and streams.
7. Insert the new disc as `needs_info` with reason `mapping`, then look up its name on TMDB and
   apply the automatic mapping when the metadata confirms a movie. A television disc is not
   looked up automatically; it waits in review.

There is no provisional identity fallback. A failed mount, an unreadable navigation file, or
a failed MakeMKV info run is reported as a scan error in the drive status. No disc record is
created for a failed scan.

`--minlength=0` is deliberate. MakeMKV's own default would silently drop short titles before
the pipeline can decide that they are extras. Title indices are never stored as identifiers,
because they shift with the MakeMKV version and the minimum title length. The source file
name (`00800.mpls`, `C1`, and so on) is the stable key.

Data CDs, audio CDs, and other media without DVD or Blu-ray navigation files are rejected
during identification. The interface shows the scan error and no record is written.

The disc currently in the drive is tracked in memory. A scan that arrives while a rip holds
the drive is dropped rather than queued, because the disc being ripped has already been
scanned and cannot change while it stays in the drive. A scan that is already running when a
rip starts holds the drive, and the rip waits. A scan request that arrives while a scan is
queued or running is dropped for the same reason: the running scan reads the disc that is in
the drive, and a disc cannot change while it is being read.

## Metadata lookup

A scan that creates a disc record also asks TMDB what the disc holds. The candidate names are
the Blu-ray disc name from `BDMV/META/DL`, the name MakeMKV reports, and the mount label, in
that order. A label that is generic (`DVDVOLUME`, `NEW`, a date, a bare number) is not
searched: it would produce a confident-looking wrong match.

A year in brackets, or one at the end of a label after a separator, is removed before the
search and used to confirm the result. A four-digit number at the start of a title is left
alone, because it is more often part of the title (`2001: A Space Odyssey`, `1917`). A season
marker (`Season 2`, `Staffel 2`, `S2`) makes the disc a television disc. So does a play-all,
which is a structural statement rather than a guess about the label. A television disc is not
looked up automatically: episode matching from runtimes is not reliable enough to decide the
disc, so it stays in review for the operator. A disc without either marker is searched as a
movie.

The automatic lookup reads only the movie record. A show and its season are read when the
operator selects a result in the review form, and are stored only when a mapping is written,
together with the disc's show reference. Stored rows are reused by later discs of the same
season, so one request serves the whole season. The disc row keeps the TMDB id and a short
summary of the match in `tmdb_json`.

A movie is searched with the year from the disc name, then with the year before it (a disc is
often released the year after the film), then without a year. A year-less result is not a
weaker match: every hit still has to confirm the disc. A movie is mapped automatically only
when exactly one hit confirms it — the longest title is at least 1.3 times as long as the
second longest, counting only first angles, and its duration is within ten percent of the
TMDB runtime. Two films that fit one disc equally well are a tie the operator resolves; the
first hit is never taken.

A television suggestion pairs the candidates with the season's episodes only when they fit
one contiguous window of the episodes in order: each title within three minutes or eight
percent of the episode at the same position, whichever is larger. The order of the candidates
is the order the disc plays its titles in: a detected play-all gives it, and otherwise it is
the source file name order. Order is what identifies an episode when the runtimes are alike,
which is the common case for a season of equal-length episodes. Episodes that another disc of
the same show and season already assigned are not part of the window, so a second disc
continues the set instead of mapping onto published episodes. A window that starts right
after the highest assigned episode wins a tie, because discs are usually handled in order.
When no window fits, each title is paired with its closest free episode, so a disc whose
titles are not contiguous still maps. The candidate set uses the same `min_title_seconds`,
play-all, duplicate, and angle rules as the manual prefill.

When the movie condition fails, the disc stays in `needs_info` with the reason `mapping`, and
the review form keeps the manual suggestion. A television disc always stays there until the
operator saves a mapping. A lookup failure is logged and never fails the scan: the disc was
read successfully, and a metadata problem must not send the operator back to the drive. A
movie mapping that resolves is stored like a manual one, including the check that no produced
title would be ripped without audio.

For a television disc, and for a movie the automatic lookup does not confirm, the review view
offers a TMDB search. The search returns movie and show hits. Selecting one turns it into a
mapping suggestion from the
disc's own titles: `POST /api/discs/{id}/mapping/lookup` fetches the metadata, matches it
against the titles, and answers with a decision and any notes. It writes nothing. The selected
result is kept in memory until the operator saves the mapping; the ordinary mapping endpoint
then stores the mapping, and for a television disc the show and season as well. A selection
that does not confirm every title returns the notes and a prefilled form rather than a saved
mapping, so the operator corrects the episode numbers or the main feature in the same form. A
changed kind drops the remembered result, and a changed season re-runs the lookup for the same
result: episode numbers and titles belong to the season, so storing the old decision under a
new season would name one season with the episodes of another.

For a television disc the lookup starts at the lowest episode number the operator typed into
the form, including one. This is what lets the operator map a disc that is not the first of a
season before the earlier discs are known. The start bounds the free episode list: everything
before it is out of reach, and the fallback numbering begins there when the runtimes do not
confirm a window. A form without a typed episode number sends no start, and the lookup
continues after the episodes other discs assigned; the prefill's numbers are a suggestion, so
they are not a hint. When the start lands on episodes another disc already assigned, the
lookup answers with a note that names the conflict and leaves the plan unresolved instead of
shifting the window past it; a start past the end of the season is reported the same way. A
disc that is not the first of its season therefore needs its starting episode typed before
the search. The lookup keeps the episode numbers the operator typed and replaces only their
episode titles from the selected season; the plan's numbers are used for titles the operator
did not number.

## Manual mapping

The review view handles the discs that the metadata lookup did not resolve. It asks whether
the disc holds a movie or a television season and turns the answer into title roles, episode
numbers, and library paths. When the most recently seen disc carries a mapped show, the
prompt also offers that show twice: once continuing its season and once continuing the season
after it. Nothing on the inserted disc says which of the two it is, so the operator chooses.
Both run the same lookup with the chosen season, which starts at episode one for a season
with no mapping and continues after the episodes another disc assigned otherwise.

The form shows the titles that can become library files, one row per title, with only what
the decision needs: the source name, the duration, the streams the selection rule keeps, and
the episode number for a television disc or the main-feature choice for a movie. A movie has
exactly one main feature, so its column is a single-choice radio group rather than a role per
row: a title that is not chosen is ignored, and no click can leave the disc with two main
features or with none. The size is not shown, because it says nothing about which
title is which and only widens the table. Titles shorter than `min_title_seconds` are folded
away beneath the table, because the disc never rips them and they would otherwise outnumber
the rows that matter; the threshold travels with the suggestion so that the client does not
repeat it, and a title that already has a role is never folded away, so a stored decision
cannot hide. A multi-angle disc is shown one angle at a time, with a switch that replaces the
whole title decision from the suggestion for the chosen angle: the disc is ripped with one
angle throughout, so the other angles are not a separate decision. The TMDB search is the
first block of the form while the disc has no title and folds away once the prefill named
one; it opens again when a lookup returns notes.

For a movie, the decision needs a title, a year, and exactly one main feature. Every other
title is ignored. For a television disc, it needs a show name, the year the show started, a
season, and at least one episode with a unique episode number. A title without an episode
number is ignored. Episode titles are optional.

The year is required and is always part of the library path. Jellyfin uses it to distinguish
a remake from the original, and a path that sometimes omits it would place the same work in
two directories.

The form is prefilled with a suggestion:

- Movie: the longest title is the main feature, everything else is ignored. Ties go to the
  first title in source file name order.
- Television: titles shorter than `min_title_seconds` are ignored, and only the titles of the
  chosen angle are considered: MakeMKV reports each angle of a program as its own title, and
  mapping them all would number every episode twice. A play-all is a title whose segments are
  the concatenation of the segments of two or more other titles that are long enough, each
  used once, and whose durations add up to the play-all's duration. Its parts are the
  episodes, in the play-all's order, and the titles it does not contain are ignored as
  extras; that order comes from the disc and replaces the source file name order, which is
  only an authoring artifact. Without a play-all, a title whose segment set is a strict
  superset of another candidate's is dropped as a play-all, a duplicate is dropped when its
  segment set equals a title that was already kept, and the remaining titles are numbered
  from one in source file name order.

The play-all and duplicate rules only compare titles that carry segment maps. An empty map
would otherwise look like a subset of every other title. When the exact play-all test finds
nothing, the prefill and the automatic mapping fall back to the superset test, which also
catches a play-all that references a segment no single title has. The exact test is the only
one that yields the order of the episodes, and a disc it does not fire on is no evidence of a
movie, so the fallback keeps its own rules instead of concluding anything.

The whole decision is sent and stored in one transaction: the disc metadata, each title's
role, episode number, episode title, and output path, and the resulting disc state. An
incomplete decision is rejected. The mapping is also rejected once work has started on any
title; a title that is merely ignored stays remappable until a rip begins.

A mapping whose produced titles would be ripped without audio is stored but leaves the disc
in `needs_info` with reason `stream_selection`. The operator corrects `audio_langs` and
applies the form again. Nothing has been ripped, so the disc does not have to be reinserted.

## Stream selection

MakeMKV has no command-line option for selecting streams inside a title. Selection uses the
`app_DefaultSelectionString` setting in `settings.conf`. The server writes that file below
`makemkv_home` and passes the directory to MakeMKV as `HOME`.

The rule is generated from `audio_langs` and `subtitle_langs`. Untagged tracks and forced
subtitles are always kept:

```
+sel:all,
-sel:audio&!(eng|ger)&!(nolang),
+sel:audio&(nolang),
-sel:sub&!(forced)&!(eng|ger)&!(nolang),
+sel:sub&(forced),
+sel:sub&(nolang)
```

The clauses select everything first and remove what the policy does not want. Protection
clauses come last because MakeMKV applies the clauses in order and the last matching clause
decides. If the assumption about that order were wrong, the rule would keep too much rather
than too little, which the pipeline can tolerate.

Language codes are canonicalized to the ISO 639-2/B form before the rule is written, so `de`,
`deu`, and `ger` match the same tracks.

The rule keeps what the disc carries. A preferred language that is absent is not an error.
The one blocking case is a produced title for which the rule keeps no audio at all. The disc
goes to `needs_info` with `stream_selection`, and the message names the languages on the disc
and the configured languages.

The kept set is never stored. The API derives it per track from `info_json` and the current
configuration whenever a disc is read. The rip stage checks the rule again before ripping,
because the language configuration can change after mapping.

`rip_all_streams = true` replaces the generated rule with `+sel:all`. There is no per-disc
stream override. Selection is by language, not by codec or channel layout, because the audio
targets need several source tracks to choose from.

## Data model

SQLite holds the scheduler state and the history. The schema is applied idempotently at
startup. It has four tables.

`discs` holds one row per physical disc: the content hash as `id`, format, label, derived
state and reason, movie or show metadata, the selection rule used at mapping time,
`last_seen_at`, analysis fields, notes, and timestamps. Only the newest ten rows with state
`done` are kept; older completed rows are pruned with their titles.

`titles` holds one row per MakeMKV title: the disc reference, `source_file_name`, duration,
size, role, episode number and optional title, the MakeMKV report in `info_json`, the rip
state and its attempt, error, log, and path, the ffprobe result of the ripped file in
`streams_json`, the encode/publish state and its attempt, error, log, and paths, and
timestamps. `out_path` is the final library path and is unique per disc. `published_path` is
where the file was published. `config_json` is reserved for split rows, which are not
implemented.

`shows` and `seasons` hold the TMDB metadata: one show row per TMDB show and one season row
per `(show, season)` with the episode list. `tmdb_json` on the disc row keeps the match
summary. `notes` is reserved. A show and its seasons are removed when the last disc that
refers to them is deleted or pruned from the history. A row that never got a disc reference,
for example after a crash between storing the show and the mapping, is removed by the same
sweep.

Important invariants:

- A unique index on `(disc_id, out_path)` prevents two titles on one disc from being mapped
  to the same file.
- `out_path` is computed before anything is ripped or encoded.
- `streams_json` describes the ripped file, not the MakeMKV report. The encode stage reads it
  to choose audio tracks.
- `info_json` is kept so the interface can show chapters, segment maps, and streams without
  reading a log.
- The MakeMKV title index inside `info_json` is not an identifier: the source file name is.
  The rip stage resolves the index from the stored report, so a scanned disc is not read again,
  and it verifies the result against the duration the report names.

## State machines

There are two per-title state machines and one coarse disc state.

### Rip state

`pending -> ripping -> ripped`

A failure goes to `failed` with an error message and a log path. `skipped` is used for titles
whose role is `ignore`.

### Publish state

`pending -> encoding -> encoded -> publishing -> published`

A failure goes to `failed` with an error message and a log path. `skipped` is used for ignored
titles. Encoding and publishing share `pub_attempt`; a successful encode resets the counter,
so each half has three attempts of its own. A publish that is retried goes back to `encoded`,
not to `pending`, so the file is copied again instead of encoded again.

Encoding requires `rip_state = 'ripped'`. Publishing requires `pub_state = 'encoded'`.
Nothing else links the two machines.

### Disc state

The disc state is derived from title states and stored for cheap listing. A single function
updates it inside the transaction that changes a title, so it cannot diverge.

- `needs_info`: the operator must map the disc or fix stream selection.
- `ready`: mapping is complete and no work has started.
- `active`: at least one produced title has started but not finished.
- `done`: every produced title is `published` or `skipped`.
- `analyzing` and `error` are defined in the schema but are not currently set by the
  pipeline. A failed scan is shown in the drive status.

A failed title keeps the disc `active` until the operator retries the title or deletes the
disc. This keeps the staging files available for a retry.

## Scheduling and recovery

All work is selected by querying the database. There is no queue table, no job table, and no
handoff between workers over channels.

The workers are:

- **Analyze**: handles scan requests from startup, the interface, and the udev hook.
- **Rip**, one worker: claims the oldest pending produced title of the disc currently in the
  drive. Ripping is serial because the drive is one resource.
- **Encode**, `encode_workers` workers: claims the oldest title that is `ripped` and `pending`
  for encoding.
- **Publish**, one worker: claims the oldest title that is `encoded`.

A claim is a conditional update. The number of affected rows decides whether the worker won:

```sql
UPDATE titles SET rip_state = 'ripping', rip_attempt = rip_attempt + 1
WHERE id = ? AND rip_state = 'pending';
```

Every state change wakes the workers, and every worker also polls every thirty seconds. The
wake makes the normal path immediate; the ticker covers a row that changed outside the
process or that a crash left behind.

At startup, before workers begin, `RecoverInFlight` puts titles left in `ripping` or
`encoding` back to `pending`. The attempt counter was already incremented, so the three-attempt
limit still applies and a title that repeatedly kills the process eventually becomes `failed`
instead of looping forever.

A title left in `publishing` is not reset blindly. Publishing copies to a deterministic
temporary name beside the destination. On restart the publisher checks the destination and
the temporary name:

- Destination exists, temporary does not: the rename happened, so the title is finished.
- Both exist: the copy is complete and only the rename is missing.
- Only the temporary exists: the copy is incomplete and is repeated.
- Neither exists: publishing starts over.

The current disc is tracked in memory and set by analysis. It is cleared when the disc is
ejected or when the drive no longer reports media. The startup scan rediscovers a disc that
is already inserted.

A disc is ejected as soon as no produced title has `rip_state` in `pending` or `ripping`.
Encoding and publishing continue in the background, so the operator can insert the next disc.

## Rip stage

Before the first rip of a disc, the server writes the MakeMKV settings and resolves the map
from source file name to title index from the title report the analysis run stored. A disc
that has been scanned is therefore not read again. The disc is read once when the stored
titles carry no report, and the resulting map is kept in memory for the remaining titles of
that insertion. A duplicate source file name fails the rip with an error that names it; the
system does not pick one arbitrarily.

Each title rips into its own directory below
`staging/<disc_id>/titles/<title_id>/`. MakeMKV chooses the file name inside that directory,
but there is only one candidate, so the result is unambiguous. The path is recorded in
`rip_path`.

The command is equivalent to:

```
HOME=<makemkv_home> makemkvcon -r \
    --messages=-stdout --progress=-same --minlength=0 \
    mkv dev:/dev/sr0 <title_index> <staging>/<disc_id>/titles/<title_id>
```

After MakeMKV finishes, ffprobe checks the file. The duration must match the duration MakeMKV
reported for the title within one percent. A mismatch is a failed rip and catches truncated
files before an encode is spent on them.

Before a rip is claimed, the server checks free space on the staging filesystem. It requires
the largest remaining title plus a fixed 2 GiB margin. If there is not enough room, the disc
stays current and the next poll checks again. The interface does not currently show this
waiting state; it appears in the log.

Each title allows three attempts. A failed attempt that will be retried puts the title back
to `pending`; the next attempt removes the title directory before rip starts. A failed final
attempt leaves the title `failed` for the operator.

If MakeMKV rejects the activation key and no operator key is configured, the server fetches
the current beta key from the MakeMKV forum, writes it to `settings.conf`, and retries once.
Fetches are limited to one every five minutes. A configured `makemkv_key` is never replaced
automatically.

## Encode stage

Each title is encoded with one ffmpeg invocation and one input file. The encoded file is
written to `staging/<disc_id>/out/<title_id>.mkv`. A full-length title maps chapters; split
rows, if they are ever implemented, would not.

The video format is an ID from `presets.json`. The embedded copy is used unless a
`presets.json` beside the executable overrides it. A preset describes an outcome, not an
argument list: its codec (`hevc`, `h264`, or `copy`), its encoder family (`hardware` or
`software`), its height cap, its quality, and its speed. The table offers H.265 and H.264 at
the 1080p cap and at the source resolution, in both families, plus `copy`. The configuration
names one ID; the encoder owns the flags.

One resolver turns a preset plus the source plus the machine's capabilities into the argument
list. The source is the ffprobe result of the rip: codec, pixel format, height, and field
order. The capabilities are read once per process from `nvidia-smi --query-gpu=name,compute_cap`;
a machine without `nvidia-smi` reports no hardware encoder.

A `software` preset is a deliberate operator choice and keeps every stage on the CPU, so the
result does not depend on which graphics card is installed. A `hardware` preset does the
opposite: it puts as much as the card allows on the GPU, and only the stages the card cannot
handle fall back to the CPU.

- A progressive 8-bit source whose codec NVDEC decodes is decoded in hardware
  (`-hwaccel cuda -hwaccel_output_format cuda` before `-i`). If the source is taller than the
  cap, the scaling is `scale_cuda`, so the frames never leave the card between decode and
  encode. Without a scale, the chain has no filter at all.
- An interlaced source is decoded on the CPU and deinterlaced with `bwdif` before anything
  else. `mode=send_frame` keeps one frame per frame, so the frame count and the file size are
  unchanged; `deint=all` deinterlaces the whole stream rather than relying on per-frame flags.
  The interlaced discs in the library are DVDs, whose MPEG-2 decode costs a fraction of a
  core, and a single well-understood filter chain is worth more there than the last few
  percent of CPU.
- A 10-bit HEVC source is decoded on the CPU where the card cannot decode it (Maxwell and
  Pascal), and is converted to 8-bit where the card cannot encode 10-bit, which is the same
  generation boundary. The picture is still produced by NVENC.
- The encoding is always NVENC under a hardware preset. A machine without an NVIDIA device
  fails with a message naming the reason instead of silently encoding on the CPU.

Maxwell and Pascal cards accept only the legacy NVENC preset names, Turing and later accept
`p1` to `p7`. The speed name `auto` resolves to `medium` on the former and `p5` on the latter;
any other name is passed through unchanged.

The height cap is never exceeded and never upscaled into: a source at or below the cap keeps
its resolution, so a 1080p library file stays 1080p. Scaling resamples with `bicubic`, the same
filter the software path uses, so choosing the hardware path does not change the picture's
sharpness.

Each encode writes the resolved plan and the resulting command line into its log, so the log
says which decode ran and why without reading the argument list.

The format check in the configuration editor runs a short synthetic encode through the plan for
a progressive and an interlaced source, which proves that the encoder, the CUDA filters, and
the scale exist on this machine. It reports the detected hardware alongside the answer.

An operator-written preset, one that carries `args` instead of a codec, is still accepted and
is emitted unchanged. That is the escape hatch for a format the table does not describe, and
nothing is derived for it.

`encode.custom_args` replaces the generated video, audio, and subtitle arguments. The encoder
still supplies the input, the trim, the chapter mapping, the progress output, and the output
path. The list must not contain `-i`.

Audio is described by `audio_targets`. Every encoded file carries one track per target for
each kept audio language. For each combination the encoder picks a source track from the
ffprobe result of the rip:

1. A track in that language whose channel count equals the target.
2. Otherwise the track in that language with the highest channel count. If it has fewer
   channels than the target, it is encoded at its own layout and a warning is logged.
   Channels are never invented by upmixing.
3. A lossless track wins a tie.

Exactly one output track carries the default flag: the default target of the first language in
`audio_langs` that the rip actually carries. The same target in the other languages is copied
without the default flag, because a file with two default audio tracks gives the player no
rule for which one to play. When the preferred language is missing from the rip, the next
language in the list takes its place.

Subtitles are not selected again during encoding. The rip has already filtered them by
`subtitle_langs`, so every subtitle stream that survives is copied into the output.

A generated command has this shape:

```
ffmpeg -nostdin -y -i {in} [-ss {start} -t {duration}] \
       -map 0:v:0 [-vf scale=-2:{height}] <preset args> \
       -map 0:a:0 -c:a:0 aac -ac:a:0 2 -b:a:0 192k ... \
       -map 0:a:0 -c:a:1 ac3 -ac:a:1 6 -b:a:1 640k ... \
       -map 0:s? -c:s copy \
       -map_chapters {0|-1} -progress pipe:1 -nostats {out}.tmp.mkv
```

The output is verified with ffprobe before it is renamed into place:

- Duration matches the expected duration within one percent.
- A video stream exists, and the height matches the scaling decision when a known preset was
  used.
- There is one audio track per kept language and target, with the declared codec and
  language. A lower channel count is a warning, not a failure.
- Copied subtitle streams are still present.
- A source that had chapters and an output without them produces a warning.

With `custom_args`, the codec, height, and audio checks are skipped and recorded as skipped in
the log. Duration, the presence of video, and the chapter warning still apply.

Progress comes from ffmpeg's `-progress` output: reported output time divided by the expected
duration. It is attributed to the title row that owns the process.

## Publishing and history

Library paths follow Jellyfin conventions:

- Movie: `<movies_root>/<Title> (<Year>)/<Title> (<Year>).mkv`
- Episode: `<tv_root>/<Show> (<Year>)/Season <NN>/<Show> - S<NN>E<NN> - <Title>.mkv`

The episode title is optional. Without one the file name ends after the episode number. All
user-provided parts pass through one sanitizer, which removes characters that are illegal on
SMB shares, strips leading and trailing dots and spaces, collapses whitespace, and limits a
path component to 120 runes. A name that sanitizes to nothing becomes `Untitled`. Movie and
television file names are bounded separately so that a long show name and episode title still
fit a filesystem and an SMB share.

Publishing one title works like this:

1. Check that `out_path` does not already exist. If it does, fail with a collision and leave
   the existing file untouched.
2. Create the target directory if needed.
3. Copy the encoded staging file to a deterministic temporary name beside the destination.
4. Flush and close the copy.
5. Rename the temporary name to `out_path`. This is the atomic publication step.
6. Record `published_path` and remove the encoded file from staging.

When the last produced title of a disc is published or skipped, the disc becomes `done`. The
publisher then removes the disc's entire staging directory, including rips, encoded files,
and logs.

The history keeps the newest ten `done` discs, ordered by when they completed. When an
eleventh disc completes, the oldest completed rows and their titles are deleted from SQLite
and their staging directories are removed. The published files in the library are not
touched. Startup also prunes an existing history and removes leftover staging.

Deleting a disc from the history removes its database row, its titles, and its staging
directory. The same disc can then be scanned and ripped again from scratch; files that were
already published stay in the library.

While a completed disc remains in the history, inserting it again does not rescan or remap
it. A scan identifies the disc, sees the completed record, and stops before running MakeMKV
or changing the record. This prevents an accidental second rip. The operator deletes the
history entry when the disc needs to be produced again. A disc that has fallen out of the
newest ten is no longer recognized, so reinserting it starts as a new disc.

The only library writes are creating directories, copying to a temporary file, and renaming
that file into place. The service has no code path that deletes, moves, or prunes a published
file. This assumes that `staging_dir` is separate from `movies_root` and `tv_root`; the
configuration does not currently reject overlapping paths.

## Failure handling and backpressure

- Each rip, encode, and publish half allows three attempts. A failed title records a message
  and a log path. The disc card shows the message of the failed stage and links to that
  stage's log through `GET /api/titles/{id}/log`, so the process output can be read without
  finding the staging directory. A failed scan stays in the drive status; a disc that the
  hash identifies is picked up without another info run.
- Retrying a title resets the stage that did not finish. A failed publish reuses an existing
  encoded file when possible. Without it the title is encoded again; without the ripped file
  it is ripped again.
- A disc-level retry retries every failed title of that disc.
- Deleting a disc removes its titles, disc row, and staging directory. A disc with a title
  that is ripping, encoding, or publishing cannot be deleted.
- Every external process runs with a timeout and in its own process group. On timeout the
  whole group is killed.
- Staging space is the only backpressure mechanism. The 2 GiB margin is fixed and not
  configurable.
- A scan failure is reported in the drive status. The server keeps running, and the operator
  can fix the drive or the disc and scan again.

## Configuration

The configuration is one optional TOML file. Without it, the server starts from defaults and
writes nothing until the editor saves. Default paths live beside the executable:
`hanstheripper.db`, `staging/`, `makemkv/`, `completed/movies`, and `completed/tv`.

The file can be placed elsewhere with `-config`, which is what a system service does. A
`-device` flag overrides `device` for one run.

Log verbosity is not part of the file. A `-log-level` flag on `serve` takes `debug`, `info`,
`warn`, or `error` and defaults to `info`; an unrecognised value stops the server at startup
instead of falling back, so a typo in a unit file is visible. The flag is a separate input
because a service wants the level fixed at start and the configuration editor has no reason
to change it while the process runs.

The interface can read and write the file. Saving validates the whole file and applies it to
the running process when no pipeline work is active. `db_path` and `device` require a restart.
A change to `encode_workers` restarts the worker group. A save while work is running is
refused rather than queued.

The editor never receives the TMDB or MakeMKV key. It only learns whether a key is stored. An
empty field keeps the stored key.

`makemkv_key` is optional. A configured key overrides the beta key and is never replaced
automatically. Without one, the server uses the key in `settings.conf` and fetches a new beta
key only when MakeMKV rejects it.

A compact example of the settings that need explanation:

```toml
staging_dir    = "/var/lib/hanstheripper/staging"
movies_root    = "/mnt/nas/movies"
tv_root        = "/mnt/nas/tv"
makemkv_home   = "/var/lib/hanstheripper/makemkv"

min_title_seconds = 600
encode_workers    = 1
rip_all_streams   = false
audio_langs       = ["eng", "ger"]
subtitle_langs    = ["eng", "ger"]

[encode.video]
format = "hevc-1080p"

[encode]
custom_args = []

[[audio_targets]]
codec    = "aac"
channels = 2
bitrate  = "192k"
title    = "Stereo"

[[audio_targets]]
codec    = "ac3"
channels = 6
bitrate  = "640k"
default  = true
title    = "5.1"
```

Validation requires all paths, at least one audio language, at least one audio target, exactly
one default audio target, positive timeouts, and a video format that exists in the preset
table. `custom_args` may not contain `-i`.

## Hooks and disc insertion

The example udev rule is in `99-hanstheripper.rules` at the repository root. The installed
rule normally lives at `/etc/udev/rules.d/99-hanstheripper.rules`:

```udev
SUBSYSTEM=="block", KERNEL=="sr[0-9]*", ENV{ID_CDROM}=="1", \
  ENV{ID_CDROM_MEDIA}=="1", ACTION=="change", \
  RUN+="/usr/local/bin/hanstheripper hook %k"
```

The rule matches optical block devices and only fires when media is present. It calls the
binary with the kernel device name (`sr0`). The `hook` command posts
`{"device":"/dev/sr0"}` to `POST /api/hook/disc-inserted` and exits. The request returns
immediately; the scan runs asynchronously in the server.

The hook posts to `http://127.0.0.1:8383` by default. If the server listens elsewhere, pass
`-addr` to the `hook` command. The binary path in `RUN+=` must be adjusted to the installed
location.

The server also scans at startup, so a disc that is already inserted when the service starts
is handled. The interface has a manual scan action.

## API and interface

The server is one Go binary with the frontend embedded. When a `frontend` directory sits next
to the executable, its files take precedence one by one over the embedded copies, which makes
it possible to edit the interface without rebuilding.

Implemented endpoints:

```
GET    /api/healthz
GET    /api/drive
GET    /api/system
GET    /api/config
PUT    /api/config
GET    /api/config/check-video-format
GET    /api/language
POST   /api/hook/disc-inserted
POST   /api/discs/scan
GET    /api/discs?state=
GET    /api/discs/{id}
GET    /api/discs/{id}/log
GET    /api/discs/{id}/mapping
PUT    /api/discs/{id}/mapping
POST   /api/discs/{id}/mapping/lookup
GET    /api/tmdb/search
GET    /api/titles/{id}/log
POST   /api/titles/{id}/retry
POST   /api/discs/{id}/retry
DELETE /api/discs/{id}
GET    /api/events
```

The following routes exist but return `501`:

```
PATCH  /api/discs/{id}              notes
POST   /api/discs/{id}/remap
POST   /api/discs/{id}/eject
PATCH  /api/titles/{id}
POST   /api/titles/{id}/split
POST   /api/dev/simulate-disc
```

The frontend has four views:

- **Dashboard**: drive state, the last scan, the system readouts, and every disc that is not completed, with title
  rows, progress, retry, and delete.
- **Review**: discs in `needs_info`, with the reason, prefilled mapping, stream selection, and
  the form that applies the whole mapping.
- **History**: the newest ten completed discs, with their published files and a delete action.
- **Configuration**: the TOML editor, validation problems, and restart state.

Progress and state changes arrive over a server-sent event stream. Events are hints; the
client re-reads the affected API state after each one. Progress is throttled to about one
update per second. A slow subscriber may lose events, which costs one refresh but not
correctness.

The system readouts are the exception to the stream. CPU load, CPU temperature, memory use,
and free space on the staging filesystem are host values that the pipeline does not produce,
so nothing would publish them as an event. The dashboard polls `GET /api/system` every five
seconds while it is open. The handler reads a handful of small files under `/proc` and `/sys`
and runs one `statfs`; a sample costs about 0.2 ms on the development machine, which is noise
next to a rip or an encode. CPU load is the difference to the previous sample, so the first
sample after start-up reports no percentage. A missing sensor and a staging directory that
does not exist yet are absent values in the response, not errors.

Shutdown closes the event streams explicitly. `http.Server.Shutdown` stops new connections and
waits for running requests, but it does not cancel their contexts, and an event stream has no
reason of its own to end. The handler watches a process shutdown signal so a browser with the
interface open cannot hold shutdown until its deadline.

## Testing

The tests use a real temporary SQLite database, because the database is the scheduler and a
mock would hide claim races. External tools are replaced behind driver interfaces where the
pipeline is exercised:

- Fake drives, MakeMKV, encoder, prober, and metadata clients for pipeline tests.
- A recorded robot-mode MakeMKV info fixture for parser tests.
- The TMDB client against a local HTTP server, and a live test behind the `live` build tag
  that is skipped unless `TMDB_API_KEY` is set.
- Fixed expected output for naming and sanitization.
- Mapping tests for movie and television suggestions, including segment-map edge cases and
  the confirmation rules for automatic mapping.
- API tests that a TMDB search suggestion is returned without writing to the database, and
  that saving the returned decision through the mapping endpoint is what stores it.
- Pipeline tests for rip, encode, publish, retries, startup recovery, history pruning, and the
  completed-disc scan guard.

## Design decisions

- **Disc identity is one content hash.** Navigation files are small and stable. There is no
  fuzzy second signature and no label in the hash.
- **The database is the scheduler.** A conditional update claims work. There is no queue or
  job table, and a restart can resume from the rows.
- **Two title state columns.** Rip and publish states are independent. This gives the same
  resumability as a per-stage job table with less machinery.
- **One row per produced title.** A main feature or episode is exactly one title. Split rows
  are not implemented.
- **Mapping is all-or-nothing.** A disc is either fully mapped or not, and a whole decision can
  be checked for missing roles, duplicate episode numbers, and duplicate paths before writing.
- **Stream selection happens at rip time, by language.** It saves staging space at no drive
  time cost. Codec and channel pruning are not done because the audio targets need choices.
- **The kept stream set is derived, never stored.** The rule is a function of `info_json` and
  the current configuration.
- **The MakeMKV title index is never an identifier.** Indices shift between runs and versions;
  the source file name is the stable key. The index is stored with the title report and used as
  the rip argument, and the result is verified against the reported duration.
- **Each rip gets its own directory.** MakeMKV chooses its own file names, so a shared
  directory would make the result ambiguous.
- **The year is required in library paths.** Jellyfin uses it to distinguish remakes from
  originals.
- **Automatic mapping needs a confirmation.** A metadata match is applied only when the title
  durations confirm it. Otherwise the disc goes to review. A guess that silently publishes the
  wrong file is worse than a disc that waits.
- **Video formats are named presets.** The flags are derived from the preset, the source, and
  the machine, so the encoder can reason about height, scaling, and where the work runs, and
  the configuration cannot describe an impossible format.
- **A software preset stays on the CPU, a hardware preset uses the GPU wherever it can.**
  The operator's choice of family is honoured; a hardware format never silently becomes a
  software encode.
- **Audio targets are declared.** Each file gets one track per target for each kept language,
  chosen from the ripped source tracks.
- **Subtitles follow `subtitle_langs`.** The rip filters them; the encode copies every stream
  that survived.
- **Publishing is per file, with a temporary name.** Season directories are shared across
  discs, so a directory-level swap is not possible. The deterministic temporary name also lets
  recovery finish an interrupted publish without another database column.
- **Staging is deleted when a disc completes.** Keeping rips until the end preserves the
  ability to re-encode after a failure.
- **History is capped at ten completed discs.** Older database rows and staging are removed;
  published files stay. Keeping every completed row was rejected because the history view and
  the database would grow without bound.
- **A completed disc is not rescanned while it is in history.** The operator deletes the
  history entry to produce the disc again. This avoids accidental duplicate rips.
- **The frontend has no build step.** It is plain ES modules and one stylesheet, embedded with
  `go:embed`.
- **SQLite uses a pure-Go driver.** The binary does not depend on cgo or a matching system
  SQLite.
- **The MakeMKV beta key is fetched only after rejection.** A successful key is written to
  `settings.conf`. A configured key is authoritative and never replaced.
- **The configuration editor never sees secrets.** An empty field keeps a stored key.

## Known limitations

- A generic disc label yields no automatic metadata lookup. Those discs are resolved with
  the manual TMDB search or mapped entirely by hand.
- Two films can fit one disc equally well (a remake and the original, both published). The
  lookup then waits instead of taking the first hit; the operator picks.
- A television suggestion needs the titles to fit a window of the season in order. A disc
  whose titles are out of order, or that does not start where the season continues and fits
  several windows equally well, is left for manual mapping. The suggestion is never applied
  automatically.
- A disc inserted out of order can get the wrong episode numbers when the runtimes do not tell
  the windows apart. The lookup starts at the lowest number the operator typed into the form,
  so the operator sets the starting episode before the search. The numbers the operator typed
  are kept and only their episode titles are replaced.
- The manual TMDB search matches a selected result by the same duration rules the mapping
  uses elsewhere. A result that does not confirm the titles leaves the prefilled form for
  correction.
- A disc with one long play-all title cannot be split. The split and remap actions are not
  implemented.
- A movie split across two playlists or two physical discs is not stitched.
- Commentary tracks cannot be identified reliably. A commentary in a preferred language is
  kept.
- Extras, trailers, and bonus material are never ripped.
- Navigation-only hashing could in principle collide for two pressings with identical playlist
  structure but different encodings. This has not been observed.
- Only one drive is supported.
- Hardware encoding is NVIDIA only. A QSV or AMF machine has to describe its format with an
  operator-written argument list in `presets.json`.
- NVDEC decodes 8-bit H.264, HEVC, MPEG-2, and VC-1 on Maxwell and Pascal; 10-bit HEVC needs
  Pascal or later, and 10-bit encoding needs Turing or later.
- Deinterlacing runs on the CPU inside the filter chain. Interlaced sources are therefore the
  one case where a hardware preset still decodes in software.
- Staging must hold a rip plus its encoded output. The only backpressure is the free-space
  check before a rip, and the waiting state is visible only in the log.
- The NAS must support atomic rename within a directory. Publishing copies to a temporary name
  in the target directory and renames it there.
- A completed disc that has fallen out of the newest ten history entries is no longer
  recognized, so reinserting it starts from a fresh scan.
