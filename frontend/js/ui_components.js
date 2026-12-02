// Reusable UI components.
//
// The components that hold no state are POJO components: an object with a
// view method that reads its inputs from vnode.attrs and its children from
// vnode.children. TokenInput and LinesInput keep per-instance state, so they
// are closure components, which is how Mithril documents component state.
//
// Views do not build raw markup when a component here already does the job,
// and components are written in terms of each other (Section uses Card,
// Field uses the input components, TokenInput uses Button). Every component
// is presentational: it takes attrs and children and knows nothing about the
// API. Only Layout, LanguageSwitch, DiscCard, MappingSummary, and TitleTable
// read the interface language, and only to label themselves.

import m from './mithril.js';
import { language, languages, setLanguage, t } from './i18n.js';

const c = (...parts) => parts.filter(Boolean).join(' ');

// True when a child list carries no visible content. A button that shows only
// an icon borrows its title as the accessible label.
function blank(children) {
  if (children == null || children === false) return true;
  if (Array.isArray(children)) return children.every(blank);
  return typeof children === 'string' && children.trim() === '';
}

// --- buttons -------------------------------------------------------------

export const Button = {
  view: ({ attrs, children }) => {
    const { variant = 'secondary', type = 'button', disabled, title, onclick } = attrs;

    return m(
      'button',
      {
        type,
        title,
        disabled,
        class: c('btn', `btn--${variant}`),
        'aria-label': title && blank(children) ? title : undefined,
        onclick,
      },
      children,
    );
  },
};

// LinkButton is a route link that looks like a button, for an action that
// leads to another view rather than sending a request. Mithril's route link
// handles the click, so the interface never reloads.
export const LinkButton = {
  view: ({ attrs, children }) => {
    const { href, params, variant = 'secondary', title } = attrs;

    return m(
      m.route.Link,
      { href, params, title, class: c('btn', `btn--${variant}`) },
      children,
    );
  },
};

// LogLink opens a plain-text log from the server in a new tab. It is a normal
// link rather than a route link, because the response is not an interface
// page.
export const LogLink = {
  view: ({ attrs }) => {
    const { href, label } = attrs;

    return m('a', { href, target: '_blank', rel: 'noreferrer', class: 'log-link' }, label);
  },
};

// ConfirmButton runs an action only after a second click. The first click
// arms it and changes the label, so the operator sees what the next click
// will do; the arming ends after a few seconds on its own.
const confirmWindowMS = 5000;

export const ConfirmButton = {
  oninit: ({ state }) => {
    state.armed = false;
    state.timer = null;
  },
  onremove: ({ state }) => {
    clearTimeout(state.timer);
  },
  view: ({ attrs, state }) => {
    const { label, confirmLabel, onconfirm, variant, disabled } = attrs;

    return m(
      Button,
      {
        variant,
        disabled,
        onclick: () => {
          if (!state.armed) {
            state.armed = true;
            clearTimeout(state.timer);
            state.timer = setTimeout(() => {
              state.armed = false;
              m.redraw();
            }, confirmWindowMS);
            return;
          }

          clearTimeout(state.timer);
          state.armed = false;
          onconfirm();
        },
      },
      state.armed ? confirmLabel : label,
    );
  },
};

// --- surfaces ------------------------------------------------------------

export const Card = {
  view: ({ attrs, children }) => m('section', { class: c('card', attrs.class) }, children),
};

export const Section = {
  view: ({ attrs, children }) => {
    const { title, description, actions } = attrs;

    return m(Card, {}, [
      m('header', { class: 'section__head' }, [
        m('div', {}, [
          m('h2', { class: 'section__title' }, title),
          description ? m('p', { class: 'section__description' }, description) : null,
        ]),
        actions ? m('div', { class: 'section__actions' }, actions) : null,
      ]),
      m('div', { class: 'section__body' }, children),
    ]);
  },
};

// --- notices -------------------------------------------------------------

export const Banner = {
  view: ({ attrs, children }) => {
    const { kind = 'info', title } = attrs;

    return m(
      'div',
      { class: c('banner', `banner--${kind}`), role: kind === 'danger' ? 'alert' : 'status' },
      m('div', { class: 'banner__body' }, [
        title ? m('strong', { class: 'banner__title' }, title) : null,
        children ? m('div', { class: 'banner__text' }, children) : null,
      ]),
    );
  },
};

export const ProblemList = {
  view: ({ attrs }) => {
    const problems = attrs.problems;
    if (!problems || problems.length === 0) return null;

    return m(
      'ul',
      { class: 'problems' },
      problems.map((problem, index) => m('li', { key: index }, problem)),
    );
  },
};

