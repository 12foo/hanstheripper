# agents.md

Ground rules for working in this repository.

## No implementation without explicit approval

- Do not write, modify, or delete code, configuration, schema, or documentation unless the user has explicitly asked for that specific change.
- When the user asks a question, the objective is to answer the question. Do not use the question as a starting point for implementing what it is about.
- If a task could be read in more than one way, ask before acting rather than picking an interpretation.
- Do not make "while I was there" changes. If you notice something else that should be fixed, mention it and wait for approval.

## No benchmarks or experiments without approval

- Do not run benchmarks, performance measurements, or experiments that consume significant resources or change state (ripping a disc, transcoding, long test runs, filling disks).
- You may propose an experiment and explain what it would show; wait for approval before running it.
- Reading files, searching the repository, and short read-only commands needed to answer a question are fine and do not need approval.

## Editing files

- Use the harness editing tools for file changes: the targeted edit operation for a change to
  an existing file, the write operation for a new file or a full rewrite.
- Do not use Python, sed, awk, shell heredocs, or similar scripts to rewrite parts of a file.
  Those bypass the edit tool's guardrails, which exist to keep a change scoped to the text it
  says it touches, to fail when the target text does not match, and to make the change
  reviewable. A script that patches a file by string replacement does none of that and can
  silently change a different part of the file.
- Shell commands remain the right tool for searching, reading, and running the build and the
  tests. The rule is about how file content is changed, not about using the shell at all.

## Writing design documents

- Use plain, clear language. Write complete sentences.
- Avoid pithy statements and aphorisms. If a sentence sounds clever, it probably hides meaning that a future reader will not recover.
- Do not compress meaning into fancy or dense wording. Compression is not lossless: a future session reading the document may misread it, and that loss is not worth the brevity.
- Prefer restating an idea in plain words over inventing a label, analogy, or catchphrase for it.
- State assumptions, limitations, and open questions explicitly instead of folding them into confident prose.
- When a decision was made, record why it was made and which alternative was rejected, so a later reader does not reopen it without knowing the reasoning.

## No browser automation without approval

- Do not start a browser, headless or not, and do not use browser automation tools, unless
the user has explicitly asked for it.
- A chrome-devtools MCP entry is configured in `.pi/mcp.json` and is disabled by default.
`scripts/chrome-devtools.sh start` launches a disposable headless Chromium on port 9222 for
it, with its profile under `/tmp/hanstheripper-dev`. The harness is slow and can leave
processes behind; it exists for UI bugs that cannot be understood from the source, not for
routine verification. Do not offer to run it. If a UI bug is intractable, stop and ask for
permission.
- Reading the frontend source, running the Go tests, and using curl against a locally
running server are fine. Rendered output is checked by the operator unless they ask for a
browser run.

## Frontend

- The frontend lives in `frontend/` and is embedded into the binary with `go:embed`. There
is no build step and no bundler; the browser loads the files as they are.
- When a directory named `frontend` sits next to the executable, its files are served
instead of the embedded copy, file by file, with the embedded copy as the fallback. That
is the live-reload path for editing the interface.
- Mithril is vendored in `frontend/vendor/` and loaded from there. Do not load it from a
CDN, because the server must work without network access.
- Avoid file sprawl. Add a file only when it holds a distinct view or a large piece of
logic.
- All reusable UI components live in `frontend/js/ui_components.js`. Define components in
terms of other components, and compose views from components instead of building markup by
hand.
- If the same markup would be written three times, make it a component in
`ui_components.js` first.
- Styling lives in `frontend/style.css` and uses the custom properties at the top of the
file. Do not put styles in JavaScript.

## Scratch files

- All scratch work goes into `/tmp/hanstheripper-dev`. That includes test binaries, generated
configurations, downloaded files, logs, and anything else that is not part of the repository.
- Never write to a file outside that directory and this repository.
- If a file ends up elsewhere by accident, remove it.
- Leave the scratch directory in place so the next session has somewhere to work.

