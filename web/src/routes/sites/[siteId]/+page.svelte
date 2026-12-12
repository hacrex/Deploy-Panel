<script>
  import { page } from '$app/stores';
  import { goto } from '$app/navigation';
  import { onDestroy } from 'svelte';
  import {
    getSite, updateSite, deleteSite,
    listDeployments, createDeployment, rollbackDeployment,
    streamLogs, getStats,
  } from '$lib/api.js';

  let site = $state(null);
  let deployments = $state([]);
  let stats = $state([]);
  let logs = $state([]);
  let es = $state(null);
  let loading = $state(false);
  let error = $state('');
  let ok = $state('');
  let tab = $state('overview');

  let following = $state(true);
  let tail = $state(200);
  let filterQ = $state('');
  let streamError = $state('');
  let autoscroll = $state(true);
  let deploying = $state(false);
  let deployError = $state('');
  let deployForm = $state({ source_kind: 'git', source_ref: '', image: '' });
  let editing = $state(false);
  let edit = $state({ name: '', desired_state: '' });

  const id = $derived(page.params.siteId);

  async function load() {
    if (!id || typeof window === 'undefined') return;
    loading = true; error = '';
    try {
      site = await getSite(id);
      const deps = await listDeployments(id);
      deployments = deps.items ?? [];
      const st = await getStats(id);
      stats = st.samples ?? [];
    } catch (e) {
      error = e.message || 'Failed to load site';
      site = null;
    } finally {
      loading = false;
    }
  }

  async function onSave() {
    editing = false;
    const patch = {};
    if (edit.name.trim()) patch.name = edit.name.trim();
    if (edit.desired_state) patch.desired_state = edit.desired_state;
    try {
      site = await updateSite(id, patch);
      ok = 'Site updated';
      setTimeout(() => { ok = ''; }, 2500);
    } catch (e) {
      error = e.message || 'Update failed';
      editing = true;
    }
  }

  async function onDeploy(ev) {
    ev.preventDefault(); deploying = true; deployError = '';
    try {
      await createDeployment(id, {
        source_kind: deployForm.source_kind,
        ...(deployForm.source_ref.trim() ? { source_ref: deployForm.source_ref } : {}),
        ...(deployForm.image.trim() ? { image: deployForm.image } : {}),
      });
      deployForm.source_ref = ''; deployForm.image = '';
      ok = 'Deployment queued';
      setTimeout(() => { ok = ''; }, 2500);
      await load();
    } catch (e) {
      deployError = e.message || 'Deploy failed';
    } finally {
      deploying = false;
    }
  }

  async function onRollback(rev) {
    if (!window.confirm(`Rollback to revision ${rev}?`)) return;
    try {
      await rollbackDeployment(id, rev);
      ok = 'Rollback queued';
      setTimeout(() => { ok = ''; }, 2500);
      await load();
    } catch (e) {
      error = e.message || 'Rollback failed';
    }
  }

  async function onDelete() {
    if (!window.confirm(`Delete site “${site?.name}”?`)) return;
    try {
      await deleteSite(id);
      ok = 'Site deleted';
      setTimeout(() => goto('/', { replaceState: true }), 800);
    } catch (e) {
      error = e.message || 'Delete failed';
    }
  }

  function startLogs() {
    if (!id) return;
    stopLogs(); logs = []; streamError = '';
    es = streamLogs(id, (entry) => { logs = [...logs, entry].slice(-400); }, { tail, follow: following, q: filterQ });
    es.onerror = () => { streamError = 'Log stream stopped.'; stopLogs(); };
  }
  function stopLogs() { if (es) { try { es.close(); } catch (_) {} es = null; } }
  function toggleLogs() { es ? stopLogs() : startLogs(); }

  $effect(() => { const el = document.getElementById('logview'); if (autoscroll && el) el.scrollTop = el.scrollHeight; });
  $effect(() => { load(); startLogs(); });
  onDestroy(() => stopLogs());
</script>