export const Spinner = {
  view: ({ attrs }) => {
    const { label } = attrs;

    return m('div', { class: 'spinner', role: 'status' }, [
      m('span', { class: 'spinner__ring', 'aria-hidden': 'true' }),
      label ? m('span', {}, label) : null,
    ]);
  },
};

export const EmptyState = {
  view: ({ attrs, children }) => {
    const { title, description } = attrs;

    return m('div', { class: 'empty' }, [
      m('h2', { class: 'empty__title' }, title),
      description ? m('p', { class: 'empty__description' }, description) : null,
      children ? m('div', { class: 'empty__actions' }, children) : null,
    ]);
  },
};

export const Badge = {
  view: ({ attrs, children }) => {
    const { kind = 'neutral', title } = attrs;

    return m('span', { class: c('badge', `badge--${kind}`), title }, children);
  },
};

// ProgressBar shows the fraction of a rip or encode that is done. The value is
// a hint from the event stream; the title row is what the state badge shows.
export const ProgressBar = {
  view: ({ attrs }) => {
    const fraction = Math.max(0, Math.min(1, attrs.fraction || 0));
    const percent = Math.round(fraction * 100);

    return m('div', { class: 'progress-line' }, [
      m(
        'div',
        {
          class: 'progress',
          role: 'progressbar',
          'aria-valuemin': 0,
          'aria-valuemax': 100,
          'aria-valuenow': percent,
        },
        m('div', { class: 'progress__bar', style: { width: `${percent}%` } }),
      ),
      m('span', { class: 'progress__percent' }, `${percent}%`),
    ]);
  },
};

// --- form fields ---------------------------------------------------------

export const Field = {
  view: ({ attrs, children }) => {
    const { id, label, hint, error, wide } = attrs;

    return m('div', { class: c('field', wide && 'field--wide', error && 'field--invalid') }, [
      m('label', { class: 'field__label', for: id }, label),
      children,
      hint ? m('p', { class: 'field__hint' }, hint) : null,
      error ? m('p', { class: 'field__error', role: 'alert' }, error) : null,
    ]);
  },
};

export const TextInput = {
  view: ({ attrs }) => {
    const {
      id,
      value,
      oninput,
      type = 'text',
      placeholder,
      disabled,
      autocomplete = 'off',
      mono,
      invalid,
      min,
      max,
      step,
      inputmode,
    } = attrs;

    return m('input', {
      id,
      type,
      value: value ?? '',
      placeholder,
      disabled,
      autocomplete,
      spellcheck: false,
      min,
      max,
      step,
      inputmode,
      class: c('input', mono && 'input--mono', invalid && 'input--invalid'),
      'aria-invalid': invalid ? 'true' : undefined,
      oninput: oninput ? (event) => oninput(event.target.value, event) : undefined,
    });
  },
};

export const NumberInput = {
  view: ({ attrs }) => {
    const { id, value, onchange, min, max, step = 1, placeholder, disabled, invalid } = attrs;

    return m(TextInput, {
      id,
      type: 'number',
      value,
      min,
      max,
      step,
      placeholder,
      disabled,
      invalid,
      inputmode: 'numeric',
      oninput: (raw) => {
        if (raw === '') {
          onchange(null, raw);
          return;
        }
        const parsed = Number(raw);
        if (Number.isFinite(parsed)) onchange(parsed, raw);
      },
    });
  },
};

export const Toggle = {
  view: ({ attrs }) => {
    const { label, hint, checked, onchange, disabled } = attrs;

    return m('label', { class: c('toggle', disabled && 'toggle--disabled') }, [
      m('input', {
        type: 'checkbox',
        class: 'toggle__input',
        checked,
        disabled,
        onchange: (event) => onchange(event.target.checked),
      }),
      m('span', { class: 'toggle__track', 'aria-hidden': 'true' }, m('span', { class: 'toggle__thumb' })),
      m('span', { class: 'toggle__text' }, [
        m('span', { class: 'toggle__label' }, label),
        hint ? m('span', { class: 'toggle__hint' }, hint) : null,
      ]),
    ]);
  },
};

// Select is a native dropdown. The value lives in the parent, so the selected
// entry is derived from the props on every render.
export const Select = {
  view: ({ attrs }) => {
    const { id, value, options = [], onchange, disabled, label } = attrs;

    return m(
      'select',
      {
        id,
        class: 'select',
        disabled,
        'aria-label': label,
        value: value ?? '',
        onchange: (event) => onchange(event.target.value),
      },
      options.map((option) => m('option', { key: option.value, value: option.value }, option.label)),
    );
  },
};