## Current state

The Go service and the frontend exist and run. The configuration file, its reader, its writer,
its validation, and the configuration editor work. The database schema is applied at startup
(SQLite through the pure-Go driver) and holds discs and titles.

A disc can be scanned and mapped. A scan mounts the disc read-only with udisks, computes the
identity hash from the navigation files, runs `makemkvcon -r --minlength=0 info`, and records
the disc and its titles. A disc whose hash is already in the database is picked up from its
stored titles: the scan refreshes its format and last-seen time and makes it current without
running the MakeMKV info pass again. Only a new disc is read and recorded. A scan request
that arrives while a scan is queued or running, or while a rip holds the drive, is dropped at
once: the scan or the rip already reads the disc that is in the drive, and a disc cannot
change while it is being read. A new movie disc
is then looked up on TMDB with the Blu-ray disc
name, the name MakeMKV reports, and the mount label, in the language `default_language`
names. A movie is searched with the year from the disc name, then the year before it, then
without a year, and is mapped automatically when exactly one hit confirms it: the longest
title dominates the second longest and its duration matches the TMDB runtime within ten
percent. A television disc is never mapped automatically: a
season marker in the label, or a play-all, makes the disc a television disc, and the scan
leaves it in review for the operator. A play-all is a title whose segments are the
concatenation of the segments of other rippable titles and whose duration is the sum of
theirs; it supplies the episode order for the suggestion and the prefill. A disc without
either marker is searched as a movie. A multi-angle DVD reports
one title per angle of a program, all under the same source name, so the parse appends the
angle (`C1#1`, `C1#2`). The review form maps one angle for the whole disc, showing that
angle's titles and offering a switch when the disc has more than one; it starts on the angle
of the stored decision, and the automatic lookup uses the first angle, which is the copy a
player shows. A show and its season are
stored only when a mapping is written, so a later disc of the same season reuses the episode
list and continues the numbering; the stored list answers only the language it was fetched
in, so a disc that wants another language fetches the season again and replaces it. A show
and its seasons are removed when the last disc that refers to them is deleted or falls out
of the history; a row that never got a disc reference is removed by the same sweep. A
television disc, and a movie the lookup does not confirm, stay in review, where the operator
can search TMDB or say what it holds: a movie with one main feature, or a series with a season
and one episode per title, prefilled from the title lengths and segment maps. For a
television disc the lookup starts at the lowest episode number the operator typed into the
form, including one, so the operator sets the starting episode before searching when the
disc is not the first of the season. A TMDB search result fills the form with the matched
title, year, season, and episode titles but stores nothing; episode numbers the operator typed
are kept, and only their episode titles are replaced. The selected result lives in memory
until the operator saves it. The manual search
and the lookup of a selected result ask TMDB for the interface language, so the names the
operator picks and the library paths built from them are in the language the interface is in.
Applying the mapping stores the roles, the episode numbers, the optional episode titles, and a
library path for every produced title, and moves the disc to `ready`; for a television disc
the save also stores the show and season.

A lookup failure is logged and does not fail the scan. A disc whose label is generic is not
searched at all: searching a label such as `DVDVOLUME` would produce a confident-looking wrong
match.

Stream selection is generated from the configured languages. The interface shows per track
whether the rule keeps it, and a disc whose produced titles would be ripped without audio
stays in review with the reason `stream_selection` until the language list covers it. No
screen asks the operator to choose streams.

A mapped disc is ripped. Before the first title of a disc, the rip worker writes the selection
rule into the MakeMKV settings file under `makemkv_home` and resolves the title index by source
file name from the map the scan recorded, so the disc is not read a second time. An info pass
of its own is run only when no map exists: after a restart, or for a disc that the scan
recognised by its hash without reading the title list. The map is kept in memory and dropped
when the disc leaves the drive, because MakeMKV's index belongs to the run that produced it
and a later insertion may enumerate the same disc differently. Each title
is ripped into its own directory, verified with ffprobe against the duration MakeMKV reported,
and recorded. A failure is retried up to three times before the title becomes `failed`. The rip
loop stops claiming when the staging filesystem has no room for the largest remaining title
plus a margin, and ejects the disc once no title is left pending or ripping. Startup recovery
puts a rip that a shutdown interrupted back to pending.

