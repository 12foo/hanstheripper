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

The Go skeleton and the first frontend exist. Running the binary without arguments serves
the interface with defaults beside the executable; no configuration file is required. The
configuration file, its reader, its writer, its validation, and the configuration editor
work. The interfaces of the pipeline stages and the external drivers are fixed, and the
HTTP server starts. Most implementation functions return `stub.ErrNotImplemented`, so the
shape of the system can be reviewed without pretending that behaviour exists. The database
schema, the drivers, and the pipeline loops are not written yet.
