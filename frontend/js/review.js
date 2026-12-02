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
import { api, createRefresh } from './api.js';
import { language, t } from './i18n.js';
import {
  Banner,
  Button,
  Card,
  DiscCard,
  Disclosure,
  EmptyState,
  Field,
  Layout,
  MappingSummary,
  NumberInput,
  ProblemList,
  Radio,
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
  // all is the whole disc list, including completed ones. The quick tap
  // continues the show of the disc that was handled before this one, which is
  // usually already in the history.
  all: [],
  // editor is the open mapping form. Only one disc is edited at a time, which
  // keeps the suggestions fetch to one request and the form to one place.
  editor: null,
};

const refresh = createRefresh(state, {
  request: () => api.listDiscs(),
  apply: (result) => {
    const all = result.discs || [];
    state.all = all;
    state.discs = all.filter((disc) => disc.state === 'needs_info');
    if (state.editor && !state.discs.some((disc) => disc.id === state.editor.discId)) {
      // The disc is no longer waiting for a decision, so the form has nothing
      // left to send.
      state.editor = null;
    }
  },
});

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
      // episode_manual marks a number the operator put in the box. The prefill
      // fills the boxes too, so only a marked number wins over a lookup.
      episode_manual: false,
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

// discAngles lists the angles the disc reports, in ascending order, and is
// empty for a disc that has none. Only a multi-angle DVD reports angles.
function discAngles(disc) {
  const angles = new Set();
  for (const title of disc.titles || []) {
    if (title.angle > 0) angles.add(title.angle);
  }
  return [...angles].sort((left, right) => left - right);
}

// defaultAngle is the angle the form starts on. A disc that was mapped before
// starts on the angle that was mapped, so reopening it shows the copy that was
// chosen; otherwise it is the first angle, which is the one a player shows.
function defaultAngle(disc) {
  const titles = disc.titles || [];
  const mapped = titles.find(
    (title) => title.angle > 0 && (title.role === 'main' || title.role === 'episode'),
  );
  if (mapped) return mapped.angle;

  const angles = discAngles(disc);
  return angles.length > 0 ? angles[0] : 1;
}

// angleLabel names an angle in the select and in the collapsed line of the
// angle disclosure. Angle one is called the default because it is the copy a
// player shows without anyone pressing the angle button.
function angleLabel(angle) {
  return t(angle === 1 ? 'review.angle.default' : 'review.angle.value', { angle });
}

