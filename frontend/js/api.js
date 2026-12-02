// Thin wrapper around fetch. Every endpoint answers with JSON; an error
// response carries {error, problems?}.
//
// The module also holds the load cycle the views share. It lives here rather
// than with the components because it describes what a request means, and the
// components stay presentational.

import m from './mithril.js';

export class ApiError extends Error {
  constructor(message, status, data) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.data = data;
  }
}

async function request(method, path, body) {
  const response = await fetch(path, {
    method,
    headers: {
      accept: 'application/json',
      ...(body === undefined ? {} : { 'content-type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });

  const text = await response.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }

  if (!response.ok) {
    const message = (data && data.error) || `request failed with status ${response.status}`;
    throw new ApiError(message, response.status, data);
  }
  return data;
}

// createRefresh returns the load cycle every view shares: one request at a
// time, the last error kept until a request succeeds, and one redraw when the
// answer is in. The view supplies the request and what to do with its result,
// and the returned function is what the view calls on an event and from its
// buttons.
export function createRefresh(state, { request, apply }) {
  return function refresh() {
    if (state.loading) return;
    state.loading = true;

    Promise.resolve()
      .then(request)
      .then((result) => {
        apply(result);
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
  };
}

export const api = {
  getConfig() {
    return request('GET', '/api/config');
  },
  saveConfig(config) {
    return request('PUT', '/api/config', config);
  },
  checkVideoFormat(format) {
    return request('GET', `/api/config/check-video-format?format=${encodeURIComponent(format)}`);
  },
  driveStatus() {
    return request('GET', '/api/drive');
  },
  systemStatus() {
    return request('GET', '/api/system');
  },
  listDiscs(state) {
    const query = state ? `?state=${encodeURIComponent(state)}` : '';
    return request('GET', `/api/discs${query}`);
  },
  getDisc(id) {
    return request('GET', `/api/discs/${encodeURIComponent(id)}`);
  },
  retryTitle(id) {
    return request('POST', `/api/titles/${encodeURIComponent(id)}/retry`);
  },
  retryDisc(id) {
    return request('POST', `/api/discs/${encodeURIComponent(id)}/retry`);
  },
  // deleteDisc removes the record and its working files, so the same disc can
  // be scanned again from scratch. Files that were already published stay in
  // the library.
  deleteDisc(id) {
    return request('DELETE', `/api/discs/${encodeURIComponent(id)}`);
  },
  // resetDisc stops the work on a mapped disc, removes its staging files, and
  // puts it back into review without a mapping. Published files stay in the
  // library.
  resetDisc(id) {
    return request('POST', `/api/discs/${encodeURIComponent(id)}/reset`);
  },
  getDiscLog(id) {
    return fetch(`/api/discs/${encodeURIComponent(id)}/log`).then((response) => {
      if (!response.ok) throw new ApiError(`log request failed with status ${response.status}`, response.status, null);
      return response.text();
    });
  },
  // getDiscMapping returns the suggestions the review form starts from: a
  // prefill for a movie and one for a television disc, plus the mapping that
  // is already stored for the disc when there is one. The angle selects which
  // copy of a multi-angle disc to suggest for; zero means the first one.
  getDiscMapping(id, angle) {
    const query = angle ? `?angle=${encodeURIComponent(angle)}` : '';
    return request('GET', `/api/discs/${encodeURIComponent(id)}/mapping${query}`);
  },
  // searchTMDB looks up movie or show names for the kind the form holds. The
  // results are not stored; they only live in the form until a mapping is
  // saved. The language is the interface language: the names come back in it,
  // and a mapping saved from a result keeps them.
  searchTMDB(query, language, kind) {
    const params = new URLSearchParams({ query });
    if (language) params.set('language', language);
    if (kind) params.set('kind', kind);
    return request('GET', `/api/tmdb/search?${params.toString()}`);
  },
  // lookupDiscTMDB turns one selected TMDB result into a mapping suggestion.
  // It does not save anything; the operator saves the mapping afterwards.
  lookupDiscTMDB(id, selection) {
    return request('POST', `/api/discs/${encodeURIComponent(id)}/mapping/lookup`, selection);
  },
  // putDiscMapping sends the whole decision at once and answers with the
  // updated disc, including any problem that keeps it in review.
  putDiscMapping(id, decision) {
    return request('PUT', `/api/discs/${encodeURIComponent(id)}/mapping`, decision);
  },
  scanDisc() {
    return request('POST', '/api/discs/scan');
  },
  // events subscribes to the server-sent event stream. Every event is a hint:
  // the handler re-reads the state it cares about. EventSource reconnects on
  // its own, so a restart of the server does not break the page.
  events(handlers) {
    const source = new EventSource('/api/events');
    for (const [type, handler] of Object.entries(handlers)) {
      source.addEventListener(type, (event) => {
        let data = null;
        try {
          data = JSON.parse(event.data);
        } catch {
          data = null;
        }
        handler(data);
      });
    }
    return () => source.close();
  },
};
