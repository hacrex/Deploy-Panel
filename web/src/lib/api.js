// DeployPanel API client — same-origin, cookie-based session (dp_session).
// Every call sends credentials: 'include'. Non-ok responses throw a normalized
// Error carrying `status` and `code` (from the Error schema: domain.action.reason).

function qs(params) {
  const s = new URLSearchParams();
  for (const [k, v] of Object.entries(params ?? {})) {
    if (v === undefined || v === null) continue;
    s.append(k, String(v));
  }
  return s.toString();
}

async function json(res) {
  if (!res.ok) {
    let detail = res.statusText;
    let code = '';
    try {
      const body = await res.json();
      detail = body?.message || body?.error || JSON.stringify(body);
      code = body?.code || '';
    } catch (_) {
      // ignore non-JSON error bodies
    }
    const err = new Error(`${res.method} ${res.url} -> ${res.status}: ${detail}`);
    err.status = res.status;
    err.code = code;
    throw err;
  }
  const ct = res.headers.get('content-type') || '';
  if (ct.includes('application/json')) return res.json();
  return null;
}

function request(path, opts = {}) {
  return json(
    fetch(path, {
      credentials: 'include',
      headers: { 'Content-Type': 'application/json', ...opts.headers },
      ...opts,
    }),
  );
}

/* Sites */
export async function listSites({ limit, cursor, type, state } = {}) {
  return request(`/v1/sites?${qs({ limit, cursor, type, state })}`);
}
export async function createSite(site) {
  return request('/v1/sites', { method: 'POST', body: JSON.stringify(site) });
}
export async function getSite(siteId) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}`);
}
export async function updateSite(siteId, patch) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}`, {
    method: 'PATCH',
    body: JSON.stringify(patch),
  });
}
export async function deleteSite(siteId) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}`, { method: 'DELETE' });
}

/* Deployments */
export async function listDeployments(siteId, { limit, cursor } = {}) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}/deployments?${qs({ limit, cursor })}`);
}
export async function createDeployment(siteId, deployment) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}/deployments`, {
    method: 'POST',
    body: JSON.stringify(deployment),
  });
}
export async function rollbackDeployment(siteId, revision) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}/deployments/${encodeURIComponent(revision)}/rollback`, {
    method: 'POST',
  });
}

/* Observability */
export function streamLogs(siteId, onMessage, { tail = 200, follow = true, q } = {}) {
  const es = new EventSource(
    `/v1/sites/${encodeURIComponent(siteId)}/logs?${qs({ tail, follow: follow ? 'true' : 'false', q })}`,
    { withCredentials: true },
  );
  es.onmessage = (event) => {
    try { onMessage(JSON.parse(event.data)); } catch (_) {
      // ignore undecodable log events
    }
  };
  return es;
}
export async function getStats(siteId, { since, container } = {}) {
  return request(`/v1/sites/${encodeURIComponent(siteId)}/stats?${qs({ since, container })}`);
}

/* Auth */
export async function login(email, password) {
  return request('/v1/auth/login', {
    method: 'POST',
    body: JSON.stringify({ email, password }),
  });
}
export async function getMe() {
  return request('/v1/me');
}
export async function logout() {
  const res = await fetch('/v1/auth/logout', { method: 'POST', credentials: 'include' });
  if (!res.ok) {
    const err = new Error(`POST /v1/auth/logout -> ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return res;
}
