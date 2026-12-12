<script>
  import { login, getMe } from '$lib/api.js';
  import { goto } from '$app/navigation';

  let email = $state('');
  let password = $state('');
  let loggingIn = $state(false);
  let error = $state('');

  async function onSubmit(ev) {
    ev.preventDefault(); error = ''; loggingIn = true;
    try {
      await login(email, password);
      await goto('/', { replaceState: true });
    } catch (e) {
      if (e.status === 401) error = 'Invalid email or password.';
      else if (e.status === 429) error = 'Too many attempts. Try again later.';
      else error = e.message || 'Login failed.';
    } finally {
      loggingIn = false;
    }
  }

  // Already signed in? Send them to the dashboard.
  $effect(() => {
    if (typeof window === 'undefined') return;
    getMe().then(() => goto('/', { replaceState: true })).catch(() => {});
  });
</script>

<div class="login-shell">
  <div class="glass card glass-lg" style="max-width:440px; width:100%; padding:1.75rem; margin:0 auto;">
    <div class="section-title" style="text-align:center; margin-bottom:0.25rem;">
      <span class="accent-line"></span>Sign in
    </div>
    <p class="section-sub" style="text-align:center; margin-bottom:1.5rem;">DeployPanel control plane</p>

    {#if error}<div class="alert alert--error" role="alert">{error}</div>{/if}

    <form onsubmit={onSubmit} class="form-grid">
      <label>
        Email
        <input type="email" bind:value={email} placeholder="you@example.com" required />
      </label>
      <label>
        Password
        <input type="password" bind:value={password} required />
      </label>
      <button type="submit" class="btn btn-accent" disabled={loggingIn}>
        {loggingIn ? 'Signing in…' : 'Sign in'}
      </button>
    </form>

    <p class="field-note" style="text-align:center; margin-top:1.5rem;">
      Need an account? Bootstrap the owner first with:<br />
      <code style="color:var(--accent-cyan);">dpd admin create --email you@example.com</code>
    </p>
  </div>
</div>

<style>
  .login-shell {
    min-height: calc(100vh - 64px);
    display: flex; align-items: center; justify-content: center;
    padding: 1.5rem 0.9rem;
  }
  code {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.85rem; padding: 0.15rem 0.4rem; border-radius: 6px;
    background: rgba(255,255,255,0.06); border: 1px solid var(--glass-border);
  }
</style>

