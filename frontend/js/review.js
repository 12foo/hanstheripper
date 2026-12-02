// The review view: the discs that need a decision from the operator.
//
// Mapping is manual because there is no metadata lookup yet. The server
// suggests a mapping for a movie and one for a television disc, and the
// operator corrects what it got wrong: which title is the film, which titles
// are episodes, and what the work is called. The joined title list is sent
// back as one decision, because a disc that is stored half mapped would have
// library paths for some titles and none for others.
//
// Nothing here asks which streams to choose. The stream list shows what the
// configured language rule keeps, and when a title would be ripped without
// audio the server says so and the disc stays in this list until the language
// list in the configuration covers the disc.

import m from './mithril.js';
import { api } from './api.js';
import { t } from './i18n.js';
import {
  Banner,
  Button,
  Card,
  DiscCard,
  Disclosure,
  EmptyState,
  Field,
  Layout,
  NumberInput,
  ProblemList,
  Section,
  Select,
  Spinner,
  TextInput,
  TrackChips,
  formatDuration,
} from './ui_components.js';

const state = {
  loading: false,
  loaded: false,
  error: null,
  discs: [],
  // editor is the open mapping form. Only one disc is edited at a time, which
  // keeps the suggestions fetch to one request and the form to one place.
  editor: null,
};

function refresh() {
  if (state.loading) return;
  state.loading = true;

  api
    .listDiscs('needs_info')
    .then((result) => {
      state.discs = result.discs || [];
      state.error = null;
      if (state.editor && !state.discs.some((disc) => disc.id === state.editor.discId)) {
        // The disc is no longer waiting for a decision, so the form has
        // nothing left to send.
        state.editor = null;
      }
    })
    .catch((error) => {
      state.error = error;
    })
    .finally(() => {
      state.loading = false;
      state.loaded = true;
      m.redraw();
    });
}

let unsubscribe = null;

function watch() {
  if (unsubscribe) return;
  unsubscribe = api.events({
    scan_changed: refresh,
    disc_changed: refresh,
    title_changed: refresh,
  });
}

// toForm turns a decision from the server into the shape the inputs edit. An
// unset number stays null so that an empty box means "not this", not zero.
function toForm(decision) {
  return {
    kind: decision.kind === 'tv' ? 'tv' : 'movie',
    title: decision.title || '',
    year: decision.year || null,
    season: decision.season ?? 1,
    titles: (decision.titles || []).map((title) => ({
      source_file_name: title.source_file_name,
      role: title.role === 'main' || title.role === 'episode' ? title.role : 'ignore',
      episode: title.episode || null,
      episode_title: title.episode_title || '',
    })),
  };
}

// toPayload sends exactly the fields the endpoint reads, and clears the fields
// that only apply to the other kind so that a value cannot survive a switch.
function toPayload(decision) {
  const isTV = decision.kind === 'tv';
  return {
    kind: decision.kind,
    title: decision.title.trim(),
    year: decision.year || 0,
    season: isTV ? (decision.season ?? 1) : 0,
    titles: decision.titles.map((title) => ({
      source_file_name: title.source_file_name,
      role: title.role,
      episode: title.role === 'episode' && title.episode ? title.episode : 0,
      episode_title: title.role === 'episode' ? title.episode_title.trim() : '',
    })),
  };
}

function toggle(disc) {
  if (state.editor && state.editor.discId === disc.id) {
    state.editor = null;
    return;
  }

  state.editor = {
    discId: disc.id,
    loading: true,
    saving: false,
    error: null,
    problems: [],
    suggestions: null,
    decision: null,
    lookup: {
      query: '',
      loading: false,
      searched: false,
      error: null,
      results: [],
      notes: [],
      // picked is the TMDB result the current decision came from. A change
      // of the season has to be looked up again, because it is a different
      // episode list, and the picked result is what makes that possible.
      picked: null,
    },
  };

  api
    .getDiscMapping(disc.id)
    .then((suggestions) => {
      const editor = state.editor;
      if (!editor || editor.discId !== disc.id) return;
      editor.suggestions = suggestions;
      // A disc that was mapped before starts from what is stored, so that
      // reopening it after a configuration change does not throw the
      // decisions away.
      editor.decision = toForm(suggestions.current || suggestions.movie);
    })
    .catch((error) => {
      if (state.editor && state.editor.discId === disc.id) {
        state.editor.error = error;
      }
    })
    .finally(() => {
      if (state.editor && state.editor.discId === disc.id) state.editor.loading = false;
      m.redraw();
    });
}

