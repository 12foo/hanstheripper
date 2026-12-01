// Thin wrapper around fetch. Every endpoint answers with JSON; an error
// response carries {error, problems?}.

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
};