// Radio is one option of a single-choice group. The inputs of a group share
// the name, which is what makes the browser enforce the choice, and the input
// carries no visible label because the row it sits in names the choice. The
// caller passes that name as the accessible label. The label element around
// the input is what a click hits, so the caller sizes it to the tap target it
// needs; the circle itself stays small.
export const Radio = {
  view: ({ attrs }) => {
    const { name, value, checked, onchange, label, disabled } = attrs;

    return m('label', { class: 'radio' }, [
      m('input', {
        type: 'radio',
        name,
        value,
        checked,
        disabled,
        'aria-label': label,
        onchange: (event) => onchange(event.target.checked),
      }),
    ]);
  },
};

// TokenInput keeps the half-typed token locally so that typing and committing
// tokens does not lose the rest of the draft.
export function TokenInput() {
  let draft = '';

  return {
    view: ({ attrs }) => {
      const { id, value = [], onchange, placeholder, disabled } = attrs;

      function commit() {
        const parts = draft
          .split(/[\s,]+/)
          .map((part) => part.trim().toLowerCase())
          .filter(Boolean);
        draft = '';
        if (parts.length === 0) return;

        const next = value.slice();
        for (const part of parts) {
          if (!next.includes(part)) next.push(part);
        }
        onchange(next);
      }

      return m('div', { class: c('tokens', disabled && 'tokens--disabled') }, [
        value.map((token) =>
          m('span', { class: 'token', key: token }, [
            m('span', { class: 'token__text' }, token),
            disabled
              ? null
              : m('button', {
                  type: 'button',
                  class: 'token__remove',
                  title: t('tokens.remove', { token }),
                  'aria-label': t('tokens.remove', { token }),
                  onclick: () => onchange(value.filter((item) => item !== token)),
                }, '×'),
          ]),
        ),
        m('input', {
          id,
          class: 'token-input',
          value: draft,
          disabled,
          placeholder: value.length === 0 ? placeholder : '',
          spellcheck: false,
          oninput: (event) => {
            draft = event.target.value;
            if (/[,\s]$/.test(draft)) commit();
          },
          onkeydown: (event) => {
            if (event.key === 'Enter' || event.key === ',') {
              event.preventDefault();
              commit();
            }
            if (event.key === 'Backspace' && draft === '' && value.length > 0) {
              onchange(value.slice(0, -1));
            }
          },
          onblur: commit,
        }),
      ]);
    },
  };
}

// LinesInput keeps the raw text locally so that pressing Enter does not
// collapse the newline, and reports the trimmed non-empty lines upwards.
export function LinesInput() {
  let draft = '';

  return {
    oninit: ({ attrs }) => {
      draft = (attrs.value || []).join('\n');
    },
    view: ({ attrs }) => {
      const { id, onchange, rows = 4, placeholder, disabled } = attrs;

      return m('textarea', {
        id,
        rows,
        placeholder,
        disabled,
        spellcheck: false,
        class: 'textarea',
        value: draft,
        oninput: (event) => {
          draft = event.target.value;
          onchange(
            draft
              .split('\n')
              .map((line) => line.trim())
              .filter(Boolean),
          );
        },
      });
    },
  };
}

// Disclosure hides optional settings behind one line of text. The line is the
// button, so a collapsed group still says what it would change.
//
// open is driven from above: a group whose settings are already in use opens
// by itself and stays open. Closing is left to the operator, so clearing the
// last line of a text box does not fold the box away under the cursor.
export function Disclosure() {
  let open = false;
  let forced = false;

  return {
    oninit: ({ attrs }) => {
      open = Boolean(attrs.open);
      forced = Boolean(attrs.open);
    },
    view: ({ attrs, children }) => {
      const { summary, tone } = attrs;
      if (Boolean(attrs.open) !== forced) {
        forced = Boolean(attrs.open);
        if (forced) open = true;
      }

      return m(
        'div',
        { class: c('disclosure', open && 'disclosure--open', tone && `disclosure--${tone}`) },
        [
          m(
            'button',
            {
              type: 'button',
              class: 'disclosure__summary',
              'aria-expanded': open ? 'true' : 'false',
              onclick: () => {
                open = !open;
              },
            },
            [m('span', { class: 'disclosure__marker', 'aria-hidden': 'true' }), m('span', {}, summary)],
          ),
          open ? m('div', { class: 'disclosure__body' }, children) : null,
        ],
      );
    },
  };
}