// setKind replaces the form with the suggestion for the new kind. The two
// kinds have different shapes, so an edit of one cannot be carried into the
// other; the operator picks what the disc holds first.
function setKind(kind) {
  const editor = state.editor;
  if (!editor.suggestions) return;
  editor.lookup.picked = null;
  editor.decision = toForm(editor.suggestions[kind === 'tv' ? 'tv' : 'movie']);
}

// relookupSeason asks the server again what a picked series maps to for the
// season now in the form. Episode numbers and titles belong to the season, so
// keeping the previous decision would name season N with the episodes of
// season 1.
function relookupSeason() {
  const editor = state.editor;
  const picked = editor.lookup.picked;
  if (!picked || picked.kind !== 'tv' || editor.lookup.loading) return;
  pickTMDB(picked);
}

// setMovieMain makes one title the main feature and everything else ignored,
// because a movie disc has exactly one.
function setMovieMain(index) {
  state.editor.decision.titles.forEach((title, i) => {
    title.role = i === index ? 'main' : 'ignore';
  });
}

// setEpisode sets or clears the episode number of one title. An empty box
// means the title is ignored, which is what an extra is.
function setEpisode(index, number) {
  const title = state.editor.decision.titles[index];
  if (number == null || number < 1) {
    title.role = 'ignore';
    title.episode = null;
    title.episode_title = '';
    return;
  }
  title.role = 'episode';
  title.episode = number;
}

// searchTMDB asks the server for movie and show candidates. The result is a
// transient list in the editor; it is not stored and does not change the disc.
function searchTMDB() {
  const editor = state.editor;
  const query = editor.lookup.query.trim();
  if (!query || editor.lookup.loading) return;

  editor.lookup.loading = true;
  editor.lookup.error = null;
  editor.lookup.results = [];
  editor.lookup.notes = [];
  editor.lookup.searched = false;

  api
    .searchTMDB(query)
    .then((result) => {
      if (!state.editor || state.editor.discId !== editor.discId) return;
      editor.lookup.results = result.results || [];
      editor.lookup.searched = true;
    })
    .catch((error) => {
      if (!state.editor || state.editor.discId !== editor.discId) return;
      editor.lookup.error = error;
    })
    .finally(() => {
      if (state.editor && state.editor.discId === editor.discId) {
        editor.lookup.loading = false;
      }
      m.redraw();
    });
}

// pickTMDB asks the server what the selected result would map to. The server
// returns a decision, not a saved mapping, so the operator still reviews and
// saves the form. A result that does not confirm every title returns notes and
// a prefill instead of failing.
function pickTMDB(result) {
  const editor = state.editor;
  if (editor.lookup.loading) return;

  editor.lookup.loading = true;
  editor.lookup.error = null;
  editor.lookup.notes = [];
  editor.lookup.picked = result;

  api
    .lookupDiscTMDB(editor.discId, {
      kind: result.kind,
      tmdb_id: result.tmdb_id,
      season: editor.decision.season || 1,
    })
    .then((response) => {
      if (!state.editor || state.editor.discId !== editor.discId) return;
      editor.decision = toForm(response.decision);
      editor.lookup.notes = response.notes || [];
    })
    .catch((error) => {
      if (!state.editor || state.editor.discId !== editor.discId) return;
      editor.lookup.error = error;
    })
    .finally(() => {
      if (state.editor && state.editor.discId === editor.discId) {
        editor.lookup.loading = false;
      }
      m.redraw();
    });
}

