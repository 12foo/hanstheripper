// The dashboard and the review list.
//
// Both views show the same thing from two angles: the dashboard shows what is
// in the drive and what a scan recorded, the review list shows the discs that
// need a decision. They share one copy of the loaded state and one
// subscription to the event stream, so a scan updates both without a second
// fetch per view.
//
// Analysis does not exist yet. A scan records the disc and its titles with the
// role "unknown" and the disc state "needs_info"; the review list therefore
// shows every scanned disc until the mapping stage can decide about its
// titles.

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

// watch opens the event stream once. Every event means "the state you are
// showing may be stale", so the reaction is always the same: reload.
function watch() {
  if (unsubscribe) return;
  unsubscribe = api.events({
    scan_changed: refresh,
    disc_changed: refresh,
    title_changed: refresh,
  });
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
    discs.map((disc) => m(DiscCard, { key: disc.id, disc })),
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

export const Review = {
  oninit: () => {
    watch();
    refresh();
  },
  view: () => {
    const waiting = state.discs.filter((disc) => disc.state === 'needs_info');

    return m(Layout, { title: t('nav.review'), subtitle: t('page.review.description') }, [
      m(
        Section,
        { title: t('review.title'), description: t('review.description') },
        [
          waiting.length === 0
            ? m(Card, {}, m(EmptyState, { title: t('review.empty.title'), description: t('review.empty.description') }))
            : m(
                'div',
                { class: 'stack' },
                waiting.map((disc) =>
                  m(DiscCard, { key: disc.id, disc }, [
                    m(
                      Banner,
                      { kind: 'info', title: t(`reason.${disc.state_reason || 'mapping'}`) },
                      t('review.mappingPending'),
                    ),
                  ]),
                ),
              ),
        ],
      ),
    ]);
  },
};
