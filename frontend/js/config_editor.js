// The configuration editor. It reads and writes the TOML file through the
// API. Most saves are applied to the running server; db_path still needs a
// restart, and a save is refused while pipeline work is running.

import m from './mithril.js';
import { api } from './api.js';
import { languages, t } from './i18n.js';
import {
  Badge,
  Banner,
  Button,
  Card,
  Disclosure,
  Field,
  Layout,
  LinesInput,
  NumberInput,
  ProblemList,
  Section,
  Select,
  Spinner,
  TextInput,
  Toggle,
  TokenInput,
} from './ui_components.js';

// The video formats are not listed here. The server owns them, because a
// format is an ffmpeg argument list and the same table decides what the
// encoder emits. The editor receives the list with the configuration and shows
// each id as it is.

export function ConfigEditor() {
  const state = {
    status: 'loading', // loading | ready | error
    error: null,
    data: null, // { path, restart_required, load_error, config }
    saving: false,
    saved: false,
    saveError: null,
    problems: [],
    dirty: false,
    formatCheck: null, // { status: 'checking' | 'ok' | 'error', format, error }
  };

  let formatCheckToken = 0;

  async function load() {
    state.status = 'loading';
    state.error = null;
    state.formatCheck = null;
    formatCheckToken += 1;
    m.redraw();
    try {
      state.data = await api.getConfig();
      state.status = 'ready';
      state.dirty = Boolean(state.data.load_error);
      checkCurrentFormat();
    } catch (err) {
      state.status = 'error';
      state.error = err;
    }
    m.redraw();
  }

  async function checkFormat(format) {
    const token = ++formatCheckToken;
    state.formatCheck = { status: 'checking', format, error: null };
    m.redraw();

    try {
      const result = await api.checkVideoFormat(format);
      if (token !== formatCheckToken) return;
      state.formatCheck = result.ok
        ? { status: 'ok', format, error: null }
        : { status: 'error', format, error: result.error || '' };
    } catch (err) {
      if (token !== formatCheckToken) return;
      state.formatCheck = { status: 'error', format, error: err.message };
    }
    m.redraw();
  }

  function checkCurrentFormat() {
    const format = state.data && state.data.config.encode.video.format;
    if (!format || !toolReady('ffmpeg')) {
      formatCheckToken += 1;
      state.formatCheck = null;
      return;
    }
    checkFormat(format);
  }

  function update(patch) {
    Object.assign(state.data.config, patch);
    state.dirty = true;
    state.saved = false;
  }

  function payload(config) {
    return {
      ...config,
      min_title_seconds: Number(config.min_title_seconds ?? 0),
      encode_workers: Number(config.encode_workers ?? 0),
      encode: { ...config.encode },
      audio_targets: (config.audio_targets || []).map((target) => ({
        ...target,
        channels: Number(target.channels ?? 0),
      })),
    };
  }

  async function save(event) {
    if (event) event.preventDefault();
    if (state.saving) return;

    state.saving = true;
    state.saved = false;
    state.saveError = null;
    state.problems = [];
    m.redraw();

    try {
      await api.saveConfig(payload(state.data.config));
      state.saved = true;
      state.dirty = false;
      try {
        state.data = await api.getConfig();
        checkCurrentFormat();
      } catch {
        // The save succeeded; keep the values that are on screen.
      }
    } catch (err) {
      state.saveError = err;
      state.problems = (err.data && err.data.problems) || [];
    } finally {
      state.saving = false;
      m.redraw();
    }
  }

  // --- small helpers that keep the form sections readable -----------------

  function textField(key, label, opts = {}) {
    return m(Field, { id: key, label, hint: opts.hint, wide: opts.wide }, [
      m(TextInput, {
        id: key,
        value: state.data.config[key],
        mono: opts.mono,
        type: opts.type,
        placeholder: opts.placeholder,
        autocomplete: opts.autocomplete,
        oninput: (value) => update({ [key]: value }),
      }),
    ]);
  }

  function numberField(key, label, opts = {}) {
    return m(Field, { id: key, label, hint: opts.hint }, [
      m(NumberInput, {
        id: key,
        value: state.data.config[key],
        min: opts.min,
        max: opts.max,
        onchange: (value) => update({ [key]: value }),
      }),
    ]);
  }

  function timeoutField(key, label) {
    return m(Field, { id: key, label, hint: t('timeout.hint') }, [
      m(TextInput, {
        id: key,
        value: state.data.config[key],
        mono: true,
        placeholder: '6h',
        oninput: (value) => update({ [key]: value }),
      }),
    ]);
  }

  // --- views ---------------------------------------------------------------

  // The banners appear at the top of the form, in a fixed order. They carry no
  // keys: a fragment may contain either all keyed or all unkeyed vnodes, and
  // the sections that follow them in the form are unkeyed.
  function banners() {
    const items = [];

    if (state.saveError) {
      items.push(
        m(Banner, { kind: 'danger', title: t('config.saveFailed') }, [
          m('p', {}, state.saveError.message),
          m(ProblemList, { problems: state.problems }),
        ]),
      );
    }
    if (state.data.load_error) {
      items.push(
        m(
          Banner,
          { kind: 'warning', title: t('config.readFailed') },
          [
            m('p', {}, t('config.readFailedBody')),
            m('p', { class: 'banner__mono' }, state.data.load_error),
          ],
        ),
      );
    }
    if (state.data.restart_required) {
      items.push(m(Banner, { kind: 'info' }, t('config.restartNotice')));
    }
    if (state.saved) {
      items.push(
        m(
          Banner,
          { kind: 'success' },
          state.data.restart_required ? t('config.savedRestart') : t('config.savedApplied'),
        ),
      );
    }

    return items;
  }

  function driveSection() {
    return m(
      Section,
      {
        title: t('section.drive.title'),
        description: t('section.drive.description'),
      },
      m('div', { class: 'form-grid' }, [
        textField('device', t('field.device.label'), {
          mono: true,
          hint: t('field.device.hint'),
        }),
      ]),
    );
  }

  function storageSection() {
    return m(
      Section,
      {
        title: t('section.storage.title'),
        description: t('section.storage.description'),
      },
      m('div', { class: 'form-grid' }, [
        textField('db_path', t('field.dbPath.label'), { mono: true, wide: true }),
        textField('staging_dir', t('field.stagingDir.label'), { mono: true }),
        textField('movies_root', t('field.moviesRoot.label'), { mono: true }),
        textField('tv_root', t('field.tvRoot.label'), { mono: true }),
      ]),
    );
  }

  // The default language is offered from the interface languages, because
  // those are the tags this build has a label for. A value from the file that
  // is not among them keeps its place in the list and is shown as itself, so
  // a hand-edited tag is visible instead of being silently replaced.
  function defaultLanguageOptions(current) {
    const options = languages.map((item) => ({ value: item.code, label: `${item.label} (${item.code})` }));
    if (current && !options.some((option) => option.value === current)) {
      options.push({ value: current, label: current });
    }
    return options;
  }

  function toolsSection() {
    const config = state.data.config;
    return m(
      Section,
      {
        title: t('section.tools.title'),
        description: t('section.tools.description'),
      },
      m('div', { class: 'form-grid' }, [
        textField('makemkvcon', 'makemkvcon', { mono: true }),
        textField('makemkv_home', t('field.makemkvHome.label'), {
          mono: true,
          hint: t('field.makemkvHome.hint'),
        }),
        m(
          Field,
          {
            id: 'makemkv_key',
            label: t('field.makemkvKey.label'),
            hint: config.makemkv_key_set ? t('field.makemkvKey.hintSet') : t('field.makemkvKey.hintMissing'),
          },
          m(TextInput, {
            id: 'makemkv_key',
            type: 'password',
            autocomplete: 'new-password',
            value: config.makemkv_key,
            placeholder: config.makemkv_key_set
              ? t('field.makemkvKey.placeholderSet')
              : t('field.makemkvKey.placeholderMissing'),
            oninput: (value) => update({ makemkv_key: value }),
          }),
        ),
        textField('ffmpeg', 'ffmpeg', { mono: true }),
        textField('ffprobe', 'ffprobe', { mono: true }),
        m(
          Field,
          {
            id: 'tmdb_api_key',
            label: t('field.tmdbKey.label'),
            hint: config.tmdb_api_key_set ? t('field.tmdbKey.hintSet') : t('field.tmdbKey.hintMissing'),
          },
          m(TextInput, {
            id: 'tmdb_api_key',
            type: 'password',
            autocomplete: 'new-password',
            value: config.tmdb_api_key,
            placeholder: config.tmdb_api_key_set
              ? t('field.tmdbKey.placeholderSet')
              : t('field.tmdbKey.placeholderMissing'),
            oninput: (value) => update({ tmdb_api_key: value }),
          }),
        ),
        m(
          Field,
          {
            id: 'default_language',
            label: t('field.defaultLanguage.label'),
            hint: t('field.defaultLanguage.hint'),
          },
          m(Select, {
            id: 'default_language',
            value: config.default_language,
            options: defaultLanguageOptions(config.default_language),
            onchange: (value) => update({ default_language: value }),
          }),
        ),
      ]),
    );
  }

  function behaviourSection() {
    return m(
      Section,
      {
        title: t('section.behaviour.title'),
        description: t('section.behaviour.description'),
      },
      m('div', { class: 'form-grid' }, [
        numberField('min_title_seconds', t('field.minTitle.label'), {
          hint: t('field.minTitle.hint'),
          min: 1,
        }),
        numberField('encode_workers', t('field.workers.label'), {
          hint: t('field.workers.hint'),
          min: 1,
        }),
        m(
          Field,
          { label: t('field.automaticMapping.label') },
          m(Toggle, {
            label: t('toggle.automaticMapping.label'),
            hint: t('toggle.automaticMapping.hint'),
            checked: state.data.config.automatic_mapping,
            onchange: (checked) => update({ automatic_mapping: checked }),
          }),
        ),
        m(
          Field,
          { label: t('field.streams.label') },
          m(Toggle, {
            label: t('toggle.ripAll.label'),
            hint: t('toggle.ripAll.hint'),
            checked: state.data.config.rip_all_streams,
            onchange: (checked) => update({ rip_all_streams: checked }),
          }),
        ),
      ]),
    );
  }

  // toolReady reports whether the server found the executable for a tool.
  // A response without the status keeps the controls visible.
  function toolReady(name) {
    return !state.data.tools || state.data.tools[name] !== false;
  }

  function toolWarning(titleKey, bodyKey, path) {
    return m(Banner, { kind: 'warning', title: t(titleKey) }, [
      m('p', {}, t(bodyKey, { path })),
    ]);
  }

  function languageSection() {
    if (!toolReady('makemkv')) {
      return toolWarning(
        'config.makemkvMissing.title',
        'config.makemkvMissing.body',
        state.data.config.makemkvcon,
      );
    }

    return m(
      Section,
      {
        title: t('section.languages.title'),
        description: t('section.languages.description'),
      },
      m('div', { class: 'form-grid' }, [
        m(Field, { id: 'audio_langs', label: t('field.audioLangs.label') }, [
          m(TokenInput, {
            id: 'audio_langs',
            value: state.data.config.audio_langs,
            placeholder: 'eng',
            onchange: (value) => update({ audio_langs: value }),
          }),
        ]),
        m(Field, { id: 'subtitle_langs', label: t('field.subtitleLangs.label') }, [
          m(TokenInput, {
            id: 'subtitle_langs',
            value: state.data.config.subtitle_langs,
            placeholder: 'eng',
            onchange: (value) => update({ subtitle_langs: value }),
          }),
        ]),
      ]),
    );
  }

  function timeoutSection() {
    return m(
      Section,
      {
        title: t('section.timeouts.title'),
        description: t('section.timeouts.description'),
      },
      m('div', { class: 'form-grid' }, [
        timeoutField('probe_timeout', t('field.probeTimeout.label')),
        timeoutField('info_timeout', t('field.infoTimeout.label')),
        timeoutField('rip_timeout', t('field.ripTimeout.label')),
        timeoutField('encode_timeout', t('field.encodeTimeout.label')),
      ]),
    );
  }

  function formatCheckStatus() {
    const check = state.formatCheck;
    if (!check) return null;

    if (check.status === 'checking') {
      return m('div', { class: 'format-check' }, m(Badge, {}, t('formatCheck.checking')));
    }
    if (check.status === 'ok') {
      return m(
        'div',
        { class: 'format-check' },
        m(Badge, { kind: 'success' }, `✓ ${t('formatCheck.ok')}`),
      );
    }
    return m('div', { class: 'format-check' }, [
      m(Badge, { kind: 'danger' }, t('formatCheck.failed')),
      check.error ? m('span', { class: 'format-check__error' }, check.error) : null,
    ]);
  }

  // videoSection offers the formats the server sends. The arguments behind a
  // format are the encoder's business; the editor only shows the name.
  function videoSection() {
    const encode = state.data.config.encode;
    const formats = state.data.encode_presets || [];
    const chosen = encode.video.format;
    const custom = hasCustomArgs();

    return m(
      Section,
      {
        title: t('section.video.title'),
        description: t('section.video.description'),
      },
      m('div', { class: 'form-grid' }, [
        m(
          Field,
          {
            id: 'encode-format',
            label: t('field.format.label'),
            hint: custom ? t('field.format.hintCustom') : null,
          },
          [
            m(Select, {
              id: 'encode-format',
              value: chosen,
              disabled: custom,
              options: formats.map((preset) => ({ value: preset.id, label: preset.name || preset.id })),
              onchange: (value) => {
                updateVideo({ format: value });
                checkFormat(value);
              },
            }),
            formatCheckStatus(),
          ],
        ),
      ]),
    );
  }

  // customArgsSection is the escape hatch and comes after everything it
  // replaces, so that nobody edits a format and the list wondering which one
  // wins. An empty list is folded away: it is not part of the configuration
  // most operators run, and a visible box would invite filling it for no
  // reason. A non-empty list is open and says that it is in force.
  function customArgsSection() {
    const active = hasCustomArgs();

    return m(
      Section,
      {
        title: t('section.customArgs.title'),
        description: t('section.customArgs.description'),
      },
      m(
        Disclosure,
        {
          open: active,
          tone: 'warning',
          summary: t(active ? 'field.customArgs.promptActive' : 'field.customArgs.promptEmpty'),
        },
        m('div', { class: 'form-grid' }, [
          m(
            Field,
            {
              id: 'encode-custom-args',
              label: t('field.customArgs.label'),
              hint: t('field.customArgs.hint'),
              wide: true,
            },
            m(LinesInput, {
              id: 'encode-custom-args',
              value: state.data.config.encode.custom_args,
              rows: 8,
              placeholder: '-c:v\nlibx265\n-crf\n22',
              onchange: (value) => updateEncode({ custom_args: value }),
            }),
          ),
        ]),
      ),
    );
  }

  // hasCustomArgs reports whether the operator supplied the argument list
  // themselves. Anything in the list replaces the generated arguments, so the
  // format select is ignored rather than merged.
  function hasCustomArgs() {
    return (state.data.config.encode.custom_args || []).length > 0;
  }

  function updateVideo(patch) {
    const encode = state.data.config.encode;
    updateEncode({ video: { ...encode.video, ...patch } });
  }

  function updateEncode(patch) {
    update({ encode: { ...state.data.config.encode, ...patch } });
  }

  function audioSection() {
    return m(
      Section,
      {
        title: t('section.audioTargets.title'),
        description: t('section.audioTargets.description'),
      },
      m(AudioTargets, {
        targets: state.data.config.audio_targets,
        onchange: (value) => update({ audio_targets: value }),
      }),
    );
  }

  // encodingSections holds the parts of the form that need ffmpeg. Without
  // the executable they are replaced by one warning, because a format, an
  // audio target, or a custom argument list cannot be used until it exists.
  function encodingSections() {
    if (!toolReady('ffmpeg')) {
      return toolWarning(
        'config.ffmpegMissing.title',
        'config.ffmpegMissing.body',
        state.data.config.ffmpeg,
      );
    }

    return [videoSection(), audioSection(), customArgsSection()];
  }

  function form() {
    return m(
      'form',
      { id: 'config-form', class: 'stack', onsubmit: save },
      [
        ...banners(),
        driveSection(),
        storageSection(),
        toolsSection(),
        behaviourSection(),
        languageSection(),
        timeoutSection(),
        encodingSections(),
        m('div', { class: 'form-actions' }, [
          m(
            'span',
            { class: 'form-actions__state' },
            state.dirty ? t('config.dirty') : t('config.clean'),
          ),
          m(
            Button,
            { variant: 'primary', type: 'submit', disabled: state.saving || !state.dirty },
            state.saving ? t('config.saving') : t('config.save'),
          ),
        ]),
      ],
    );
  }

  function view() {
    if (state.status === 'loading') {
      return m(
        Layout,
        { title: t('nav.config') },
        m(Card, {}, m(Spinner, { label: t('config.loading') })),
      );
    }

    if (state.status === 'error') {
      return m(Layout, { title: t('nav.config') }, [
        m(Banner, { kind: 'danger', title: t('config.loadFailed') }, state.error.message),
        m('div', { class: 'stack' }, m(Button, { variant: 'primary', onclick: load }, t('common.retry'))),
      ]);
    }

    return m(
      Layout,
      {
        title: t('nav.config'),
        subtitle: [t('config.subtitlePrefix'), m('code', { class: 'code' }, state.data.path)],
        actions: state.data.restart_required
          ? m(Badge, { kind: 'warning' }, t('config.restartRequired'))
          : null,
      },
      form(),
    );
  }

  return { oninit: load, view };
}

