<script>
  import { onMount, tick } from 'svelte';
  import {
    defaultServer,
    getConfig,
    getServers,
    getServerStatus,
    getVersion,
    clearToken,
    onUnauthorized,
    setToken,
    UnauthorizedError,
  } from './lib/api.js';
  import TokenGate from './lib/TokenGate.svelte';
  import ServerOverviewCard from './lib/ServerOverviewCard.svelte';
  import StatusCard from './lib/StatusCard.svelte';
  import DockerCard from './lib/DockerCard.svelte';
  import ProcessCard from './lib/ProcessCard.svelte';
  import AlertCard from './lib/AlertCard.svelte';
  import PortsCard from './lib/PortsCard.svelte';
  import WakeCard from './lib/WakeCard.svelte';
  import Settings from './lib/settings/Settings.svelte';
  import LeaveSheet from './lib/settings/LeaveSheet.svelte';
  import { go, nav, startRouting } from './lib/nav.svelte.js';
  import { hashFor, parseHash } from './lib/route.js';
  import ReportCard from './lib/ReportCard.svelte';
  import WatchCard from './lib/WatchCard.svelte';
  import AppsCard from './lib/AppsCard.svelte';
  import BackupCard from './lib/BackupCard.svelte';
  import ProxmoxCard from './lib/ProxmoxCard.svelte';
  import SummaryHero from './lib/SummaryHero.svelte';
  import AttentionCard from './lib/AttentionCard.svelte';

  const tabs = [
    { id: 'dashboard', label: 'Dashboard' },
    { id: 'report', label: 'Report' },
    { id: 'watch', label: 'Watch' },
    { id: 'apps', label: 'Apps' },
    { id: 'backup', label: 'Backup' },
    { id: 'settings', label: 'Settings' },
  ];

  // On a phone the tabs scroll sideways. The one that was picked is brought
  // into view, so a tab picked at the end of the strip is never the one cut off.
  function reveal(node, active) {
    const show = (on) => on && node.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
    show(active);
    return { update: show };
  }

  let servers = $state([]);
  let selectedServer = $state('');
  let version = $state('dev');
  // The tab, and in Settings the section, come from the URL hash, so a
  // reload or the browser's Back lands where the person was.
  const route = $derived(parseHash(nav.hash));
  const activeTab = $derived(route.tab);

  // 'checking' until one request has answered. Nothing that fetches is mounted
  // before then, so a dashboard that needs a token says so once instead of
  // every card reporting its own 401.
  let auth = $state('checking');
  // Whether the dashboard itself has been shown yet. After that it stays
  // mounted, hidden, while the token is asked for again.
  let opened = $state(false);
  let returnTo = null;
  let lastFocused = null;
  $effect(() => {
    if (auth === 'ok') opened = true;
  });
  let rejected = $state(false);

  // Whether this dashboard can run an action at all. Without a token the
  // action routes are not registered, so a button would 404 rather than 401 —
  // the screen cannot tell that apart from a missing feature by status code,
  // and finding out by calling is the wrong way round. /api/config already
  // answers it, and reading the same flag the Settings tab reads keeps there
  // from being a second copy to disagree with.
  let canAct = $state(false);

  // /api/version is the cheapest guarded endpoint, so it answers the only
  // question that has to be settled first.
  async function checkAuth() {
    try {
      const v = await getVersion();
      version = v.version || 'dev';
      auth = 'ok';
      return true;
    } catch (err) {
      if (err instanceof UnauthorizedError) {
        auth = 'token-required';
        return false;
      }
      // Anything else is a failure the cards can describe better than a
      // full-page message can.
      auth = 'ok';
      return true;
    }
  }

  async function loadCapabilities() {
    try {
      const cfg = await getConfig();
      canAct = !!cfg.editable;
    } catch {
      // A dashboard that cannot answer this is one that shows no actions,
      // which is the safe way to be wrong about it.
      canAct = false;
    }
  }

  async function loadServers() {
    try {
      servers = await getServers();
      selectedServer = defaultServer(servers);
    } catch {}
  }

  async function submitToken(token) {
    setToken(token);
    rejected = false;
    if (await checkAuth()) {
      await tick();
      if (returnTo?.isConnected) returnTo.focus();
      returnTo = null;
      await Promise.all([loadServers(), loadCapabilities()]);
      return;
    }
    // Never keep a credential the server has refused: the next page load would
    // send it again and land back here with nothing said about why.
    clearToken();
    rejected = true;
  }

  onMount(() => {
    const stopRouting = startRouting();
    // A token can stop being valid while the page is open — the server gets
    // restarted under a different one — so any 401 comes back here.
    onUnauthorized(() => {
      // Where the person was (the Save they pressed), to go back to once the
      // token is accepted; the dashboard behind the question keeps it. The
      // last thing focused rather than what has focus now: a Save disables
      // itself while the request is out, and a disabled button lets go.
      if (auth === 'ok') returnTo = lastFocused;
      auth = 'token-required';
    });
    const track = (event) => {
      if (auth === 'ok' && event.target instanceof HTMLElement) lastFocused = event.target;
    };
    window.addEventListener('focusin', track);
    checkAuth().then((ok) => ok && Promise.all([loadServers(), loadCapabilities()]));
    return () => {
      stopRouting();
      window.removeEventListener('focusin', track);
    };
  });