// --- discs ---------------------------------------------------------------

// formatDuration renders milliseconds as h:mm:ss. Anything under an hour is
// shown as m:ss, which is how MakeMKV reports a short title.
export function formatDuration(milliseconds) {
  if (!milliseconds || milliseconds < 0) return '0:00';
  const total = Math.round(milliseconds / 1000);
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = total % 60;
  const pad = (value) => String(value).padStart(2, '0');
  return hours > 0 ? `${hours}:${pad(minutes)}:${pad(seconds)}` : `${minutes}:${pad(seconds)}`;
}

// formatSize renders bytes with a unit. The library deals with gigabytes, so a
// value without a unit would be unreadable.
export function formatSize(bytes) {
  if (!bytes || bytes < 0) return '0 MB';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let index = 0;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index += 1;
  }
  const digits = value >= 100 || index === 0 ? 0 : 1;
  return `${value.toFixed(digits)} ${units[index]}`;
}

const badgeKindByState = {
  needs_info: 'warning',
  error: 'danger',
  done: 'success',
  ready: 'info',
  analyzing: 'info',
  active: 'info',
};

// stateBadgeKind maps a disc state to the badge colour. An unknown state is
// neutral rather than invisible.
export function stateBadgeKind(state) {
  return badgeKindByState[state] || 'neutral';
}

function codecName(codec) {
  if (!codec) return '';
  // MakeMKV reports codec ids such as V_MPEG2 and A_AC3. The prefix only says
  // which kind of stream it is, which the group already shows.
  return codec.replace(/^[VA]S?_/, '').replace(/_/g, ' ');
}

// languageFlags maps the language codes a disc reports to a country flag. A
// flag is a country rather than a language, so the table keeps one agreed
// country per language and shows the language code beside it. Unknown and
// untagged languages get no flag.
const languageFlags = {
  en: '🇬🇧',
  eng: '🇬🇧',
  de: '🇩🇪',
  ger: '🇩🇪',
  deu: '🇩🇪',
  fr: '🇫🇷',
  fre: '🇫🇷',
  fra: '🇫🇷',
  es: '🇪🇸',
  spa: '🇪🇸',
  it: '🇮🇹',
  ita: '🇮🇹',
  ja: '🇯🇵',
  jpn: '🇯🇵',
  zh: '🇨🇳',
  chi: '🇨🇳',
  zho: '🇨🇳',
  pt: '🇵🇹',
  por: '🇵🇹',
  ru: '🇷🇺',
  rus: '🇷🇺',
  nl: '🇳🇱',
  dut: '🇳🇱',
  nld: '🇳🇱',
  sv: '🇸🇪',
  swe: '🇸🇪',
  no: '🇳🇴',
  nor: '🇳🇴',
  nob: '🇳🇴',
  nno: '🇳🇴',
  da: '🇩🇰',
  dan: '🇩🇰',
  fi: '🇫🇮',
  fin: '🇫🇮',
  pl: '🇵🇱',
  pol: '🇵🇱',
  cs: '🇨🇿',
  cze: '🇨🇿',
  ces: '🇨🇿',
  el: '🇬🇷',
  gre: '🇬🇷',
  ell: '🇬🇷',
  tr: '🇹🇷',
  tur: '🇹🇷',
  ko: '🇰🇷',
  kor: '🇰🇷',
  ar: '🇸🇦',
  ara: '🇸🇦',
  hu: '🇭🇺',
  hun: '🇭🇺',
  ro: '🇷🇴',
  rum: '🇷🇴',
  ron: '🇷🇴',
  uk: '🇺🇦',
  ukr: '🇺🇦',
  he: '🇮🇱',
  heb: '🇮🇱',
  hi: '🇮🇳',
  hin: '🇮🇳',
  th: '🇹🇭',
  tha: '🇹🇭',
  vi: '🇻🇳',
  vie: '🇻🇳',
  id: '🇮🇩',
  ind: '🇮🇩',
  ms: '🇲🇾',
  may: '🇲🇾',
  msa: '🇲🇾',
  is: '🇮🇸',
  ice: '🇮🇸',
  isl: '🇮🇸',
  hr: '🇭🇷',
  hrv: '🇭🇷',
  sr: '🇷🇸',
  srp: '🇷🇸',
  sk: '🇸🇰',
  slo: '🇸🇰',
  slk: '🇸🇰',
  sl: '🇸🇮',
  slv: '🇸🇮',
  bg: '🇧🇬',
  bul: '🇧🇬',
  et: '🇪🇪',
  est: '🇪🇪',
  lv: '🇱🇻',
  lav: '🇱🇻',
  lt: '🇱🇹',
  lit: '🇱🇹',
};