function save() {
  const editor = state.editor;
  editor.saving = true;
  editor.error = null;
  editor.problems = [];

  api
    .putDiscMapping(editor.discId, toPayload(editor.decision))
    .then((disc) => {
      editor.saving = false;
      if (disc.state === 'needs_info') {
        // The mapping is stored, but the disc cannot be ripped yet. Keep the
        // form open so the operator sees what to change.
        editor.problems = disc.problems || [];
        const index = state.discs.findIndex((item) => item.id === disc.id);
        if (index >= 0) state.discs[index] = disc;
      } else {
        state.editor = null;
        refresh();
      }
    })
    .catch((error) => {
      editor.saving = false;
      editor.error = error;
      editor.problems = (error.data && error.data.problems) || [];
    })
    .finally(() => m.redraw());
}

const nextYear = () => new Date().getFullYear() + 1;

// splitTitles divides the decisions into the titles the operator maps and the
// ones the disc will not rip. The threshold is the server's min_title_seconds,
// so the split agrees with what the prefill ignored. A title that already has
// a role is never folded away: a stored decision must not hide behind a fold.
function splitTitles(editor, decision) {
  const minSeconds = (editor.suggestions && editor.suggestions.min_title_seconds) || 0;
  const minimum = minSeconds * 1000;

  const rows = [];
  const folded = [];
  decision.titles.forEach((title, index) => {
    const row = { title, index };
    const duration = titleDuration(title.source_file_name) || 0;
    if (title.role !== 'ignore' || duration >= minimum) rows.push(row);
    else folded.push(row);
  });
  return { rows, folded, minimum };
}

// assignmentCell is the one control of a row: which episode the title is, or
// which role it has. It is kept next to the facts rather than in a second
// form, so a row reads as one decision.
function assignmentCell(title, index, isTV) {
  if (!isTV) {
    return m(Select, {
      id: `role-${index}`,
      label: t('titles.role'),
      value: title.role,
      options: [
        { value: 'main', label: t('role.main') },
        { value: 'ignore', label: t('role.ignore') },
      ],
      onchange: (value) => {
        if (value === 'main') setMovieMain(index);
        else title.role = 'ignore';
      },
    });
  }

  return m('div', { class: 'mapping__episode' }, [
    m(NumberInput, {
      id: `episode-${index}`,
      value: title.role === 'episode' ? title.episode : null,
      min: 1,
      placeholder: t('review.field.episodePlaceholder'),
      onchange: (value) => setEpisode(index, value),
    }),
    title.role === 'episode'
      ? m(TextInput, {
          id: `episode-title-${index}`,
          value: title.episode_title,
          placeholder: t('review.field.episodeTitlePlaceholder'),
          oninput: (value) => {
            title.episode_title = value;
          },
        })
      : null,
  ]);
}

// mappingRow shows one title: what it is, how long it runs, which streams the
// configuration keeps, and what it becomes. The size is left out on purpose;
// it says nothing about which title is which and only widens the table.
function mappingRow(row, isTV) {
  const title = row.title;
  const name = title.source_file_name;

  return m('tr', { key: name }, [
    m('td', { class: 'table__mono' }, name),
    m('td', { class: 'table__number' }, formatDuration(titleDuration(name))),
    m('td', { class: 'mapping__streams' }, m(TrackChips, { tracks: titleTracks(name) })),
    m('td', { class: 'mapping__assign' }, assignmentCell(title, row.index, isTV)),
  ]);
}

function mappingTable(rows, isTV) {
  return m('div', { class: 'table-wrap' }, [
    m('table', { class: 'table table--mapping' }, [
      m('thead', {}, [
        m('tr', {}, [
          m('th', {}, t('titles.source')),
          m('th', { class: 'table__number' }, t('titles.duration')),
          m('th', {}, t('titles.tracks')),
          m('th', {}, isTV ? t('review.column.episode') : t('titles.role')),
        ]),
      ]),
      m(
        'tbody',
        {},
        rows.map((row) => mappingRow(row, isTV)),
      ),
    ]),
  ]);
}

// foldedSummary is the line that opens the fold. One title and several titles
// are separate texts because a count in front of a plural noun reads wrong in
// both languages once the count is one.
function foldedSummary(count, minimum) {
  const duration = formatDuration(minimum);
  if (count === 1) return t('review.folded.one', { duration });
  return t('review.folded.summary', { count, duration });
}

