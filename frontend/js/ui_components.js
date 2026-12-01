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
// API. Only Layout and LanguageSwitch read the interface language, and only
// to label themselves.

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
    const { kind = 'neutral' } = attrs;

    return m('span', { class: c('badge', `badge--${kind}`) }, children);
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
    const current = m.route.get();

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