function languageFlag(code) {
  const language = String(code || '').toLowerCase().split(/[-_]/)[0];
  return languageFlags[language] || '';
}

// trackText is one kept track or one line of the hidden list: the flag first,
// then what the stream carries. An unknown or untagged language has no flag,
// so its code stays visible. A known language is not spelled out twice, except
// in the hidden list: that list is where the operator looks for a language to
// add to the configuration, so it shows the code beside the flag.
function trackText(track, withLanguageCode) {
  const code = String(track.language || '').trim();
  const flag = languageFlag(code);
  let language = flag || code || t('tracks.untagged');
  if (withLanguageCode && flag && code) language = `${flag} ${code}`;
  const parts = [
    language,
    codecName(track.codec),
    track.channels && track.channels > 2 ? `${track.channels}ch` : '',
    track.forced ? t('tracks.forced') : '',
  ];
  return parts.filter(Boolean).join(' · ');
}

// HiddenTracks is the small control behind the kept streams. Opening it on
// hover and on focus keeps the dropped languages out of the way without
// hiding them from an operator who looks for them. The notice names the one
// place that decides whether they are ripped, and each line carries the
// language code that goes there.
const HiddenTracks = {
  view: ({ attrs }) => {
    const tracks = attrs.tracks || [];

    return m('div', { class: 'tracks__more' }, [
      m(
        'button',
        {
          type: 'button',
          class: 'tracks__more-button',
          'aria-label': t('tracks.hiddenLabel'),
        },
        `+${tracks.length}`,
      ),
      m('div', { class: 'tracks__popup', role: 'tooltip' }, [
        m('span', { class: 'tracks__popup-title' }, t('tracks.hiddenTitle')),
        m(
          'ul',
          { class: 'tracks__popup-list' },
          tracks.map((track, index) => m('li', { key: index }, trackText(track, true))),
        ),
        m('span', { class: 'tracks__popup-note' }, t('tracks.hiddenHint')),
      ]),
    ]);
  },
};

// TrackChips lists one kind of stream from a title. Video is left out because
// every title carries exactly one video stream and the preview would only add
// noise. A language the configured rule drops is behind a small count instead
// of standing in the main list.
export const TrackChips = {
  view: ({ attrs }) => {
    const tracks = (attrs.tracks || []).filter((track) => track.kind === attrs.kind);
    if (tracks.length === 0) return m('span', { class: 'muted' }, t('tracks.noneKind'));

    const kept = tracks.filter((track) => track.kept);
    const hidden = tracks.filter((track) => !track.kept);

    return m('div', { class: 'chips' }, [
      kept.map((track, index) =>
        m(Badge, { key: `kept-${index}`, kind: 'neutral' }, trackText(track)),
      ),
      hidden.length ? m(HiddenTracks, { tracks: hidden }) : null,
    ]);
  },
};

