// The dashboard.
//
// It shows the drive, the last scan, and every disc that is still in progress
// with its titles. Completed discs move to the history view. A disc that waits
// for the operator is a compact card that links into the review view: its
// title table belongs where the operator can act on it. The review list is a
// separate view with its own state, because it is an editor rather than a
// report; all views follow the event stream, so a scan or a mapping shows up
// in the others without a reload.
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
  ConfirmButton,
  DiscCard,
  EmptyState,
  Layout,
  LinkButton,
  Section,
  Spinner,
  formatSize,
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
  // busy is keyed by disc id while a retry or delete request runs, so the
  // buttons of that disc are disabled instead of sending the action twice.
  busy: {},
  actionError: null,
  // system holds the host readouts: CPU load, CPU temperature, memory use,
  // and free staging space. It is polled, not streamed: the pipeline does not
  // produce these values, so there is no event that would push them.
  system: null,
  systemError: null,
};

function refresh() {
  if (state.loading) return;
  state.loading = true;

  Promise.all([api.driveStatus(), api.listDiscs()])
    .then(([drive, discs]) => {
      state.drive = drive;
      // Completed discs belong to the history. The dashboard is the view of
      // work that is still in progress, including a disc whose titles failed
      // and wait for the operator.
      state.discs = (discs.discs || []).filter((disc) => disc.state !== 'done');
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

// discHasFailure says whether the disc has a title the retry action can act
// on. The decision is the same one the server makes; the button is hidden
// when there is nothing to retry instead of answering with a conflict.
function discHasFailure(disc) {
  return (disc.titles || []).some(
    (title) => title.rip_state === 'failed' || title.pub_state === 'failed',
  );
}

// discCanReset says whether the dashboard offers the reset action: a mapped
// disc whose work has started or is about to start. The review view owns a
// mapped disc that is still waiting for information, so the dashboard leaves
// that one to its editor.
function discCanReset(disc) {
  const mapped = (disc.titles || []).some((title) => title.role !== 'unknown');
  return mapped && (disc.state === 'ready' || disc.state === 'active');
}

function runDiscAction(disc, action) {
  if (state.busy[disc.id]) return;
  state.busy[disc.id] = true;
  state.actionError = null;

  action()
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

function retryDisc(disc) {
  runDiscAction(disc, () => api.retryDisc(disc.id));
}

// resetDisc stops the running work, removes the staging files, and puts the
// disc back into review without a mapping. Files that were already published
// stay in the library.
function resetDisc(disc) {
  runDiscAction(disc, () => api.resetDisc(disc.id));
}

// deleteDisc removes the record and the working files. Published files stay
// in the library, and the disc can be scanned again from scratch.
function deleteDisc(disc) {
  runDiscAction(disc, () => api.deleteDisc(disc.id));
}

function deleteButton(disc) {
  return m(ConfirmButton, {
    disabled: state.busy[disc.id] === true,
    label: t('discs.delete'),
    confirmLabel: t('common.confirmDelete'),
    onconfirm: () => deleteDisc(disc),
  });
}

function discActions(disc) {
  const busy = state.busy[disc.id] === true;

  return m('div', { class: 'disc__actions' }, [
    discHasFailure(disc)
      ? m(Button, { disabled: busy, onclick: () => retryDisc(disc) }, t('discs.retry'))
      : null,
    discCanReset(disc)
      ? m(ConfirmButton, {
          disabled: busy,
          label: t('discs.reset'),
          confirmLabel: t('discs.confirmReset'),
          onconfirm: () => resetDisc(disc),
        })
      : null,
    deleteButton(disc),
  ]);
}

// needsDecision says whether a disc waits for the operator rather than for the
// pipeline: it has no usable mapping yet, or its titles would be ripped
// without audio. Such a disc is worked on in the review view, so the dashboard
// says why it is waiting and links there instead of showing a title table the
// operator cannot act on. A disc that also has a failed title keeps the table,
// because the retry acts on that title.
function needsDecision(disc) {
  return disc.state === 'needs_info' && !discHasFailure(disc);
}

// needsAttention is the group listed below the running discs: a disc that
// still needs a decision, and a mapped disc with a title that failed.
function needsAttention(disc) {
  return needsDecision(disc) || disc.state === 'error' || discHasFailure(disc);
}

// reviewHref opens the review view on one disc. The view reads the query
// parameter when it loads, so the operator lands on that disc instead of a
// list they have to search.
function reviewHref(disc) {
  return `/review?disc=${encodeURIComponent(disc.id)}`;
}

// reviewLabel is what the link offers: a disc without a mapping is mapped,
// and one that already has a mapping is edited. Those are the same two actions
// the review view itself offers.
function reviewLabel(disc) {
  const mapped = (disc.titles || []).some((title) => title.role !== 'unknown');
  return mapped ? t('review.edit') : t('review.open');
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

// The system readouts are polled every few seconds. The interval is long
// enough that the request is noise for the server and short enough that a
// running rip is visible while it happens.
const systemPollMS = 5000;
let systemPolling = false;
let systemTimer = null;

function pollSystem() {
  if (!systemPolling) return;

  api
    .systemStatus()
    .then((system) => {
      state.system = system;
      state.systemError = null;
    })
    .catch((error) => {
      // The previous values stay on screen; a poll that failed once is not a
      // reason to blank the readout.
      state.systemError = error;
    })
    .finally(() => {
      m.redraw();
      // The next poll is scheduled only after this one settled, so a slow or
      // failing request cannot pile requests up.
      if (!systemPolling) return;
      systemTimer = setTimeout(pollSystem, systemPollMS);
    });
}

function startSystemPoll() {
  if (systemPolling) return;
  systemPolling = true;
  pollSystem();
}

function stopSystemPoll() {
  systemPolling = false;
  clearTimeout(systemTimer);
  systemTimer = null;
}

function fact(label, value) {
  return m('div', { class: 'fact' }, [
    m('span', { class: 'fact__label' }, label),
    m('span', { class: 'fact__value' }, value),
  ]);
}

function percent(value) {
  return typeof value === 'number' ? `${value.toFixed(0)} %` : '—';
}

function celsius(value) {
  return typeof value === 'number' ? `${value.toFixed(1)} °C` : '—';
}

function systemSection() {
  const system = state.system || {};

  const memory = system.memory_total_bytes
    ? t('system.memoryValue', {
        used: formatSize(system.memory_used_bytes),
        total: formatSize(system.memory_total_bytes),
      })
    : '—';

  const staging =
    typeof system.staging_free_bytes === 'number'
      ? t('system.stagingValue', { free: formatSize(system.staging_free_bytes) })
      : '—';

  return m(Section, { title: t('system.title') }, [
    m('div', { class: 'facts' }, [
      fact(t('system.cpu'), percent(system.cpu_percent)),
      fact(t('system.temperature'), celsius(system.cpu_temperature_c)),
      fact(t('system.memory'), memory),
      fact(t('system.staging'), staging),
    ]),
    state.systemError
      ? m('p', { class: 'muted' }, t('system.unavailable'))
      : null,
  ]);
}

function driveSection() {
  const drive = state.drive;
  if (!drive) return null;

  return m(
    Section,
    {
      title: t('drive.title'),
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

// attentionCard is one disc that waits for the operator. A disc without a
// mapping gets its heading, the reason, a link into the review view, and the
// delete action; its title table stays in the review view, where the operator
// can work on it. A mapped disc with a failed title keeps the table, because
// the failed title is what the retry acts on.
function attentionCard(disc) {
  if (!needsDecision(disc)) {
    return m(
      DiscCard,
      { key: disc.id, disc, progress: state.progress },
      discActions(disc),
    );
  }

  return m(DiscCard, { key: disc.id, disc, hideTitles: true }, [
    m('div', { class: 'disc__actions' }, [
      m(LinkButton, { href: reviewHref(disc), variant: 'primary' }, reviewLabel(disc)),
      deleteButton(disc),
    ]),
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
      m(EmptyState, { title: t('discs.empty.title'), description: t('discs.empty.description') }, [
        m(Button, { variant: 'primary', onclick: scan }, t('drive.scan')),
      ]),
    );
  }

  // The pipeline's work comes first, because that is what the dashboard is
  // for. The discs that wait for the operator follow it.
  const attention = discs.filter(needsAttention);
  const running = discs.filter((disc) => !needsAttention(disc));

  return m('div', { class: 'stack' }, [
    ...running.map((disc) =>
      m(DiscCard, { key: disc.id, disc, progress: state.progress }, discActions(disc)),
    ),
    ...attention.map(attentionCard),
  ]);
}

export const Dashboard = {
  oninit: () => {
    watch();
    refresh();
    startSystemPoll();
  },
  onremove: () => {
    stopSystemPoll();
  },
  view: () =>
    m(Layout, { title: t('nav.dashboard'), subtitle: t('page.dashboard.description') }, [
      m('div', { class: 'stack' }, [
        driveSection(),
        m(Section, { title: t('discs.title') }, [
          state.actionError
            ? m(
                Banner,
                { kind: 'danger', title: t('discs.actionFailed') },
                state.actionError.message,
              )
            : null,
          discList(state.discs),
        ]),
        systemSection(),
      ]),
    ]),
};
