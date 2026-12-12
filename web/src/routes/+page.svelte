<script>
  import { listSites, createSite, deleteSite } from '$lib/api.js';

  let sites = $state([]);
  let loading = $state(false);
  let error = $state('');
  let creating = $state(false);
  let showForm = $state(false);
  let form = $state({ slug: '', name: '', type: 'static', spec: '{}', limits: '', domains: '', env: '' });

  async function load() {
    loading = true; error = '';
    try {
      const res = await listSites({ limit: 100 });
      sites = res.items ?? [];
    } catch (e) {
      error = e.message || 'Failed to load sites';
    } finally {
      loading = false;
    }
  }

  async function onCreate(ev) {
    ev.preventDefault(); creating = true; error = '';
    let spec = {}, limits = {}, env = {}, domains = [];
    try { if (form.spec.trim()) spec = JSON.parse(form.spec || '{}'); }
    catch { error = 'spec must be valid JSON'; creating = false; return; }
    try { if (form.limits.trim()) limits = JSON.parse(form.limits || '{}'); }
    catch { error = 'limits must be valid JSON'; creating = false; return; }
    try { if (form.env.trim()) env = JSON.parse(form.env || '{}'); }
    catch { error = 'env must be valid JSON'; creating = false; return; }
    if (form.domains.trim()) domains = form.domains.split(',').map((s) => s.trim()).filter(Boolean);
    try {
      await createSite({
        slug: form.slug, name: form.name, type: form.type, spec,
        ...(Object.keys(limits).length ? { limits } : {}),
        ...(Object.keys(env).length ? { env } : {}),
        ...(domains.length ? { domains } : {}),
      });
      form.slug = ''; form.name = ''; form.spec = '{}'; form.limits = ''; form.domains = ''; form.env = '';
      showForm = false;
      await load();
    } catch (e) {
      error = e.message || 'Create failed';
    } finally {
      creating = false;
    }
  }

  async function onDelete(id, name) {
    if (!window.confirm(`Delete site “${name}”?`)) return;
    try {
      await deleteSite(id);
      await load();
    } catch (e) {
      error = e.message || 'Delete failed';
    }
  }

  $effect(() => { load(); });
</script>

<div class="page">
  <div class="glass card glass-elevated">
    <div style="display:flex; align-items:center; justify-content:space-between; gap:1rem; margin-bottom:1rem; flex-wrap:wrap;">
      <div>
        <div class="section-title"><span class="accent-line"></span>Sites</div>
        <div class="section-sub">Manage your deployed sites.</div>
      </div>
      <button class="btn btn-accent" onclick={() => (showForm = !showForm)} disabled={creating}>
        {creating ? 'Creating…' : 'New site'}
      </button>
    </div>

    {#if error}<div class="alert alert--error" role="alert">{error}</div>{/if}

    <section class="table-wrap" style="margin-top:1rem;">
      <table>
        <thead>
          <tr>
            <th style="width:30%">Slug / Name</th>
            <th>Type</th>
            <th>State</th>
            <th>Revision</th>
            <th style="width:22%">Created</th>
            <th style="width:16%">Actions</th>
          </tr>
        </thead>
        <tbody>
          {#if loading}
            <tr><td colspan="6"><div class="skeleton-text lg" style="width:28%"></div></td></tr>
          {:else if sites.length === 0}
            <tr>
              <td colspan="6">
                <div class="empty"><h3>No sites yet</h3><p>Create your first site to get started.</p></div>
              </td>
            </tr>
          {:else}
            {#each sites as site}
              <tr>
                <td>
                  <div style="display:flex; flex-direction:column; gap:2px;">
                    <a href={`/sites/${site.id}`} style="color:var(--text); text-decoration:none; font-weight:600;">{site.slug}</a>
                    <span style="font-size:0.78rem; color:var(--text-muted);">{site.name}</span>
                  </div>
                </td>
                <td><span class="badge">{site.type}</span></td>
                <td><span class="badge badge--{site.state}">{site.state}</span></td>
                <td>{site.spec_revision}</td>
                <td style="color:var(--text-muted); font-size:0.82rem;">{site.created_at ? new Date(site.created_at).toLocaleString() : '—'}</td>
                <td style="display:flex; gap:0.5rem;">
                  <a href={`/sites/${site.id}`} class="btn btn-glass" style="padding:0.32rem 0.6rem; font-size:0.8rem;">Open</a>
                  <button class="btn btn-danger" style="padding:0.32rem 0.6rem; font-size:0.8rem;" onclick={() => onDelete(site.id, site.name)} disabled={loading}>Delete</button>
                </td>
              </tr>
            {/each}
          {/if}
        </tbody>
      </table>
    </section>

    {#if showForm}
      <section class="glass card" style="margin-top:1rem;">
        <div class="section-title" style="margin-bottom:0.75rem;">Create site</div>
        <form onsubmit={onCreate} class="form-grid form-grid--2">
          <label>
            Slug
            <input bind:value={form.slug} placeholder="my-app" required />
          </label>
          <label>
            Name
            <input bind:value={form.name} placeholder="My App" required />
          </label>
          <label>
            Type
            <select bind:value={form.type}>
              <option value="static">Static</option>
              <option value="container">Container</option>
              <option value="compose">Compose</option>
              <option value="php">PHP</option>
              <option value="wordpress">WordPress</option>
              <option value="node">Node</option>
              <option value="python">Python</option>
              <option value="proxy">Proxy</option>
            </select>
          </label>
          <label style="grid-column: 1 / -1;">
            Spec (JSON)
            <textarea bind:value={form.spec} placeholder='JSON spec'></textarea>
          </label>
          <label style="grid-column: 1 / -1;">
            Env (JSON, optional)
            <textarea bind:value={form.env} placeholder='ENV (JSON)'></textarea>
          </label>
          <label style="grid-column: 1 / -1;">
            Limits (JSON, optional)
            <textarea bind:value={form.limits} placeholder='LIMITS (JSON)'></textarea>
          </label>
          <label>
            Domains (optional)
            <input bind:value={form.domains} placeholder="app.example.com" />
          </label>
          <label style="grid-column: 1 / -1; display:flex; align-items:flex-end; gap:0.5rem;">
            <button type="submit" class="btn btn-accent" disabled={creating}>{creating ? 'Creating…' : 'Create site'}</button>
            <button type="button" class="btn btn-glass" onclick={() => (showForm = false)}>Cancel</button>
          </label>
        </form>
      </section>
    {/if}
  </div>
</div>

