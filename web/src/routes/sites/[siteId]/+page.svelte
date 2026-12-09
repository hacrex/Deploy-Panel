<script>
  import { page } from '$app/stores';
  import { onDestroy } from 'svelte';
  import { getSite, listDeployments, streamLogs, getStats } from '$lib/api.js';

  let site = $state(null);
  let deployments = $state([]);
  let stats = $state([]);
  let logs = $state([]);
  let loading = $state(false);
  let error = $state('');
  let ok = $state('');
  let es = $state(null);
  let following = $state(true);
  let tail = $state(200);
  let filterQ = $state('');
  let autoscroll = $state(true);

  async function load() {
    const id = $page.params.siteId;
    if (!id) return;
    if (typeof window === 'undefined') return;
    loading = true;
    error = '';
    try {
      site = await getSite(id);
      const deps = await listDeployments(id);
      deployments = deps.items ?? [];
      const st = await getStats(id);
      stats = st.samples ?? [];
      ok = 'Site loaded';
    } catch (e) {
      error = e.message || 'Failed to load site';
      site = null;
    } finally {
      loading = false;
    }
  }

  function startLogs() {
    const id = $page.params.siteId;
    if (!id) return;
    stopLogs();
    logs = [];
    es = streamLogs(
      id,
      (entry) => {
        logs = [...logs, entry].slice(-300);
      },
      { tail, follow: following, q: filterQ },
    );
  }

  function stopLogs() {
    if (es) {
      try {
        es.close();
      } catch (_) {
        // ignore
      }
      es = null;
    }
  }

  function toggleLogs() {
    if (es) stopLogs();
    else startLogs();
  }

  $effect(() => {
    const el = document.getElementById('logview');
    if (autoscroll && el) el.scrollTop = el.scrollHeight;
  });

  $effect(() => {
    load();
    startLogs();
  });

  onDestroy(() => stopLogs());
</script>