// The form edits the decision, not the disc, so the facts a decision does not
// carry (durations, streams) are read from the disc the form belongs to.
function currentDisc() {
  const editor = state.editor;
  if (!editor) return null;
  return state.discs.find((disc) => disc.id === editor.discId) || null;
}

function titleFact(sourceName) {
  const disc = currentDisc();
  if (!disc) return null;
  return (disc.titles || []).find((title) => title.source_file_name === sourceName) || null;
}

const titleDuration = (sourceName) => (titleFact(sourceName) || {}).duration_ms;
const titleTracks = (sourceName) => (titleFact(sourceName) || {}).tracks;

// lookupView is the fallback for a disc the automatic lookup left in review.
// A search result only fills the form; it is saved when the operator saves
// the mapping, so an unsuccessful pick leaves nothing behind.
//
// The search is the first thing on the form while the disc has no title, and
// folds away once the prefill named one: the operator maps from the suggestion
// in that case, and the search is the exception. It opens by itself again when
// the lookup has something to say.
function lookupView(editor) {
  const lookup = editor.lookup;

  return m(
    Disclosure,
    {
      summary: t('review.lookup.title'),
      open: !editor.decision.title || lookup.notes.length > 0 || Boolean(lookup.error),
    },
    [
      m('p', { class: 'mapping__lookup-description' }, t('review.lookup.description')),
      m('div', { class: 'mapping__lookup-row' }, [
        m(Field, { id: 'tmdb-query', label: t('review.lookup.query') }, [
          m(TextInput, {
            id: 'tmdb-query',
            value: lookup.query,
            placeholder: t('review.lookup.placeholder'),
            oninput: (value) => {
              lookup.query = value;
            },
          }),
        ]),
        m(
          Button,
          { variant: 'secondary', disabled: lookup.loading, onclick: searchTMDB },
          lookup.loading ? t('review.lookup.searching') : t('review.lookup.search'),
        ),
      ]),
      lookup.error
        ? m(Banner, { kind: 'danger', title: t('review.lookup.failed') }, [
            m('p', {}, lookup.error.message),
            lookup.error.data && lookup.error.data.problems
              ? m(ProblemList, { problems: lookup.error.data.problems })
              : null,
          ])
        : null,
      lookup.notes.length
        ? m(
            Banner,
            { kind: 'info', title: t('review.lookup.notesTitle') },
            m(
              'ul',
              { class: 'mapping__notes' },
              lookup.notes.map((note, index) => m('li', { key: index }, note)),
            ),
          )
        : null,
      lookup.results.length
        ? m(
            'ul',
            { class: 'mapping__results' },
            lookup.results.map((result) =>
              m('li', { key: `${result.kind}-${result.tmdb_id}`, class: 'mapping__result' }, [
                m('div', { class: 'mapping__result-text' }, [
                  m('strong', {}, result.title || t('review.lookup.untitled')),
                  result.year ? m('span', { class: 'muted' }, ` (${result.year})`) : null,
                  m(
                    'span',
                    { class: 'mapping__result-kind' },
                    t(result.kind === 'tv' ? 'review.kind.tv' : 'review.kind.movie'),
                  ),
                ]),
                m(Button, { onclick: () => pickTMDB(result) }, t('review.lookup.use')),
              ]),
            ),
          )
        : lookup.searched && !lookup.loading
          ? m('p', { class: 'muted' }, t('review.lookup.noResults'))
          : null,
    ],
  );
}

