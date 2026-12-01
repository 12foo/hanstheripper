// The dashboard.
//
// It shows the drive, the last scan, and every recorded disc with its titles.
// The review list is a separate view with its own state, because it is an
// editor rather than a report; both follow the event stream, so a scan or a
// mapping shows up in the other view without a reload.
//
// A scan records the disc and its titles with the role "unknown" and the disc
// state "needs_info". The review list turns that into a decision.

import m from './mithril.js';
import { api } from './api.js';
import { t } from './i18n.js';
import {
  Badge,
  Banner,
  Button,
  Card,
  DiscCard,
  EmptyState,
  Layout,
  Section,
  Spinner,
} from './ui_components.js';

const state = {
  loading: false,
  loaded: false,
  error: null,
  drive: null,
  discs: [],
  // progress is keyed by title id and filled from the event stream. It is
  // only a hint; the title row's state is the truth and remains after the
  // progress event has been forgotten.
  progress: {},
};

function refresh() {
  if (state.loading) return;
  state.loading = true;

  Promise.all([api.driveStatus(), api.listDiscs()])
    .then(([drive, discs]) => {
      state.drive = drive;
      state.discs = discs.discs || [];
      state.error = null;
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

// watch opens the event stream once. Every state event means "the state you
// are showing may be stale", so the reaction is always the same: reload. A
// progress event is not a state change, so it updates the one row it names
// and redraws without a request.
function watch() {
  if (unsubscribe) return;
  unsubscribe = api.events({
    scan_changed: refresh,
    disc_changed: refresh,
    title_changed: titleChanged,
    progress: progressChanged,
  });
}

function titleChanged(event) {
  if (event && event.title_id) delete state.progress[event.title_id];
  refresh();
}

function progressChanged(event) {
  if (!event || !event.title_id || !event.progress) return;
  state.progress[event.title_id] = event.progress;
  m.redraw();
}

function scan() {
  api.scanDisc().catch((error) => {
    state.error = error;
    m.redraw();
  });
  refresh();
}

function scanLine(drive) {
  const scan = drive.scan || {};
  if (scan.running) return m(Spinner, { label: t('drive.scanning') });
  if (scan.error) return m('span', { class: 'muted' }, t('drive.scanFailed'));
  if (scan.finished_at) {
    return m('span', { class: 'muted' }, t('drive.lastScan', { time: formatTime(scan.finished_at) }));
  }
  return m('span', { class: 'muted' }, t('drive.noScanYet'));
}

function formatTime(value) {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return date.toLocaleString();
}

function driveSection() {
  const drive = state.drive;
  if (!drive) return null;

  return m(
    Section,
    {
      title: t('drive.title'),
      description: t('drive.description'),
      actions: m(
        Button,
        { variant: 'primary', disabled: drive.scan && drive.scan.running, onclick: scan },
        t('drive.scan'),
      ),
    },
    [
      m('div', { class: 'facts' }, [
        m('div', { class: 'fact' }, [
          m('span', { class: 'fact__label' }, t('drive.device')),
          m('span', { class: 'fact__value fact__value--mono' }, drive.device || '—'),
        ]),
        m('div', { class: 'fact' }, [
          m('span', { class: 'fact__label' }, t('drive.media')),
          m(
            'span',
            { class: 'fact__value' },
            drive.present
              ? m(Badge, { kind: 'success' }, t('drive.present'))
              : m(Badge, {}, t('drive.empty')),
          ),
        ]),
        m('div', { class: 'fact' }, [
          m('span', { class: 'fact__label' }, t('drive.scanState')),
          m('span', { class: 'fact__value' }, scanLine(drive)),
        ]),
      ]),
      drive.present_error
        ? m(Banner, { kind: 'warning', title: t('drive.presentError') }, drive.present_error)
        : null,
      drive.scan && drive.scan.error
        ? m(Banner, { kind: 'danger', title: t('drive.scanFailed') }, drive.scan.error)
        : null,
    ],
  );
}

function discList(discs) {
  if (!state.loaded) {
    return m(Card, {}, m(Spinner, { label: t('discs.loading') }));
  }
  if (state.error) {
    return m(Card, {}, m(Banner, { kind: 'danger', title: t('discs.loadFailed') }, state.error.message));
  }
  if (discs.length === 0) {
    return m(
      Card,
      {},
      m(EmptyState, { title: t('discs.empty.title'), description: t('discs.empty.description') }, [
        m(Button, { variant: 'primary', onclick: scan }, t('drive.scan')),
      ]),
    );
  }

  return m(
    'div',
    { class: 'stack' },
    discs.map((disc) => m(DiscCard, { key: disc.id, disc, progress: state.progress })),
  );
}

export const Dashboard = {
  oninit: () => {
    watch();
    refresh();
  },
  view: () =>
    m(Layout, { title: t('nav.dashboard'), subtitle: t('page.dashboard.description') }, [
      m('div', { class: 'stack' }, [
        driveSection(),
        m(Section, { title: t('discs.title'), description: t('discs.description') }, discList(state.discs)),
      ]),
    ]),
};
