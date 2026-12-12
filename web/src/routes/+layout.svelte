<script>
  import { onDestroy } from 'svelte';
  import { getMe, logout } from '$lib/api.js';
  import { goto } from '$app/navigation';
  import { page } from '$app/stores';

  // Global liquid-glass design system (applies app-wide).
  import '$lib/glass.css';

  let user = $state(null);
  let checking = $state(true);

  async function loadSession() {
    try {
      const me = await getMe();
      user = { id: me.id, email: me.email, memberships: me.memberships ?? [] };
    } catch (_) {
      user = null;
    } finally {
      checking = false;
    }
  }

  async function onLogout() {
    try { await logout(); } catch (_) {
      // ignore failures — clear local session either way
    }
    user = null;
    await goto('/login', { replaceState: true });
  }

  loadSession();

  // Auth guard: unauthenticated users (outside /login) are sent to sign in.
  $effect(() => {
    if (typeof window === 'undefined') return;
    const isLogin = page.url.pathname === '/login';
    if (!checking && !user && !isLogin) goto('/login', { replaceState: true });
  });
</script>

<div class="shell-nav">
  <div class="nav-inner">
    {#if user}
      <a href="/" class="brand"><span class="mark"></span>DeployPanel</a>
      <a href="/" class="nav-link">Sites</a>
      <span class="spacer"></span>
      <span class="user-chip" title={user.email}>{user.email}</span>
      <button class="btn btn-glass" onclick={onLogout}>Sign out</button>
    {:else if checking}
      <a href="/" class="brand"><span class="mark"></span>DeployPanel</a>
      <span class="spacer"></span>
      <span class="note">signing in…</span>
    {:else}
      <a href="/login" class="brand"><span class="mark"></span>DeployPanel</a>
      <span class="spacer"></span>
      <a href="/login" class="btn btn-glass">Sign in</a>
    {/if}
  </div>
</div>

<main>
  {@render slot()}
</main>

<style>
  .user-chip {
    color: var(--text-muted); font-size: 0.82rem; padding: 0.28rem 0.7rem;
    border-radius: 999px; border: 1px solid var(--glass-border);
    background: var(--glass-bg); backdrop-filter: blur(10px);
    -webkit-backdrop-filter: blur(10px);
    white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 170px;
  }
  .note { color: var(--text-muted); font-size: 0.8rem; font-style: italic; }
</style>

