# Interface translations

One file per language, named after its language tag: `en-US.json`, `de-DE.json`, and so on.
The tag is the same value the `default_language` setting holds and the same one TMDB
expects. Each file is a flat JSON object mapping a key to a string. The keys are namespaced
with dots and follow the place where the text appears: `nav.config`,
`section.storage.title`, `field.dbPath.hint`.

A `{name}` placeholder is replaced with the value passed when the text is looked up:

```json
{
  "tokens.remove": "Remove {token}",
  "audio.target": "Target {index}"
}
```

The placeholder names in a translation must match the English file, because the code passes
the same values for every language or none.

## Rules

- Every key in `en.json` must exist in each other file. A test is not needed for this; the
  lookup already falls back, so a missing key shows the English text.
- A missing English key shows the key itself, for example `nav.config`. This is intentional:
  it makes a broken lookup visible instead of hiding it.
- Only the interface is translated. The Go server answers in English, so error messages and
  validation problems that arrive from the API are shown exactly as they arrive.
- Do not translate configuration keys, program names (`makemkvcon`, `ffmpeg`, `ffprobe`),
  language codes (`eng`), file extensions, or ffmpeg arguments.

## Adding a language

Add `xx-YY.json` next to the existing files and add `{ code: 'xx-YY', label: '…' }` to the
`languages` list in `frontend/js/i18n.js`. The label is written in that language, so that a
reader can find their own entry in the switch. The file is picked up by the `go:embed`
directive in `frontend/embed.go` without further changes.

A browser preference that names the same base language is folded onto the new entry, so a
reader whose browser asks for `xx-ZZ` still gets `xx-YY`. A language with no catalogue at all
is not approximated: such a browser gets the `default_language` from the configuration, and
English when that setting names a language this build has no catalogue for.