</script>

{#if auth === 'checking' && !opened}
  <div class="booting"></div>
{:else}
  {#if auth === 'token-required'}
    <TokenGate {rejected} onsubmit={submitToken} />
  {/if}
  {#if opened}
  <!-- Once the dashboard has been open, a token that stops working hides it
       behind the question rather than throwing it away: a settings section
       with unsaved changes is still there, as typed, when the token is
       given again. -->
  <div class="body" hidden={auth !== 'ok'} inert={auth !== 'ok'}>
  <header class="top">
    <div class="top-in">
      <div class="brand">
        <img src="/mascot.png" alt="" class="logo" width="28" height="28" />
        <h1>HomeButler</h1>
      </div>
      <nav class="tabs" aria-label="Sections">
        {#each tabs as tab}
          <button
            type="button"
            class="tab"
            class:active={activeTab === tab.id}
            aria-current={activeTab === tab.id ? 'page' : undefined}
            onclick={() => go(hashFor(tab.id))}
            use:reveal={activeTab === tab.id}
          >{tab.label}</button>
        {/each}
      </nav>
      {#if (activeTab === 'dashboard' || activeTab === 'report') && servers.length > 0}
        <div class="picker">
          <select bind:value={selectedServer} aria-label="Server">
            {#each servers as srv}
              <option value={srv.name}>{srv.name}{srv.local ? (srv.visible === false ? ' (local, not visible from this container)' : ' (local)') : ''}</option>
            {/each}
          </select>
        </div>
      {/if}
    </div>
  </header>

  <main class="wrap" class:dashboard={activeTab === 'dashboard'}>
    {#if activeTab === 'dashboard'}
      <div class="s12"><SummaryHero /></div>
      <div class="s6"><AttentionCard /></div>
      <div class="s6"><ServerOverviewCard /></div>
      <div class="s12"><StatusCard server={selectedServer} /></div>
      <div class="s8"><DockerCard server={selectedServer} {canAct} /></div>
      <div class="s4"><WakeCard {canAct} /></div>
      <div class="s4"><AlertCard server={selectedServer} /></div>
      <div class="s4"><PortsCard server={selectedServer} /></div>
      <div class="s4"><ProcessCard server={selectedServer} /></div>
      <div class="s12"><ProxmoxCard {canAct} /></div>
    {:else if activeTab === 'report'}
      <ReportCard server={selectedServer} {canAct} />
    {:else if activeTab === 'watch'}
      <WatchCard {canAct} />
    {:else if activeTab === 'apps'}
      <AppsCard {canAct} />
    {:else if activeTab === 'backup'}
      <BackupCard {canAct} />
    {:else}
      <Settings section={route.section} />
    {/if}
  </main>

  {#if auth === 'ok'}<LeaveSheet />{/if}

  <footer>
    <span>homebutler {version} · powered by Go</span>
  </footer>
  </div>
  {/if}
{/if}

<style>
  .booting {
    min-height: 100vh;
  }

  .body {
    display: contents;
  }

  .body[hidden] {
    display: none;
  }

  .top {
    position: sticky;
    top: 0;
    z-index: 20;
    background: var(--top-bg);
    -webkit-backdrop-filter: saturate(1.4) blur(14px);
    backdrop-filter: saturate(1.4) blur(14px);
  }

  .top-in {
    display: flex;
    align-items: center;
    gap: 20px;
    max-width: 1240px;
    margin: 0 auto;
    padding: 12px 24px;
  }

  .brand {
    display: flex;
    align-items: center;
    gap: 8px;
    flex: none;
  }

  .logo {
    width: 28px;
    height: 28px;
    object-fit: contain;
  }

  h1 {
    font-size: 17px;
    font-weight: 700;
    letter-spacing: -0.02em;
    color: var(--text);
  }

  .tabs {
    display: flex;
    gap: 4px;
    min-width: 0;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .tabs::-webkit-scrollbar {
    display: none;
  }

  .tab {
    flex: none;
    min-height: 36px;
    padding: 8px 14px;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--text-3);
    font: inherit;
    font-size: 15px;
    font-weight: 600;
    cursor: pointer;
    transition: background-color 0.15s ease, color 0.15s ease;
  }

  .tab:hover {
    color: var(--text);
  }

  .tab:focus-visible {
    outline-offset: -2px;
  }

  .tab.active {
    background: var(--card);
    color: var(--text);
    box-shadow: var(--shadow-tab);
  }

  .picker {
    margin-left: auto;
    min-width: 0;
  }

  .picker select {
    max-width: 100%;
    min-height: 36px;
    padding: 7px 34px 7px 14px;
    border: 0;
    border-radius: 999px;
    background-color: var(--card);
    color: var(--text-2);
    font-size: 14px;
    font-weight: 600;
    text-overflow: ellipsis;
    box-shadow: var(--shadow-tab);
  }

  .wrap {
    flex: 1;
    width: 100%;
    max-width: 1240px;
    margin: 0 auto;
    padding: 16px 24px 48px;
    display: grid;
    grid-template-columns: repeat(12, minmax(0, 1fr));
    gap: 16px;
    align-items: start;
  }

  .wrap.dashboard {
    align-items: stretch;
  }

  /* Every tab's content is placed on the same twelve columns. A child that is
     not given a span takes the whole row. */
  .wrap > :global(*) {
    grid-column: span 12;
    min-width: 0;
  }

  .wrap > :global(.s8) { grid-column: span 8; }
  .wrap > :global(.s7) { grid-column: span 7; }
  .wrap > :global(.s6) { grid-column: span 6; }
  .wrap > :global(.s5) { grid-column: span 5; }
  .wrap > :global(.s4) { grid-column: span 4; }

  /* A card fills the cell it was given, so two cards side by side end on the
     same line. */
  .wrap > div > :global(.card) {
    height: 100%;
  }

  footer {
    text-align: center;
    padding: 8px 16px 32px;
    color: var(--text-3);
    font-size: 13px;
  }

  @media (max-width: 960px) {
    .wrap > :global(*) {
      grid-column: span 12 !important;
    }

    .wrap {
      padding: 12px 16px 40px;
      gap: 12px;
    }
  }

  @media (max-width: 860px) {
    .top-in {
      flex-wrap: wrap;
      gap: 8px 12px;
      padding: 10px 16px;
    }

    /* The tabs get a line of their own and scroll sideways if they have to.
       They are not clipped: the strip runs to the screen's edge and the last
       tab can always be scrolled to. */
    .tabs {
      order: 3;
      flex: 1 0 100%;
      margin: 0 -16px;
      padding: 0 16px 2px;
      scroll-padding: 0 16px;
    }

    /* The tabs share the width when they fit; on a 390px phone six do not,
       and the strip scrolls rather than cutting the last one off. */
    .tabs {
      gap: 2px;
    }

    .tab {
      flex: 1 0 auto;
      padding: 8px 9px;
      font-size: 14px;
    }

    .picker {
      flex: 1 1 0;
      display: flex;
      justify-content: flex-end;
    }
  }

  /* Six tabs fit across a 390px phone at this size, so none is scrolled out
     of sight on the phones most people have. A narrower screen still scrolls. */
  @media (max-width: 430px) {
    .tabs {
      gap: 0;
    }

    .tab {
      padding: 8px 6px;
      font-size: 13px;
    }
  }

  @media (pointer: coarse) {
    .tab,
    .picker select {
      min-height: 44px;
    }
  }
</style>

