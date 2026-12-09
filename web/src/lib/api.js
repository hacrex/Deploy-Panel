// Thin client for the DeployPanel REST API (api/openapi.yaml).
// All calls are same-origin and send the session cookie (dp_session).
// No backend changes are required; every endpoint below is defined in openapi.yaml.

export async function json(res) {
  if (!res.ok) {
    let detail = res.statusText;
    try {
      const body = await res.json();
      detail = body?.message || body?.error || JSON.stringify(body);
    } catch (_) {
      // ignore non-JSON error bodies
    }
    const err = new Error(`${res.method} ${res.url} -> ${res.status}: ${detail}`);
    err.status = res.status;
    throw err;
  }
  return res.json();
}

function qs(params) {
  const s = new URLSearchParams();
  for (const [k, v] of Object.entries(params ?? {})) {
    if (v === undefined || v === null) continue;
    s.append(k, String(v));
  }
  return s.toString();
}

export async function listSites({ limit, cursor, type, state } = {}) {
  return json(
    fetch(`/v1/sites?${qs({ limit, cursor, type, state })}`, {
      credentials: 'include',
    }),
  );
}

export async function createSite(site) {
  return json(
    fetch('/v1/sites', {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(site),
    }),
  );
}

export async function getSite(siteId) {
  return json(
    fetch(`/v1/sites/${encodeURIComponent(siteId)}`, {
      credentials: 'include',
    }),
  );
}

export async function listDeployments(siteId, { limit, cursor } = {}) {
  return json(
    fetch(`/v1/sites/${encodeURIComponent(siteId)}/deployments?${qs({ limit, cursor })}`, {
      credentials: 'include',
    }),
  );
}

export function streamLogs(siteId, onMessage, { tail = 200, follow = true, q } = {}) {
  const es = new EventSource(
    `/v1/sites/${encodeURIComponent(siteId)}/logs?${qs({ tail, follow: follow ? 'true' : 'false', q })}`,
    { withCredentials: true },
  );
  es.onmessage = (event) => {
    try {
      onMessage(JSON.parse(event.data));
    } catch (_) {
      // ignore undecodable log events
    }
  };
  return es;
}

export async function getStats(siteId, { since, container } = {}) {
  return json(
    fetch(`/v1/sites/${encodeURIComponent(siteId)}/stats?${qs({ since, container })}`, {
      credentials: 'include',
    }),
  );
}
