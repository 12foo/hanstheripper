# Vendored Mithril

- Package: [mithril](https://mithril.js.org/)
- Version: 2.2.15
- File: `mithril.min.js`, taken unmodified from
  <https://unpkg.com/mithril@2.2.15/mithril.min.js>
- License: MIT (see <https://github.com/MithrilJS/mithril.js/blob/next/LICENSE>)
- SHA-256: `aaf41748acd7b387a5434727397f9e93e433e9a550c7b00b7db929f4546a79c7`

The minified build is a UMD bundle that assigns the framework to `window.m`.
`frontend/js/mithril.js` re-exports that global so the application files can
use ES module imports. Do not replace this file with a CDN URL: the server has
to work without network access.