A ripped title is encoded into one library file. The encode worker claims the oldest title
whose rip is finished and builds the encode from the stored ffprobe result of the ripped file:
the source height decides whether the format's scaling arguments apply, and each configured
audio target gets one track per kept language, chosen by channel count first and by the
lossless flag on a tie, so that a native mix is preferred over a downmix. The configured video
format names an entry in `presets.json`; the encoder turns it into the video flags, copies
every subtitle stream the rip left, and maps the chapters for a full-length title but not for a
split row. A non-empty `custom_args` replaces the generated video, audio, and subtitle flags.
The encode writes to a temporary name and is verified with ffprobe against the expected
duration, the picture height, one audio track per language and target with the declared codec,
and the copied subtitles. A channel count that is lower than the target and a lost chapter
list are warnings rather than failures, because channels are never invented. The file is
renamed only after it passes. A failure is retried up to three times before the title becomes
`failed`, and startup recovery puts an interrupted encode back to pending.

An encoded title is published into the library. The publish worker claims the oldest encoded
title, checks that the destination does not exist, creates the library directory, copies the
encoded file to a deterministic temporary name in that directory, flushes it, and renames it to
the mapped path, which is the step that makes the file visible. A file that already exists at
the destination is not overwritten: the title fails with a collision and waits for the
operator to remove or move the existing file; retrying cannot help while it is there. The
encoded file is deleted after the
rename, and the rip files stay until the disc is done. A failed publish goes back to `encoded`
while attempts are left and to `failed` after the third, so a repeated publish never encodes
the file again. Startup recovery inspects the destination and the temporary name of a row that
was left in `publishing` and finishes, renames, or repeats it instead of starting over blindly.
When the disc reaches `done`, its whole staging directory is removed, and a leftover directory
of a disc that is already done is removed at startup.

The MakeMKV key is managed. A `makemkv_key` entered in the configuration is written to
`settings.conf` and overrides the beta key. Without one, the server fetches the current beta
key from the MakeMKV forum when MakeMKV rejects the stored key or reports an expired
evaluation period, writes it to `settings.conf`, and retries the failed info or rip once. The
fetched key stays in `settings.conf`, so later jobs do not fetch it again; fetches are limited
to one every five minutes.

A failed title and a disc record can be dealt with from the interface. Retrying a title
resets the stage that did not finish and gives it a fresh set of attempts; which stage is
reset follows what is still on disk, so a publish that failed after a successful encode
copies the file again instead of encoding it, and a title whose ripped file is gone is ripped
again. Retrying a disc retries all of its failed titles. A failed title shows the message of
the stage that failed on its disc card, with a link to that stage's log. A failed scan stays
in the drive status; a disc that the hash identifies is picked up without another info run.
Deleting a disc
removes its titles, its record, and its staging directory, so the same disc can be scanned
and mapped again from scratch; files that were already published stay in the library. A disc
with a title that is ripping, encoding, or publishing cannot be deleted.

The dashboard shows CPU load, CPU temperature, memory use, and free space on the staging
filesystem. The interface polls `GET /api/system` every few seconds while the dashboard is
open; the values are not streamed, because the pipeline does not produce them. The handler
reads them from `/proc` and `/sys` on request, so one poll is a few small file reads and one
`statfs`. The CPU temperature prefers the CPU's own package sensor and falls back to a board
sensor; a machine without a readable sensor, and a staging directory that does not exist yet,
show a dash instead of a number.

The split and remap actions, the manual eject action, and the notes field are not written yet.
The split and remap actions are deliberately not planned. Their endpoints answer 501.