{#if loading && !site}
  <div class="page">
    <div class="glass card" style="padding:3rem; text-align:center;">
      <div class="skeleton-text lg" style="width:26%; margin:0 auto 1rem;"></div>
      <p class="muted" style="color:var(--text-muted);">Loading site…</p>
    </div>
  </div>
{:else if error && !site}
  <div class="page">
    <div class="glass card" style="padding:3rem; text-align:center;">
      <div class="alert alert--error" style="display:inline-block;">{error}</div>
      <button class="btn btn-glass" onclick={load} style="margin-top:1rem;">Retry</button>
    </div>
  </div>
{:else if site}
  <div class="page">
    {#if ok}<div class="alert alert--ok" role="status">{ok}</div>{/if}
    {#if error}<div class="alert alert--error" role="alert">{error}</div>{/if}

    <div class="glass card glass-elevated" style="margin-bottom:1.25rem;">
      <div style="display:flex; align-items:center; justify-content:space-between; gap:1rem; flex-wrap:wrap;">
        <div>
          <div class="section-title" style="margin-bottom:0.25rem;">{site.name}</div>
          <div class="section-sub">{site.slug} · {site.type} · id: {site.id}</div>
        </div>
        <div class="actions" style="display:flex; gap:0.5rem; flex-wrap:wrap;">
          {#if editing}
            <div style="display:flex; align-items:center; gap:0.5rem;">
              <input bind:value={edit.name} placeholder="name" class="input-sm" style="width:170px;" />
              <select bind:value={edit.desired_state} class="input-sm">
                <option value="running">Running</option>
                <option value="stopped">Stopped</option>
              </select>
              <button class="btn btn-glass" onclick={onSave}>Save</button>
              <button class="btn btn-glass" onclick={() => { editing = false; edit = { name: site.name, desired_state: site.desired_state }; }}>Cancel</button>
            </div>
          {:else}
            <button class="btn btn-glass" onclick={() => { editing = true; edit = { name: site.name, desired_state: site.desired_state }; }}>Edit</button>
            <button class="btn btn-danger" onclick={onDelete}>Delete site</button>
          {/if}
        </div>
      </div>
      <div style="margin-top:0.75rem; display:grid; gap:0.4rem; font-size:0.85rem; color:var(--text-muted);">
        <div><span style="color:var(--text); font-weight:600;">State:</span> <span class="badge badge--{site.state}">{site.state}</span> &nbsp; <span style="color:var(--text); font-weight:600;">Desired:</span> {site.desired_state} &nbsp; <span style="color:var(--text); font-weight:600;">Spec rev:</span> {site.spec_revision}</div>
        {#if site.domains?.length}<div><span style="color:var(--text); font-weight:600;">Domains:</span> {site.domains.join(', ')}</div>{/if}
        {#if site.created_at}<div><span style="color:var(--text); font-weight:600;">Created:</span> {new Date(site.created_at).toLocaleString()}</div>{/if}
        {#if site.updated_at}<div><span style="color:var(--text); font-weight:600;">Updated:</span> {new Date(site.updated_at).toLocaleString()}</div>{/if}
      </div>
    </div>

    <div class="tabs">
      <button class="tab {tab === 'overview' ? 'active' : ''}" onclick={() => { tab = 'overview'; }}>Overview</button>
      <button class="tab {tab === 'deployments' ? 'active' : ''}" onclick={() => { tab = 'deployments'; }}>Deployments</button>
      <button class="tab {tab === 'stats' ? 'active' : ''}" onclick={() => { tab = 'stats'; }}>Stats</button>
      <button class="tab {tab === 'logs' ? 'active' : ''}" onclick={() => { tab = 'logs'; }}>Logs</button>
    </div>

    {#if tab === 'overview'}
      <div class="glass card">
        <div class="section-title" style="margin-bottom:0.75rem;">Deployments</div>
        <form onsubmit={onDeploy} class="deploy-form" style="margin-bottom:1rem;">
          <select bind:value={deployForm.source_kind}>
            <option value="git">Git</option>
            <option value="image">Image</option>
            <option value="dockerfile">Dockerfile</option>
            <option value="compose">Compose</option>
            <option value="archive">Archive</option>
            <option value="buildpack">Buildpack</option>
          </select>
          <input bind:value={deployForm.source_ref} placeholder="ref (branch / tag / commit)" />
          <input bind:value={deployForm.image} placeholder="image (e.g. nginx:1.26)" />
          <button type="submit" class="btn btn-accent" disabled={deploying}>{deploying ? 'Queuing…' : 'Trigger deployment'}</button>
        </form>
        {#if deployError}<div class="alert alert--error">{deployError}</div>{/if}
        {#if deployments.length === 0}
          <div class="empty"><h3>No deployments yet</h3><p>Trigger a deployment to get started.</p></div>
        {:else}
          <div class="table-wrap"><table>
            <thead>
              <tr><th>Rev</th><th>Status</th><th>Source</th><th>Ref</th><th>Image</th><th>Started</th><th>Triggered by</th><th>Actions</th></tr>
            </thead>
            <tbody>
              {#each deployments as d}
                <tr>
                  <td>{d.revision}</td>
                  <td><span class="badge badge--{d.status}">{d.status}</span></td>
                  <td>{d.source_kind}</td>
                  <td style="font-size:0.8rem; color:var(--text-muted);">{d.source_ref ?? '—'}</td>
                  <td style="font-size:0.8rem; color:var(--text-muted);">{d.image ?? '—'}</td>
                  <td style="font-size:0.8rem; color:var(--text-muted);">{d.started_at ? new Date(d.started_at).toLocaleString() : '—'}</td>
                  <td style="font-size:0.8rem; color:var(--text-muted);">{d.triggered_by ?? '—'}</td>
                  <td>
                    {#if d.status === 'queued' || d.status === 'building' || d.status === 'starting'}
                      <button class="btn btn-glass" style="padding:0.28rem 0.6rem; font-size:0.78rem;" onclick={() => onRollback(d.revision)}>Rollback</button>
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table></div>
        {/if}
      </div>
    {:else if tab === 'stats'}
      <div class="glass card">
        <div class="section-title" style="margin-bottom:0.75rem;">Stats</div>
        {#if stats.length === 0}
          <div class="empty"><h3>No stats samples yet</h3><p>Resource samples appear here once the site is running.</p></div>
        {:else}
          <div class="table-wrap"><table>
            <thead>
              <tr><th>At</th><th>CPU milli</th><th>Mem bytes</th><th>Net rx</th><th>Net tx</th><th>Blk r</th><th>Blk w</th></tr>
            </thead>
            <tbody>
              {#each stats.slice(-20).reverse() as s}
                <tr>
                  <td style="font-size:0.8rem; color:var(--text-muted);">{new Date(s.at).toLocaleString()}</td>
                  <td>{s.cpu_milli ?? '—'}</td>
                  <td>{s.mem_bytes ?? '—'}</td>
                  <td>{s.net_rx ?? '—'}</td>
                  <td>{s.net_tx ?? '—'}</td>
                  <td>{s.blk_r ?? '—'}</td>
                  <td>{s.blk_w ?? '—'}</td>
                </tr>
              {/each}
            </tbody>
          </table></div>
        {/if}
      </div>
    {:else if tab === 'logs'}
      <div class="glass card">
        <div class="section-title" style="margin-bottom:0.5rem;">Logs</div>
        <div class="toolbar" style="display:flex; gap:0.7rem; align-items:center; flex-wrap:wrap; margin-bottom:0.75rem;">
          <label style="display:flex; align-items:center; gap:0.35rem; font-size:0.82rem; color:var(--text-muted);">
            <input type="checkbox" bind:checked={following} /> follow
          </label>
          <label style="display:flex; align-items:center; gap:0.35rem; font-size:0.82rem; color:var(--text-muted);">
            tail <input type="number" bind:value={tail} min="0" style="width:65px;" /> lines
          </label>
          <label style="display:flex; align-items:center; gap:0.35rem; font-size:0.82rem; color:var(--text-muted);">
            filter <input bind:value={filterQ} placeholder="substring" style="width:140px;" />
          </label>
          <button class="btn btn-glass" onclick={toggleLogs}>{es ? 'Stop stream' : 'Start stream'}</button>
          {#if streamError}
            <span style="color:var(--danger); font-size:0.82rem;">{streamError}</span>
            <button class="btn btn-glass" onclick={startLogs} style="font-size:0.82rem;">Reconnect</button>
          {/if}
        </div>
        <div id="logview" class="logview">
          {#each logs as l}
            <div class="logentry"><span class="log-at">{new Date(l.at).toLocaleTimeString()}</span> <span class="log-stream">[{l.stream ?? 'log'}]</span> <span class="log-line">{l.line}</span></div>
          {/each}
          {#if logs.length === 0 && es}<div style="color:var(--text-muted); font-size:0.82rem;">Waiting for log events…</div>{/if}
        </div>
      </div>
    {/if}
  </div>
{/if}

<style>
  .page { max-width: 1100px; margin: 0 auto; padding: 2.25rem 1rem 4rem; }
  .muted { color: var(--text-muted); font-size: 0.88rem; }
  .tabs { display: flex; gap: 0.3rem; margin: 1rem 0 0.75rem; border-bottom: 1px solid var(--glass-border); }
  .tab {
    background: transparent; border: none; border-bottom: 2px solid transparent; color: var(--text-muted);
    padding: 0.55rem 1rem; font-size: 0.88rem; font-weight: 600; cursor: pointer;
  }
  .tab:hover { color: var(--text); background: var(--glass-bg); }
  .tab.active { color: var(--accent-cyan); border-bottom-color: var(--accent-cyan); background: rgba(34,211,238,0.06); }
  .deploy-form { display: flex; gap: 0.5rem; align-items: end; flex-wrap: wrap; }
  .deploy-form select, .deploy-form input { padding: 0.5rem 0.75rem; font-size: 0.88rem; }
  .input-sm {
    padding: 0.4rem 0.6rem; font-size: 0.85rem; background: rgba(0,0,0,0.25);
    border: 1px solid var(--glass-border); border-radius: var(--radius-sm); color: var(--text);
  }
  .toolbar label { font-size: 0.82rem; color: var(--text-muted); display:flex; align-items:center; gap:0.35rem; }
  @media (max-width: 640px) {
    .page { padding: 1.4rem 0.7rem 3rem; }
    .tab { padding: 0.45rem 0.75rem; font-size: 0.8rem; }
  }
</style>

