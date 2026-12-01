// Application shell and routes.
//
// Routing uses the hash prefix, so the server only ever serves index.html at
// / and the embedded files below it.

import m from './mithril.js';
import { init as initI18n } from './i18n.js';
import { ConfigEditor } from './config_editor.js';
import { Dashboard } from './discs.js';
import { History } from './history.js';
import { Review } from './review.js';

m.route.prefix = '#!';

const routes = {
  '/dashboard': Dashboard,
  '/review': Review,
  '/history': History,
  '/config': ConfigEditor,
};

// The catalogues are fetched before the first render, so the interface comes
// up in one language instead of switching over a moment later. init never
// rejects: a catalogue that cannot be fetched only costs its translations.
initI18n().then(() => {
  m.route(document.getElementById('app'), '/dashboard', routes);
});