{#if error && !site}
  <div class="alert alert-error">
    {error}
    <button onclick={() => { error = ''; load(); }} style="float: right; font-size: 0.85rem">retry</button>
  </div>
{/if}

{#if loading && !site}
  <p class="muted">Loading site…</p>
{/if}

{#if site}
  <header class="site-header">
    <h1>{site.name}</h1>
    <div class="meta">
      <span class="slug">slug: {site.slug}</span>
      <span class="divider">·</span>
      <span>id: {site.id}</span>
      <span class="divider">·</span>
      <span>type: {site.type}</span>
      <span class="divider">·</span>
      <span>state: <span class="badge">{site.state}</span></span>
      <span class="divider">·</span>
      <span>desired: {site.desired_state}</span>
      <span class="divider">·</span>
      <span>spec rev: {site.spec_revision}</span>
      {#if site.domains && site.domains.length}
        <span class="divider">·</span>
        <span>domains: {site.domains.join(', ')}</span>
      {/if}
      {#if site.created_at}
        <span class="divider">·</span>
        <span>created: {new Date(site.created_at).toLocaleString()}</span>
      {/if}
      {#if site.updated_at}
        <span class="divider">·</span>
        <span>updated: {new Date(site.updated_at).toLocaleString()}</span>
      {/if}
    </div>
  </header>

  <section class="grid">
    <div class="card">
      <h2>Deployments</h2>
      {#if deployments.length === 0}
        <p class="muted">No deployments yet.</p>
      {:else}
        <table>
          <thead>
            <tr>
              <th>Rev</th>
              <th>Status</th>
              <th>Source</th>
              <th>Ref</th>
              <th>Image</th>
              <th>Started</th>
              <th>Finished</th>
              <th>Triggered by</th>
            </tr>
          </thead>
          <tbody>
            {#each deployments as d}
              <tr>
                <td>{d.revision}</td>
                <td class="badge">{d.status}</td>
                <td>{d.source_kind}</td>
                <td>{d.source_ref ?? '—'}</td>
                <td>{d.image ?? '—'}</td>
                <td>{d.started_at ? new Date(d.started_at).toLocaleString() : '—'}</td>
                <td>{d.finished_at ? new Date(d.finished_at).toLocaleString() : '—'}</td>
                <td>{d.triggered_by ?? '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
    </div>

    <div class="card">
      <h2>Stats</h2>
      {#if stats.length === 0}
        <p class="muted">No stats samples yet.</p>
      {:else}
        <table>
          <thead>
            <tr>
              <th>At</th>
              <th>CPU milli</th>
              <th>Mem bytes</th>
              <th>Net rx</th>
              <th>Net tx</th>
              <th>Blk r</th>
              <th>Blk w</th>
            </tr>
          </thead>
          <tbody>
            {#each stats.slice(-20) as s}
              <tr>
                <td>{new Date(s.at).toLocaleString()}</td>
                <td>{s.cpu_milli ?? '—'}</td>
                <td>{s.mem_bytes ?? '—'}</td>
                <td>{s.net_rx ?? '—'}</td>
                <td>{s.net_tx ?? '—'}</td>
                <td>{s.blk_r ?? '—'}</td>
                <td>{s.blk_w ?? '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
    </div>
  </section>

  <section class="card">
    <h2>Logs <span class="muted">(GET /v1/sites/{siteId}/logs via EventSource)</span></h2>
    <div class="toolbar">
      <label><input type="checkbox" bind:checked={following} /> follow</label>
      <label>tail <input type="number" bind:value={tail} min="0" /> lines</label>
      <label>filter <input bind:value={filterQ} placeholder="substring" /></label>
      <button onclick={toggleLogs}>{es ? 'Stop stream' : 'Start stream'}</button>
    </div>
    <div id="logview" class="logview">
      {#each logs as l}
        <div class="logentry">
          <span class="at">{new Date(l.at).toLocaleTimeString()}</span>
          <span class="stream">[{l.stream ?? 'log'}]</span>
          <span class="line">{l.line}</span>
        </div>
      {/each}
      {#if logs.length === 0 && es}
        <div class="muted">Waiting for log events…</div>
      {/if}
    </div>
  </section>
{/if}

<style>
  .site-header {
    margin-bottom: 1rem;
    padding-bottom: 0.5rem;
    border-bottom: 1px solid #ccc;
  }
  .site-header h1 {
    font-size: 1.5rem;
    margin: 0 0 0.5rem 0;
  }
  .meta {
    font-size: 0.9rem;
    color: #444;
    line-height: 1.6;
  }
  .slug {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-weight: 700;
  }
  .divider {
    margin: 0 0.35rem;
    color: #999;
  }
  .badge {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.85rem;
    border: 1px solid #ccc;
    border-radius: 3px;
    padding: 0 0.35rem;
    background: #f5f5f5;
  }
  .grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 1rem;
    margin-top: 0.5rem;
  }
  @media (max-width: 700px) {
    .grid { grid-template-columns: 1fr; }
  }
  .card {
    border: 1px solid #ddd;
    border-radius: 6px;
    padding: 0.75rem;
    background: #fbfbfb;
  }
  .card h2 {
    font-size: 1.1rem;
    margin: 0 0 0.6rem 0;
  }
  table {
    border-collapse: collapse;
    width: 100%;
    font-size: 0.85rem;
  }
  th,
  td {
    border: 1px solid #ccc;
    padding: 0.3rem 0.5rem;
    text-align: left;
  }
  th {
    background: #f0f0f0;
  }
  .toolbar {
    display: flex;
    gap: 0.75rem;
    align-items: center;
    margin: 0.5rem 0 0.5rem 0;
    flex-wrap: wrap;
  }
  .toolbar label {
    font-size: 0.9rem;
    display: flex;
    align-items: center;
    gap: 0.3rem;
  }
  .toolbar input[type='number'] {
    width: 70px;
  }
  .logview {
    border: 1px solid #ccc;
    border-radius: 4px;
    background: #111;
    color: #e8e8e8;
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.8rem;
    line-height: 1.4;
    height: 300px;
    overflow: auto;
    padding: 0.5rem;
  }
  .logentry {
    margin: 0 0 0.25rem 0;
    white-space: pre-wrap;
    word-break: break-all;
  }
  .at {
    color: #8ab4f8;
    user-select: none;
  }
  .stream {
    color: #ffb86c;
    margin-right: 0.4rem;
  }
  .line {
    color: #e8e8e8;
  }
  .alert {
    padding: 0.6rem 0.8rem;
    border-radius: 4px;
    margin: 0 0 1rem 0;
    font-size: 0.95rem;
  }
  .alert-error {
    background: #fdecea;
    border: 1px solid #f5c2c2;
    color: #8a1f1f;
  }
  .muted {
    color: #666;
    font-size: 0.95rem;
  }
</style>