function editorView() {
  const editor = state.editor;
  if (editor.loading) {
    return m('div', { class: 'mapping' }, m(Spinner, { label: t('review.loading') }));
  }
  if (!editor.decision) {
    return m(
      'div',
      { class: 'mapping' },
      m(
        Banner,
        { kind: 'danger', title: t('review.loadFailed') },
        (editor.error && editor.error.message) || '',
      ),
    );
  }

  const decision = editor.decision;
  const isTV = decision.kind === 'tv';
  const { rows, folded, minimum } = splitTitles(editor, decision);

  return m('div', { class: 'mapping' }, [
    lookupView(editor),
    m('div', { class: 'mapping__fields' }, [
      m(Field, { id: 'mapping-kind', label: t('review.kind.label') }, [
        m(Select, {
          id: 'mapping-kind',
          label: t('review.kind.label'),
          value: decision.kind,
          options: [
            { value: 'movie', label: t('review.kind.movie') },
            { value: 'tv', label: t('review.kind.tv') },
          ],
          onchange: setKind,
        }),
      ]),
      m(Field, { id: 'mapping-title', label: isTV ? t('review.field.show') : t('review.field.title') }, [
        m(TextInput, {
          id: 'mapping-title',
          value: decision.title,
          oninput: (value) => {
            decision.title = value;
            // The decision is no longer the picked metadata, so a later
            // season change must not replace the title with it.
            state.editor.lookup.picked = null;
          },
        }),
      ]),
      m(
        Field,
        {
          id: 'mapping-year',
          label: t('review.field.year'),
          hint: isTV ? t('review.field.yearHintTV') : t('review.field.yearHintMovie'),
        },
        [
          m(NumberInput, {
            id: 'mapping-year',
            value: decision.year,
            min: 1888,
            max: nextYear(),
            onchange: (value) => {
              decision.year = value;
            },
          }),
        ],
      ),
      isTV
        ? m(Field, { id: 'mapping-season', label: t('review.field.season') }, [
            m(NumberInput, {
              id: 'mapping-season',
              value: decision.season,
              min: 0,
              onchange: (value) => {
                decision.season = value ?? 1;
                relookupSeason();
              },
            }),
          ])
        : null,
    ]),

    editor.problems.length
      ? m(Banner, { kind: 'danger', title: t('review.problems.title') }, m(ProblemList, { problems: editor.problems }))
      : null,

    rows.length ? mappingTable(rows, isTV) : null,
    folded.length
      ? m(
          Disclosure,
          {
            // Without a rippable title the fold is the whole table, so it
            // starts open rather than showing an empty form.
            open: rows.length === 0,
            summary: foldedSummary(folded.length, minimum),
          },
          mappingTable(folded, isTV),
        )
      : null,

    m('div', { class: 'mapping__actions' }, [
      m(
        Button,
        { variant: 'primary', disabled: editor.saving, onclick: save },
        editor.saving ? t('review.saving') : t('review.save'),
      ),
      m(
        Button,
        {
          onclick: () => {
            state.editor = null;
          },
        },
        t('review.cancel'),
      ),
    ]),
  ]);
}

function isMapped(disc) {
  return (disc.titles || []).some((title) => title.role !== 'unknown');
}

function discCard(disc) {
  const open = state.editor && state.editor.discId === disc.id;

  return m(DiscCard, { key: disc.id, disc, hideTitles: open }, [
    disc.problems && disc.problems.length
      ? m(
          Banner,
          { kind: 'danger', title: t('review.problems.title') },
          m(ProblemList, { problems: disc.problems }),
        )
      : null,
    m('div', { class: 'disc__actions' }, [
      m(
        Button,
        { variant: open ? 'secondary' : 'primary', onclick: () => toggle(disc) },
        open ? t('review.close') : isMapped(disc) ? t('review.edit') : t('review.open'),
      ),
    ]),
    open ? editorView() : null,
  ]);
}

export const Review = {
  oninit: () => {
    watch();
    refresh();
  },
  view: () => {
    let body;
    if (!state.loaded) {
      body = m(Card, {}, m(Spinner, { label: t('discs.loading') }));
    } else if (state.error) {
      body = m(Card, {}, m(Banner, { kind: 'danger', title: t('discs.loadFailed') }, state.error.message));
    } else if (state.discs.length === 0) {
      body = m(
        Card,
        {},
        m(EmptyState, { title: t('review.empty.title'), description: t('review.empty.description') }),
      );
    } else {
      body = m(
        'div',
        { class: 'stack' },
        state.discs.map((disc) => discCard(disc)),
      );
    }

    return m(Layout, { title: t('nav.review'), subtitle: t('page.review.description') }, [
      m(Section, { title: t('review.title'), description: t('review.description') }, body),
    ]);
  },
};