function toggle(disc) {
  if (state.editor && state.editor.discId === disc.id) {
    state.editor = null;
    return;
  }

  const angle = defaultAngle(disc);
  state.editor = {
    discId: disc.id,
    angle,
    angles: discAngles(disc),
    angleLoading: false,
    loading: true,
    saving: false,
    // kindChosen is false on a disc the automatic lookup left unmapped. The
    // form stays behind the kind prompt until the operator says what the disc
    // holds, because a prefill for the other kind is a table to throw away.
    kindChosen: false,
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
    .getDiscMapping(disc.id, angle)
    .then((suggestions) => {
      const editor = state.editor;
      if (!editor || editor.discId !== disc.id) return;
      editor.suggestions = suggestions;
      // A disc that was mapped before starts from what is stored, so that
      // reopening it after a configuration change does not throw the
      // decisions away. Such a disc also skips the kind prompt: the operator
      // already said what it holds.
      editor.kindChosen = Boolean(suggestions.current);
      editor.decision = toForm(suggestions.current || suggestions.movie);
      // A stored mapping is the operator's decision, so a later lookup must
      // not renumber its episodes even though the numbers were not typed in
      // this session.
      if (suggestions.current) markStoredEpisodes(editor.decision);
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
  // Earlier results belong to the other kind, so they must not stay under a
  // form that now searches only this one.
  editor.lookup.results = [];
  editor.lookup.searched = false;
  editor.decision = toForm(editor.suggestions[kind === 'tv' ? 'tv' : 'movie']);
}

// chooseKind applies the suggestion for the kind the operator picked. It is
// the gate on an unmapped disc: only after this choice does the form appear.
function chooseKind(kind) {
  const editor = state.editor;
  if (!editor || !editor.suggestions) return;
  setKind(kind);
  editor.kindChosen = true;
}

// continuationShow is the disc the quick tap continues: the most recently seen
// disc that carries a mapped show. The list is most recent first, and a disc
// that is not mapped as a show is skipped.
function continuationShow(editor) {
  return (
    state.all.find(
      (disc) =>
        disc.id !== editor.discId &&
        disc.kind === 'tv' &&
        disc.tmdb_id > 0 &&
        disc.season > 0,
    ) || null
  );
}

// continueShow maps this disc as the next one of a show the operator handled
// before. The season is passed in because the disc may continue that season or
// start the one after it; the show is the same either way. The lookup still
// continues after the episodes another disc assigned, so a season with no
// mapping starts at episode one and a partly mapped one continues.
function continueShow(disc, season) {
  const editor = state.editor;
  if (!editor || !editor.suggestions) return;
  setKind('tv');
  editor.decision.season = season;
  editor.lookup.query = disc.title || '';
  editor.kindChosen = true;
  pickTMDB({ kind: 'tv', tmdb_id: disc.tmdb_id });
}

// setAngle changes which angle the form maps. The disc is ripped with one
// angle throughout, so the whole title decision is taken from the server's
// suggestion for the new angle; what the disc is called and which season it
// belongs to stay, because the angle does not change that.
function setAngle(angle) {
  const editor = state.editor;
  if (!editor || !editor.suggestions || angle === editor.angle || editor.angleLoading) return;

  editor.angle = angle;
  editor.angleLoading = true;
  editor.error = null;
  editor.problems = [];

  api
    .getDiscMapping(editor.discId, angle)
    .then((suggestions) => {
      if (!state.editor || state.editor.discId !== editor.discId) return;
      editor.suggestions = suggestions;

      const previous = editor.decision;
      const next = toForm(suggestions[previous.kind === 'tv' ? 'tv' : 'movie']);
      next.title = previous.title;
      next.year = previous.year;
      next.season = previous.season;
      editor.decision = next;

      // A picked TMDB result carries the episode numbers and titles, so it has
      // to be applied to the new angle instead of the plain prefill.
      if (editor.lookup.picked) pickTMDB(editor.lookup.picked);
    })
    .catch((error) => {
      if (state.editor && state.editor.discId === editor.discId) editor.error = error;
    })
    .finally(() => {
      if (state.editor && state.editor.discId === editor.discId) editor.angleLoading = false;
      m.redraw();
    });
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
// because a movie disc has exactly one. The form only offers a choice through
// the radio group, so the loop keeps the stored decision consistent and no
// click can leave the disc without a main feature.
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
    title.episode_manual = false;
    return;
  }
  title.role = 'episode';
  title.episode = number;
  title.episode_manual = true;
}

// searchTMDB asks the server for candidates of the kind the form holds. The
// result is a transient list in the editor; it is not stored and does not
// change the disc. The interface language goes along, so the names in the list
// are the ones the operator can read, and the ones a saved mapping will store.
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
    .searchTMDB(query, language(), editor.decision.kind)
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

// markStoredEpisodes treats the numbers of a stored mapping as the operator's
// decision, so a later lookup does not renumber them.
function markStoredEpisodes(decision) {
  if (!decision || decision.kind !== 'tv') return;
  for (const title of decision.titles) {
    if (title.role === 'episode' && title.episode > 0) title.episode_manual = true;
  }
}

// hasManualEpisodes reports whether the operator typed an episode number into
// the form. The prefill fills the boxes too, so only a marked number makes the
// form authoritative over the lookup's numbering.
function hasManualEpisodes(decision) {
  return Boolean(
    decision &&
      decision.kind === 'tv' &&
      decision.titles.some((title) => title.episode_manual && title.episode > 0),
  );
}

// startEpisode is the episode number the lookup should start at. A form whose
// numbers the operator typed has already decided which episodes the disc
// holds, so the lookup starts at the lowest of them, including one. A form
// without a typed number sends no hint, and the server continues after the
// episodes other discs assigned.
function startEpisode(decision) {
  if (!hasManualEpisodes(decision)) return 0;
  let start = 0;
  for (const title of decision.titles) {
    if (title.role !== 'episode' || !title.episode || title.episode < 1) continue;
    if (start === 0 || title.episode < start) start = title.episode;
  }
  return start;
}

// applyManualEpisodes keeps the episode numbers in the form once the operator
// has typed one, and takes the episode names from the season the lookup
// resolved. The lookup still supplies the show, the season, and the titles the
// form did not number.
function applyManualEpisodes(next, previous, episodes) {
  const names = new Map((episodes || []).map((episode) => [episode.number, episode.title]));
  const before = new Map(previous.titles.map((title) => [title.source_file_name, title]));
  for (const title of next.titles) {
    const old = before.get(title.source_file_name);
    if (!old || old.role !== 'episode' || !old.episode || old.episode < 1) continue;
    title.role = 'episode';
    title.episode = old.episode;
    title.episode_manual = true;
    title.episode_title = names.has(old.episode) ? names.get(old.episode) : old.episode_title;
  }
}

// pickTMDB asks the server what the selected result would map to. The server
// returns a decision, not a saved mapping, so the operator still reviews and
// saves the form. A result that does not confirm every title returns notes and
// a prefill instead of failing.
function pickTMDB(result) {
  const editor = state.editor;
  if (editor.lookup.loading) return;

  const previous = editor.decision;
  const keepEpisodes = hasManualEpisodes(previous);

  editor.lookup.loading = true;
  editor.lookup.error = null;
  editor.lookup.notes = [];
  editor.lookup.picked = result;
  // A chosen result closes the dropdown. If the lookup fails, the operator
  // searches again instead of looking at a list that is no longer current.
  editor.lookup.results = [];
  editor.lookup.searched = false;

  api
    .lookupDiscTMDB(editor.discId, {
      kind: result.kind,
      tmdb_id: result.tmdb_id,
      season: editor.decision.season || 1,
      start_episode: result.kind === 'tv' ? startEpisode(editor.decision) : 0,
      angle: editor.angle,
      language: language(),
    })
    .then((response) => {
      if (!state.editor || state.editor.discId !== editor.discId) return;
      const next = toForm(response.decision);
      if (keepEpisodes && next.kind === 'tv') {
        applyManualEpisodes(next, previous, response.episodes);
      }
      editor.decision = next;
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
// ones the disc will not rip. Titles of another angle are left out entirely:
// the disc is ripped with one angle, so a second copy of a program is not a
// separate decision. The threshold is the server's min_title_seconds, so the
// split agrees with what the prefill ignored. A title that already has a role
// is never folded away: a stored decision must not hide behind a fold.
function splitTitles(editor, decision) {
  const minSeconds = (editor.suggestions && editor.suggestions.min_title_seconds) || 0;
  const minimum = minSeconds * 1000;

  const rows = [];
  const folded = [];
  decision.titles.forEach((title, index) => {
    const angle = titleAngle(title.source_file_name);
    // Another angle is hidden only while it is ignored. A title that a stored
    // decision already produced stays visible, so a mapping that mixes angles
    // is shown instead of hidden.
    if (angle > 0 && angle !== editor.angle && title.role === 'ignore') return;

    const row = { title, index };
    const duration = titleDuration(title.source_file_name) || 0;
    if (title.role !== 'ignore' || duration >= minimum) rows.push(row);
    else folded.push(row);
  });
  return { rows, folded, minimum };
}

// assignmentCell is the one control of a row: which episode the title is, or
// which role it has. It is kept next to the facts rather than in a second
// form, so a row reads as one decision. A movie has one choice, not one role
// per row, so its control is a radio group of which at most one row is on.
function assignmentCell(title, index, isTV) {
  if (!isTV) {
    return m(Radio, {
      name: 'movie-main-feature',
      value: title.source_file_name,
      checked: title.role === 'main',
      label: `${t('role.main')}: ${title.source_file_name}`,
      onchange: () => setMovieMain(index),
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
    m('td', { class: 'mapping__streams' }, m(TrackChips, { kind: 'audio', tracks: titleTracks(name) })),
    m(
      'td',
      { class: 'mapping__streams' },
      m(TrackChips, { kind: 'subtitle', tracks: titleTracks(name) }),
    ),
    m(
      'td',
      { class: isTV ? 'mapping__assign' : 'mapping__assign mapping__assign--main' },
      assignmentCell(title, row.index, isTV),
    ),
  ]);
}

function mappingTable(rows, isTV) {
  return m('div', { class: 'table-wrap' }, [
    m('table', { class: 'table table--mapping' }, [
      m('thead', {}, [
        m('tr', {}, [
          m('th', {}, t('titles.source')),
          m('th', { class: 'table__number' }, t('titles.duration')),
          m('th', {}, t('titles.audio')),
          m('th', {}, t('titles.subtitle')),
          m('th', {}, isTV ? t('review.column.episode') : t('role.main')),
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
// titleAngle is the angle the disc reports for a title, or zero for a title
// that has none. Only a multi-angle DVD reports angles.
const titleAngle = (sourceName) => (titleFact(sourceName) || {}).angle || 0;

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
    'div',
    { class: 'mapping__lookup' },
    m(
      Disclosure,
      {
        summary: t('review.lookup.title'),
        open: !editor.decision.title || lookup.notes.length > 0 || Boolean(lookup.error),
      },
      [
        m('p', { class: 'mapping__lookup-description' }, t('review.lookup.description')),
        editor.decision.kind === 'tv'
          ? m('p', { class: 'mapping__lookup-note' }, t('review.lookup.startEpisodeNote'))
          : null,
        m('div', { class: 'mapping__search' }, [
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
            : null,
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
        lookup.searched && !lookup.loading && lookup.results.length === 0
          ? m('p', { class: 'muted' }, t('review.lookup.noResults'))
          : null,
      ],
    ),
  );
}

// kindPrompt is the first step on a disc the automatic lookup left unmapped.
// The operator says what the disc holds, or taps the show they were working
// through before; the form then opens with that prefill and the TMDB search.
function kindPrompt(editor) {
  const show = continuationShow(editor);

  return m('div', { class: 'mapping' }, [
    m('p', { class: 'mapping__prompt' }, t('review.prompt.title')),
    m('div', { class: 'mapping__actions' }, [
      m(Button, { variant: 'primary', onclick: () => chooseKind('movie') }, t('review.kind.movie')),
      m(Button, { variant: 'primary', onclick: () => chooseKind('tv') }, t('review.kind.tv')),
    ]),
    show
      ? m('div', { class: 'mapping__actions' }, [
          m(
            Button,
            { onclick: () => continueShow(show, show.season) },
            t('review.prompt.continue', {
              show: show.title || t('disc.unnamed'),
              season: show.season,
            }),
          ),
          m(
            Button,
            { onclick: () => continueShow(show, show.season + 1) },
            t('review.prompt.nextSeason', {
              show: show.title || t('disc.unnamed'),
              season: show.season + 1,
            }),
          ),
        ])
      : null,
  ]);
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

  if (!editor.kindChosen) return kindPrompt(editor);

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

    // The angle is not a normal decision. A disc is mapped and ripped with
    // the default angle unless the operator explicitly chose another one, so
    // the switch stays folded away and the common case never stops here.
    editor.angles.length > 1
      ? m(
          'div',
          { class: 'mapping__angle' },
          m(
            Disclosure,
            { summary: angleLabel(editor.angle) },
            m(
              Field,
              {
                id: 'mapping-angle',
                label: t('review.field.angle'),
                hint: t('review.field.angleHint'),
              },
              [
                m(Select, {
                  id: 'mapping-angle',
                  label: t('review.field.angle'),
                  value: String(editor.angle),
                  disabled: editor.angleLoading,
                  options: editor.angles.map((angle) => ({
                    value: String(angle),
                    label: angleLabel(angle),
                  })),
                  onchange: (value) => setAngle(Number(value)),
                }),
              ],
            ),
          ),
        )
      : null,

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

  return m(DiscCard, { key: disc.id, disc, hideTitles: true }, [
    disc.problems && disc.problems.length
      ? m(
          Banner,
          { kind: 'danger', title: t('review.problems.title') },
          m(ProblemList, { problems: disc.problems }),
        )
      : null,
    open ? null : m(MappingSummary, { disc }),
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
