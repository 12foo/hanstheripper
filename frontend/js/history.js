// The history view: completed discs, newest first.
//
// A disc moves here when every produced title is published or skipped. The
// server keeps only the newest ten completed discs. Deleting a disc here
// removes its record, so the same disc can be scanned and ripped again the
// next time it is inserted; the files that were already published stay in the
// library.

import m from './mithril.js';
import { api } from './api.js';
import { t } from './i18n.js';
import {
  Banner,
  Card,
  ConfirmButton,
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
  discs: [],
  busy: {},
  actionError: null,
};

function refresh() {
  if (state.loading) return;
  state.loading = true;

  api
    .listDiscs('done')
    .then((result) => {
      state.discs = result.discs || [];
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

function watch() {
  if (unsubscribe) return;
  unsubscribe = api.events({
    scan_changed: refresh,
    disc_changed: refresh,
    title_changed: refresh,
  });
}

function deleteDisc(disc) {
  if (state.busy[disc.id]) return;
  state.busy[disc.id] = true;
  state.actionError = null;

  api
    .deleteDisc(disc.id)
    .then(() => refresh())
    .catch((error) => {
      state.actionError = error;
      m.redraw();
    })
    .finally(() => {
      state.busy[disc.id] = false;
      m.redraw();
    });
}

function discActions(disc) {
  return m('div', { class: 'disc__actions' }, [
    m(ConfirmButton, {
      disabled: state.busy[disc.id] === true,
      label: t('history.delete'),
      confirmLabel: t('common.confirmDelete'),
      onconfirm: () => deleteDisc(disc),
    }),
  ]);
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
      m(EmptyState, {
        title: t('history.empty.title'),
        description: t('history.empty.description'),
      }),
    );
  }

  return m(
    'div',
    { class: 'stack' },
    discs.map((disc) => m(DiscCard, { key: disc.id, disc }, discActions(disc))),
  );
}

export const History = {
  oninit: () => {
    watch();
    refresh();
  },
  view: () =>
    m(Layout, { title: t('nav.history'), subtitle: t('page.history.description') }, [
      m(Section, { title: t('history.title'), description: t('history.description') }, [
        state.actionError
          ? m(
              Banner,
              { kind: 'danger', title: t('discs.actionFailed') },
              state.actionError.message,
            )
          : null,
        discList(state.discs),
      ]),
    ]),
};
