// Application shell and routes.
//
// Routing uses the hash prefix, so the server only ever serves index.html at
// / and the embedded files below it. Views that are not built yet show an
// honest empty state instead of a broken page.

import m from './mithril.js';
import { init as initI18n, t } from './i18n.js';
import { Card, EmptyState, Layout } from './ui_components.js';
import { ConfigEditor } from './config_editor.js';

function placeholder(titleKey, descriptionKey) {
  return {
    view: () =>
      m(
        Layout,
        { title: t(titleKey) },
        m(Card, {}, m(EmptyState, { title: t('placeholder.title'), description: t(descriptionKey) })),
      ),
  };
}

m.route.prefix = '#!';

const routes = {
  '/dashboard': placeholder('nav.dashboard', 'page.dashboard.description'),
  '/review': placeholder('nav.review', 'page.review.description'),
  '/history': placeholder('nav.history', 'page.history.description'),
  '/config': ConfigEditor,
};

// The catalogues are fetched before the first render, so the interface comes
// up in one language instead of switching over a moment later. init never
// rejects: a catalogue that cannot be fetched only costs its translations.
initI18n().then(() => {
  m.route(document.getElementById('app'), '/dashboard', routes);
});