// TitleTable lists the titles of one disc: what a scan found, and what the
// pipeline has decided about each one. Every column is a fact the server
// reported; nothing is inferred here.
//
// A produced title shows the episode name when the operator gave one. The
// library path is not shown: it is long, it repeats the disc's own name, and
// the operator reads this table to check which title is which, not to find a
// file. The path is in the cell's title attribute for the case where it is
// needed.
//
// producedOnly narrows the table to the titles the pipeline will rip and drops
// the stream columns. The dashboard uses it for the discs in progress, where
// the ignored titles and their tracks are noise.
//
// publishedOnly is the record of a finished disc: only the titles that
// actually reached the library are listed, and the stream columns, the state,
// the progress, and the size are left out. A skipped title, one that failed,
// the audio and subtitle tracks the encode chose, and the size of the rip on
// the disc are details of the work, not of what the operator now has; the
// published file has a different size anyway.
export const TitleTable = {
  view: ({ attrs }) => {
    const finished = attrs.publishedOnly === true;
    const titles = (attrs.titles || []).filter((title) => {
      if (finished) return title.pub_state === 'published';
      return !attrs.producedOnly || title.role === 'main' || title.role === 'episode';
    });
    const progress = attrs.progress || {};
    if (titles.length === 0) {
      return m('p', { class: 'muted' }, t('titles.empty'));
    }

    return m('div', { class: 'table-wrap' }, [
      m('table', { class: 'table' }, [
        m('thead', {}, [
          m('tr', {}, [
            m('th', {}, t('titles.source')),
            m('th', { class: 'table__number' }, t('titles.duration')),
            finished ? null : m('th', { class: 'table__number' }, t('titles.size')),
            m('th', { class: 'table__number' }, t('titles.chapters')),
            attrs.producedOnly || finished ? null : m('th', {}, t('titles.audio')),
            attrs.producedOnly || finished ? null : m('th', {}, t('titles.subtitle')),
            m('th', {}, t('titles.role')),
            finished ? null : m('th', {}, t('titles.state')),
            finished ? null : m('th', {}, t('titles.progress')),
          ]),
        ]),
        m(
          'tbody',
          {},
          titles.map((title) => {
            const failure = titleFailure(title);
            return m(
              'tr',
              { key: title.id },
              [
                m(
                  'td',
                  { class: 'table__mono', title: title.out_path || undefined },
                  [
                    m('div', {}, title.source_file_name),
                    title.episode_title
                      ? m('div', { class: 'table__note' }, title.episode_title)
                      : null,
                  ],
                ),
                m('td', { class: 'table__number' }, formatDuration(title.duration_ms)),
                finished
                  ? null
                  : m('td', { class: 'table__number' }, formatSize(title.size_bytes)),
                m('td', { class: 'table__number' }, String(title.chapters || 0)),
                attrs.producedOnly || finished
                  ? null
                  : m('td', {}, m(TrackChips, { kind: 'audio', tracks: title.tracks })),
                attrs.producedOnly || finished
                  ? null
                  : m('td', {}, m(TrackChips, { kind: 'subtitle', tracks: title.tracks })),
                m('td', {}, m(Badge, { kind: title.role === 'unknown' ? 'warning' : 'neutral' }, roleText(title))),
                finished
                  ? null
                  : m('td', {}, [
                      titleState(title),
                      failure ? m('div', { class: 'table__error' }, failure.message) : null,
                      failure && failure.logPath
                        ? m(LogLink, {
                            href: `/api/titles/${title.id}/log`,
                            label: t('titles.viewLog'),
                          })
                        : null,
                    ]),
                finished
                  ? null
                  : m('td', {}, [
                      progress[title.id]
                        ? m(ProgressBar, { fraction: progress[title.id].fraction })
                        : null,
                    ]),
              ],
            );
          }),
        ),
      ]),
    ]);
  },
};

// titleState names where a produced title stands in the two state machines.
// An ignored title has no state worth showing: the role already says that it
// is never ripped. A published title is shown by the publish state, because
// that is the one the operator waits for.
function titleState(title) {
  if (title.role === 'ignore' || title.role === 'unknown') return null;

  const state = publicationState(title) || ripState(title);
  const failure = titleFailure(title);
  return m(Badge, { kind: state.kind, title: failure ? failure.message : undefined }, t(state.key));
}

// titleFailure is the error the operator needs to read. Encode and publish
// share one state, so its message wins when that stage failed.
function titleFailure(title) {
  if (title.pub_state === 'failed' && title.pub_error) {
    return { message: title.pub_error, logPath: title.pub_log_path };
  }
  if (title.rip_state === 'failed' && title.rip_error) {
    return { message: title.rip_error, logPath: title.rip_log_path };
  }
  return null;
}

function publicationState(title) {
  switch (title.pub_state) {
    case 'published':
      return { key: 'pub.state.published', kind: 'success' };
    case 'failed':
      return { key: 'pub.state.failed', kind: 'danger' };
    case 'publishing':
      return { key: 'pub.state.publishing', kind: 'info' };
    case 'encoding':
      return { key: 'pub.state.encoding', kind: 'info' };
    case 'encoded':
      return { key: 'pub.state.encoded', kind: 'info' };
    default:
      return null;
  }
}

function ripState(title) {
  switch (title.rip_state) {
    case 'ripping':
      return { key: 'rip.state.ripping', kind: 'info' };
    case 'ripped':
      return { key: 'rip.state.ripped', kind: 'info' };
    case 'failed':
      return { key: 'rip.state.failed', kind: 'danger' };
    case 'skipped':
      return { key: 'rip.state.skipped', kind: 'muted' };
    default:
      return { key: 'rip.state.pending', kind: 'neutral' };
  }
}

// roleText names what a title is used for. An episode carries its number,
// because "Episode" alone does not say which one.
function roleText(title) {
  if (title.role === 'episode' && title.episode) {
    return `${t('role.episode')} ${title.episode}`;
  }
  return t(`role.${title.role}`);
}

