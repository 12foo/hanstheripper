// Interface translations.
//
// The strings live in frontend/i18n/<code>.json as flat key/value maps, one
// file per language. Only the interface is translated: the Go side answers in
// English, so texts that come from the API (error messages, validation
// problems) are shown exactly as they arrive.
//
// Translation is best effort. A missing key falls back to English, and a
// missing English entry falls back to the key itself, so a half-finished
// translation shows understandable text instead of an empty page. A catalogue
// that cannot be fetched is skipped the same way; the interface still works.

import m from './mithril.js';

// Every language that has a file in frontend/i18n/. The label is written in
// the language itself, so that a reader can find their own in the switch.
export const languages = [
  { code: 'en', label: 'English' },
  { code: 'de', label: 'Deutsch' },
];

const fallbackCode = 'en';
const storageKey = 'hanstheripper.language';

const catalogs = new Map();
const loading = new Map();
let currentCode = fallbackCode;

function normalise(tag) {
  return String(tag || '').toLowerCase().split('-')[0];
}

function stored() {
  try {
    return localStorage.getItem(storageKey);
  } catch {
    return null;
  }
}

function remember(code) {
  try {
    localStorage.setItem(storageKey, code);
  } catch {
    // A browser that refuses storage still gets a working switch; the choice
    // just does not survive the reload.
  }
}

// A choice made in the switch wins. Otherwise the browser's preferences are
// tried in order, and the first one that names a language we have is used.
// A preference we do not have is ignored rather than approximated: a Swedish
// browser gets English, not German.
function detect() {
  const code = stored();
  if (languages.some((language) => language.code === code)) return code;

  const preferences =
    navigator.languages && navigator.languages.length ? navigator.languages : [navigator.language];

  for (const preference of preferences) {
    const candidate = normalise(preference);
    if (languages.some((language) => language.code === candidate)) return candidate;
  }
  return fallbackCode;
}

async function fetchCatalog(code) {
  const response = await fetch(`/i18n/${code}.json`, { headers: { accept: 'application/json' } });
  if (!response.ok) throw new Error(`/i18n/${code}.json answered ${response.status}`);

  catalogs.set(code, await response.json());
}

// load fetches a catalogue once, no matter how many callers ask for it at the
// same time. English is a fallback as well as a language, so it is commonly
// asked for twice during start-up.
function load(code) {
  if (catalogs.has(code)) return Promise.resolve();
  if (loading.has(code)) return loading.get(code);

  const attempt = fetchCatalog(code).finally(() => loading.delete(code));
  loading.set(code, attempt);
  return attempt;
}

function announce() {
  document.documentElement.lang = currentCode;
}

// language is the code of the catalogue in use.
export function language() {
  return currentCode;
}

// t looks a key up in the current catalogue and substitutes {name}
// placeholders from params. Keys use dots: 'section.storage.title'.
export function t(key, params) {
  const text = catalogs.get(currentCode)?.[key] ?? catalogs.get(fallbackCode)?.[key] ?? key;
  if (!params) return text;

  return text.replace(/\{(\w+)\}/g, (match, name) => (name in params ? String(params[name]) : match));
}

// setLanguage switches the interface over. The new catalogue is fetched in the
// background: English is always loaded as the fallback, so the switch takes
// effect immediately and the texts that are already known stay readable.
export async function setLanguage(code) {
  if (code === currentCode) return;
  if (!languages.some((language) => language.code === code)) return;

  currentCode = code;
  remember(code);
  announce();
  m.redraw();

  try {
    await load(code);
  } catch (error) {
    console.warn('i18n:', error.message);
  }
  m.redraw();
}

// init picks the language and loads the catalogues. It never rejects, so a
// browser that cannot fetch the files still gets a working interface.
export async function init() {
  currentCode = detect();
  announce();

  const results = await Promise.allSettled([load(fallbackCode), load(currentCode)]);
  for (const result of results) {
    if (result.status === 'rejected') console.warn('i18n:', result.reason.message);
  }
}
