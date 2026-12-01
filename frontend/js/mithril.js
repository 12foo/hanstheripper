// The vendored Mithril build is a UMD bundle that assigns window.m. Re-export
// it so that every application file can use a normal ES module import.

if (!window.m) {
  throw new Error('mithril.js: window.m is missing, vendor/mithril.min.js must load first');
}

export default window.m;