// AudioTargets edits the list of audio formats that every encoded file must
// carry. It composes Field, TextInput, NumberInput, Toggle, and Button, and
// holds no state of its own: the list lives in the editor and comes back in
// through onchange.
const AudioTargets = {
  view: ({ attrs }) => {
    const targets = attrs.targets || [];
    const onchange = attrs.onchange;

    const updateAt = (index, patch) =>
      onchange(targets.map((target, i) => (i === index ? { ...target, ...patch } : target)));

    const setDefault = (index, checked) => {
      if (checked) {
        onchange(targets.map((target, i) => ({ ...target, default: i === index })));
        return;
      }
      updateAt(index, { default: false });
    };

    const remove = (index) => onchange(targets.filter((_, i) => i !== index));

    const add = () =>
      onchange([
        ...targets,
        { codec: 'aac', channels: 2, bitrate: '192k', default: targets.length === 0, title: '' },
      ]);

    return m('div', { class: 'audio-targets' }, [
      targets.map((target, index) =>
        m('div', { class: 'audio-target', key: index }, [
          m('div', { class: 'audio-target__head' }, [
            m('span', { class: 'audio-target__index' }, t('audio.target', { index: index + 1 })),
            m('div', { class: 'audio-target__actions' }, [
              m(Toggle, {
                label: t('audio.default'),
                checked: target.default,
                onchange: (checked) => setDefault(index, checked),
              }),
              m(
                Button,
                {
                  variant: 'ghost',
                  title: t('audio.removeTarget'),
                  disabled: targets.length === 1,
                  onclick: () => remove(index),
                },
                '×',
              ),
            ]),
          ]),
          m('div', { class: 'audio-target__grid' }, [
            m(Field, { id: `audio-codec-${index}`, label: t('audio.codec') }, [
              m(TextInput, {
                id: `audio-codec-${index}`,
                value: target.codec,
                mono: true,
                oninput: (value) => updateAt(index, { codec: value }),
              }),
            ]),
            m(Field, { id: `audio-channels-${index}`, label: t('audio.channels') }, [
              m(NumberInput, {
                id: `audio-channels-${index}`,
                value: target.channels,
                min: 1,
                onchange: (value) => updateAt(index, { channels: value }),
              }),
            ]),
            m(Field, { id: `audio-bitrate-${index}`, label: t('audio.bitrate') }, [
              m(TextInput, {
                id: `audio-bitrate-${index}`,
                value: target.bitrate,
                mono: true,
                oninput: (value) => updateAt(index, { bitrate: value }),
              }),
            ]),
            m(Field, { id: `audio-title-${index}`, label: t('audio.title') }, [
              m(TextInput, {
                id: `audio-title-${index}`,
                value: target.title,
                oninput: (value) => updateAt(index, { title: value }),
              }),
            ]),
          ]),
        ]),
      ),
      m('div', { class: 'audio-targets__actions' }, [
        m(Button, { onclick: add }, t('audio.add')),
      ]),
    ]);
  },
};