// MappingSummary is what the review list shows for a disc that is not being
// edited: only the titles the stored mapping will rip, in the order the disc
// plays them, instead of every stream the scan found. A disc without a
// mapping has nothing to list, so it falls back to the scan's statistics and
// says that a decision is still missing.
export const MappingSummary = {
  view: ({ attrs }) => {
    const disc = attrs.disc;
    const titles = disc.titles || [];
    const produced = titles
      .map((title, index) => ({ title, index }))
      .filter((entry) => entry.title.role === 'main' || entry.title.role === 'episode')
      .sort((left, right) => {
        if (left.title.role !== right.title.role) {
          return left.title.role === 'main' ? -1 : 1;
        }
        const numbers = (left.title.episode || 0) - (right.title.episode || 0);
        return numbers || left.index - right.index;
      })
      .map((entry) => entry.title);

    if (produced.length === 0) return missingMapping(titles);

    const duration = produced.reduce((sum, title) => sum + (title.duration_ms || 0), 0);
    const size = produced.reduce((sum, title) => sum + (title.size_bytes || 0), 0);

    return m('div', { class: 'mapping-summary' }, [
      m('div', { class: 'mapping-summary__facts' }, [
        m('span', { class: 'mapping-summary__label' }, t('review.summary.toRip')),
        m('span', {}, producedCount(produced)),
        duration > 0 ? m('span', {}, formatDuration(duration)) : null,
        size > 0 ? m('span', {}, formatSize(size)) : null,
      ]),
      m(
        'ul',
        { class: 'mapping-summary__list' },
        produced.map((title) => producedItem(title)),
      ),
    ]);
  },
};

// producedCount names what the mapping rips. A television disc counts
// episodes, because that is what the operator recognises it by; a mix or a
// movie counts titles.
function producedCount(titles) {
  const episodes = titles.filter((title) => title.role === 'episode').length;
  if (episodes > 0 && episodes === titles.length) {
    return episodes === 1
      ? t('review.summary.oneEpisode')
      : t('review.summary.episodes', { count: episodes });
  }
  return titles.length === 1
    ? t('review.summary.oneTitle')
    : t('review.summary.titles', { count: titles.length });
}

// producedItem is one title that will be ripped. The episode title is the
// name when the operator gave one, and the source file name stays visible
// beside it so that the row still points at the disc.
function producedItem(title) {
  const episode = title.role === 'episode' && title.episode;
  const named = episode && title.episode_title;

  return m('li', { key: title.source_file_name, class: 'mapping-summary__item' }, [
    m(
      'span',
      { class: 'mapping-summary__slot' },
      episode
        ? m(Badge, { kind: 'info' }, t('review.summary.episode', { number: episode }))
        : m(Badge, { kind: 'neutral' }, t('role.main')),
    ),
    m(
      'span',
      { class: c('mapping-summary__name', !named && 'mapping-summary__name--mono') },
      named ? title.episode_title : title.source_file_name,
    ),
    named ? m('span', { class: 'mapping-summary__source' }, title.source_file_name) : null,
    m('span', { class: 'mapping-summary__duration' }, formatDuration(title.duration_ms)),
  ]);
}

// missingMapping is the fallback for a disc that has not been decided yet. It
// reports what the scan found instead of an empty list, and a disc that was
// mapped to rip nothing gets the matching sentence.
function missingMapping(titles) {
  if (titles.length === 0) return m('p', { class: 'muted' }, t('titles.empty'));

  const longest = titles.reduce((maximum, title) => Math.max(maximum, title.duration_ms || 0), 0);
  const size = titles.reduce((sum, title) => sum + (title.size_bytes || 0), 0);
  const decided = titles.some((title) => title.role !== 'unknown');

  return m('div', { class: 'mapping-summary mapping-summary--empty' }, [
    m('div', { class: 'mapping-summary__facts' }, [
      m('span', { class: 'mapping-summary__label' }, t('review.summary.scanned')),
      m(
        'span',
        {},
        titles.length === 1
          ? t('review.summary.oneTitle')
          : t('review.summary.titles', { count: titles.length }),
      ),
      longest > 0
        ? m('span', {}, t('review.summary.longest', { duration: formatDuration(longest) }))
        : null,
      size > 0 ? m('span', {}, formatSize(size)) : null,
    ]),
    m(
      'p',
      { class: 'mapping-summary__note' },
      t(decided ? 'review.summary.nothing' : 'review.summary.unmapped'),
    ),
  ]);
}

