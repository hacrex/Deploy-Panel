<script>
  import { listSites, createSite } from '$lib/api.js';

  let sites = $state([]);
  let loading = $state(false);
  let error = $state('');
  let ok = $state('');

  const form = $state({ slug: '', name: '', type: 'static', spec: '{}', limits: '', domains: '' });
  let creating = $state(false);

  async function load() {
    if (typeof window === 'undefined') return;
    loading = true;
    error = '';
    try {
      const res = await listSites({ limit: 50 });
      sites = res.items ?? [];
      ok = sites.length ? `${sites.length} site(s)` : '';
    } catch (e) {
      error = e.message || 'Failed to load sites';
    } finally {
      loading = false;
    }
  }

  async function onCreate(event) {
    event.preventDefault();
    creating = true;
    error = '';
    ok = '';

    let limits = {};
    if (form.limits.trim()) {
      try {
        limits = JSON.parse(form.limits);
      } catch (_) {
        error = 'limits must be a JSON object';
        creating = false;
        return;
      }
    }

    let domains = [];
    if (form.domains.trim()) {
      domains = form.domains.split(',').map((s) => s.trim()).filter(Boolean);
    }

    let spec = {};
    if (form.spec.trim()) {
      try {
        spec = JSON.parse(form.spec);
      } catch (_) {
        error = 'spec must be a JSON object';
        creating = false;
        return;
      }
    }

    try {
      const site = await createSite({
        slug: form.slug,
        name: form.name,
        type: form.type,
        spec,
        ...(Object.keys(limits).length ? { limits } : {}),
        ...(domains.length ? { domains } : {}),
      });
      ok = `Created ${site.name} (${site.slug})`;
      form.slug = '';
      form.name = '';
      form.spec = '{}';
      form.limits = '';
      form.domains = '';
      await load();
    } catch (e) {
      error = e.message || 'Create failed';
    } finally {
      creating = false;
    }
  }

  $effect(() => {
    load();
  });
</script>

<h1>Sites</h1>

{#if error}
  <div class="alert alert-error">{error}</div>
{/if}
{#if ok}
  <div class="alert alert-ok">{ok}</div>
{/if}

<section>
  <h2>Sites</h2>
  {#if loading}
    <p class="muted">Loading sites…</p>
  {:else if sites.length === 0}
    <p class="muted">No sites yet. Create one below.</p>
  {:else}
    <table>
      <thead>
        <tr>
          <th>Slug</th>
          <th>Name</th>
          <th>Type</th>
          <th>State</th>
          <th>Desired</th>
          <th>Revision</th>
          <th>Created</th>
        </tr>
      </thead>
      <tbody>
        {#each sites as site}
          <tr>
            <td><a href={`/sites/${site.id}`}>{site.slug}</a></td>
            <td>{site.name}</td>
            <td>{site.type}</td>
            <td class="state">{site.state}</td>
            <td>{site.desired_state}</td>
            <td>{site.spec_revision}</td>
            <td>{site.created_at ? new Date(site.created_at).toLocaleString() : '—'}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
</section>

<section>
  <h2>Create site</h2>
  <form onsubmit={onCreate}>
    <label>
      Slug <input bind:value={form.slug} placeholder="my-app" required />
    </label>
    <label>
      Name <input bind:value={form.name} placeholder="My App" required />
    </label>
    <label>
      Type
      <select bind:value={form.type}>
        <option value="static">static</option>
        <option value="container">container</option>
        <option value="compose">compose</option>
        <option value="php">php</option>
        <option value="wordpress">wordpress</option>
        <option value="node">node</option>
        <option value="python">python</option>
        <option value="proxy">proxy</option>
      </select>
    </label>
    <label>
      Spec (JSON)
      <textarea bind:value={form.spec}></textarea>
    </label>
    <label>
      Limits (JSON, optional)
      <textarea bind:value={form.limits} placeholder="limits JSON (e.g. cpu_milli: 500, mem_mb: 512)" />
    </label>
    <label>
      Domains (comma-separated, optional)
      <input bind:value={form.domains} placeholder="app.example.com" />
    </label>
    <button type="submit" disabled={creating}>
      {creating ? 'Creating…' : 'Create site'}
    </button>
  </form>
</section>

<style>
  h1 {
    font-size: 1.5rem;
    margin: 0 0 1rem 0;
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
  .alert-ok {
    background: #e8f5e9;
    border: 1px solid #b9e6b9;
    color: #1e5c1e;
  }
  section {
    margin-top: 1.5rem;
  }
  h2 {
    font-size: 1.15rem;
    margin: 0 0 0.5rem 0;
  }
  .muted {
    color: #666;
    font-size: 0.95rem;
  }
  table {
    border-collapse: collapse;
    width: 100%;
    margin-top: 0.5rem;
    font-size: 0.95rem;
  }
  th,
  td {
    border: 1px solid #ccc;
    padding: 0.4rem 0.6rem;
    text-align: left;
  }
  th {
    background: #f5f5f5;
  }
  .state {
    text-transform: capitalize;
  }
  form {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.6rem;
    align-items: end;
    margin-top: 0.5rem;
  }
  label {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-size: 0.9rem;
  }
  label span,
  label > :not(input, select, textarea) {
    font-size: 0.85rem;
    color: #555;
  }
  textarea {
    grid-column: span 2;
    min-height: 80px;
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  }
  button {
    padding: 0.5rem 1rem;
    cursor: pointer;
  }
  button:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }
</style>
