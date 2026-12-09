<nav class="shell">
  <a href="/" class="brand">DeployPanel</a>
  <a href="/" class="nav">Sites</a>
  <span class="spacer"></span>
  <span class="note">v0.1 · static SPA · api/openapi.yaml only</span>
</nav>

<main>
  <slot />
</main>

<style>
  .shell {
    display: flex;
    align-items: center;
    gap: 1rem;
    padding: 0.75rem 1rem;
    border-bottom: 1px solid #ccc;
    background: #fafafa;
  }
  .brand {
    font-weight: 700;
    font-size: 1.1rem;
    text-decoration: none;
    color: #111;
  }
  .nav {
    text-decoration: none;
    color: #0a6ebd;
    font-size: 0.95rem;
  }
  .nav:hover {
    text-decoration: underline;
  }
  .spacer {
    flex: 1;
  }
  .note {
    font-size: 0.8rem;
    color: #666;
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  }
  main {
    max-width: 1000px;
    margin: 0 auto;
    padding: 1rem;
    font-family: system-ui, -apple-system, BlinkMacSystemFont, sans-serif;
    color: #222;
  }
</style>