// DiscCard is one disc with its titles. It is used by the dashboard, the
// review list, and the history, so it takes no actions of its own. hideTitles
// lets a view show its own content in place of the read-only title list; the
// review list uses it for the mapping summary and the mapping form.
// producedOnly narrows the title list to the titles that will be ripped.
// publishedOnly narrows it to the titles that were published and leaves the
// detail columns out; the history uses it for the record of a finished disc.
export const DiscCard = {
  view: ({ attrs, children }) => {
    const disc = attrs.disc;

    return m(Card, { class: 'disc' }, [
      m('header', { class: 'disc__head' }, [
        m('div', { class: 'disc__identity' }, [
          m('h3', { class: 'disc__label' }, discHeading(disc)),
          m('p', { class: 'disc__meta' }, [
            t(`format.${disc.format}`),
            // The volume label is what a disc is called before it has been
            // mapped. Afterwards the work names the card and the label moves
            // here, where it still identifies the pressing.
            disc.title && disc.label ? ` · ${disc.label}` : '',
            ' · ',
            m('span', { class: 'disc__id', title: disc.id }, disc.id.slice(0, 12)),
          ]),
        ]),
        m('div', { class: 'disc__badges' }, [
          disc.state_reason
            ? m(Badge, { kind: 'warning' }, t(`reason.${disc.state_reason}`))
            : null,
          m(Badge, { kind: stateBadgeKind(disc.state) }, t(`disc.state.${disc.state}`)),
        ]),
      ]),
      children || null,
      attrs.hideTitles ? null : m(TitleTable, {
        titles: disc.titles,
        progress: attrs.progress,
        producedOnly: attrs.producedOnly,
        publishedOnly: attrs.publishedOnly,
      }),
    ]);
  },
};

// discHeading is what a disc is called on screen. For a mapped disc that is
// the work it holds, because the volume label belongs to the pressing rather
// than to the film; an unmapped disc falls back to its label.
function discHeading(disc) {
  if (!disc.title) return disc.label || t('disc.unnamed');

  const name = disc.year ? `${disc.title} (${disc.year})` : disc.title;
  if (disc.kind !== 'tv') return name;

  const season = String(disc.season ?? 0).padStart(2, '0');
  return `${name} · ${t('disc.season', { season })}`;
}

// --- layout --------------------------------------------------------------

const navigation = [
  { path: '/dashboard', key: 'nav.dashboard' },
  { path: '/review', key: 'nav.review' },
  { path: '/history', key: 'nav.history' },
  { path: '/config', key: 'nav.config' },
];

// LanguageSwitch is the control in the top bar. The choice is kept by the
// i18n module, which redraws after the catalogue is in place.
export const LanguageSwitch = {
  view: () =>
    m(Select, {
      label: t('language.label'),
      value: language(),
      options: languages.map((item) => ({ value: item.code, label: item.label })),
      onchange: (code) => setLanguage(code),
    }),
};

export const Layout = {
  view: ({ attrs, children }) => {
    const { title, subtitle, actions } = attrs;
    // A route may carry a query string, such as the disc a review link names.
    // The navigation highlights the path, which is the same either way.
    const current = m.route.get().split('?')[0];

    return [
      m('header', { class: 'topbar' }, [
        m('div', { class: 'topbar__inner' }, [
          m(m.route.Link, { href: '/dashboard', class: 'brand' }, [
            m('span', { class: 'brand__mark', 'aria-hidden': 'true' }),
            m('span', { class: 'brand__name' }, 'hanstheripper'),
          ]),
          m(
            'nav',
            { class: 'nav', 'aria-label': t('nav.label') },
            navigation.map((item) =>
              m(
                m.route.Link,
                {
                  key: item.path,
                  href: item.path,
                  class: c('nav__link', current === item.path && 'nav__link--active'),
                },
                t(item.key),
              ),
            ),
          ),
          m('div', { class: 'topbar__end' }, m(LanguageSwitch, {})),
        ]),
      ]),
      m('main', { class: 'main' }, [
        m('div', { class: 'page' }, [
          m('div', { class: 'page__head' }, [
            m('div', {}, [
              m('h1', { class: 'page__title' }, title),
              subtitle ? m('p', { class: 'page__subtitle' }, subtitle) : null,
            ]),
            actions ? m('div', { class: 'page__actions' }, actions) : null,
          ]),
          children,
        ]),
      ]),
      m('footer', { class: 'footer' }, 'hanstheripper'),
    ];
  },
};
