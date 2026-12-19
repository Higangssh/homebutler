<script>
  import Icon from './Icon.svelte';
  import { onMount } from 'svelte';
  import {
    getWatch,
    getWatchIncidents,
    getWatchIncident,
    addWatchTarget,
    removeWatchTarget,
    checkWatchTargets,
  } from './api.js';

  let { canAct = false } = $props();

  let overview = $state(null);
  let incidents = $state(null);
  let error = $state('');

  // All three actions here are the first tier: they run on the click that
  // asked for them. A target removed by mistake is a target added back, and a
  // check that was not needed costs one poll. Nothing to confirm.
  let busy = $state('');
  let actionError = $state('');
  let checked = $state('');
  let newContainer = $state('');
  let newKind = $state('docker');

  async function reload() {
    [overview, incidents] = await Promise.all([getWatch(), getWatchIncidents(25)]);
  }

  async function run(label, work) {
    if (busy) return;
    busy = label;
    actionError = '';
    try {
      const result = await work();
      await reload();
      return result;
    } catch (err) {
      actionError = err.message;
    } finally {
      busy = '';
    }
  }

  async function add(event) {
    event.preventDefault();
    const container = newContainer.trim();
    if (!container) return;
    const result = await run('add', () => addWatchTarget({ container, kind: newKind }));
    // AddTarget answers added:false for a container already on the list, which
    // is not an error and not something to report as a success either.
    if (result && result.added === false) {
      actionError = `${container} is already on the watch list`;
      return;
    }
    if (result) newContainer = '';
  }

  async function checkNow() {
    const result = await run('check', checkWatchTargets);
    if (!result) return;
    const found = result.incidents?.length ?? 0;
    checked = found === 0
      ? 'Checked every target just now. Nothing had restarted.'
      : `Checked every target just now. ${found} incident(s) recorded.`;
  }

  let openId = $state('');
  let openIncident = $state(null);
  let openError = $state('');

  onMount(async () => {
    try {
      await reload();
    } catch (err) {
      error = err.message;
    }
  });

  // The list has no logs in it on purpose, so opening one is a second request.
  async function toggle(id) {
    if (openId === id) {
      openId = '';
      return;
    }
    openId = id;
    openIncident = null;
    openError = '';
    try {
      openIncident = await getWatchIncident(id);
    } catch (err) {
      openError = err.message;
    }
  }

  function when(value) {
    const at = new Date(value);
    const minutes = Math.round((Date.now() - at.getTime()) / 60000);
    if (minutes < 1) return 'just now';
    if (minutes < 60) return `${minutes}m ago`;
    const hours = Math.round(minutes / 60);
    if (hours < 48) return `${hours}h ago`;
    return `${Math.round(hours / 24)}d ago`;
  }

  function exact(value) {
    return new Date(value).toLocaleString();
  }

  // FlappingResult has no json tags on the Go side, so it arrives with Go field
  // names. Adding tags would change what `watch history --json` and the MCP
  // tool return, which is not this view's decision to make.
  function flapping(incident) {
    return incident.flapping?.is_flapping ? incident.flapping : null;
  }
</script>

<div class="watch-view">
  {#if error}
    <div class="card wide"><p class="error">{error}</p></div>
  {:else if !overview}
    <div class="card wide"><p class="loading">Loading watch state…</p></div>
  {:else}
    {#if overview.targets.length > 0 && !overview.service.installed}
      <!-- The same state doctor warns about, in the same words: a list with
           entries and homebutler's own user service not installed; a watch
           run some other way is not seen by this check. -->
      <div class="card wide banner">
        <span class="icon-tile warn"><Icon /></span>
        <div class="grow">
          <strong>{overview.targets.length} target(s) on the watch list and no service installed to check them</strong>
          <span class="say">This checks only for homebutler's own user service (a systemd user unit or a launchd agent). A watch run any other way, by hand, under tmux, as a system unit or in a container, is not seen here, and may not come back after a reboot.</span>
          <code class="command">homebutler watch install</code>
        </div>
        <span class="pill warn">Not installed</span>
      </div>
    {:else if overview.targets.length > 0}
      <div class="card wide banner">
        <span class="icon-tile ok"><Icon name="check" /></span>
        <div class="grow">
          <strong>{overview.targets.length} target(s) watched by an installed service</strong>
          <span class="say">Unit: <code>{overview.service.unit}</code></span>
        </div>
        <span class="pill ok">Installed</span>
      </div>
    {/if}

    <div class="card watched">
      <div class="card-header">
        <h2>Watched</h2>
        <span class="sub">{overview.targets.length}</span>
        {#if canAct && overview.targets.length > 0}
          <button class="btn end" onclick={checkNow} disabled={!!busy}>
            {busy === 'check' ? 'Checking…' : 'Check now'}
          </button>
        {/if}
      </div>

      {#if checked}
        <p class="saved note">{checked}</p>
      {/if}
      {#if actionError}
        <p class="error note">{actionError}</p>
      {/if}

      {#if overview.targets.length === 0}
        <p class="empty">
          Nothing is being watched. <code>homebutler watch add &lt;container&gt;</code>
        </p>
      {:else}
        <div class="list">
          {#each overview.targets as target}
            <div class="row mini-card">
              <div class="grow">
                <div class="head">
                  <span class="name">{target.container}</span>
                  <span class="pill kind">{target.kind || 'docker'}</span>
                </div>
                {#if target.unit && target.unit !== target.container}
                  <code class="unit">{target.unit}</code>
                {/if}
                <div class="meta">watched since {exact(target.added_at)}</div>
              </div>
              {#if canAct}
                <button
                  class="btn text remove"
                  aria-label="Stop watching {target.container}"
                  disabled={!!busy}
                  onclick={() => run('remove', () => removeWatchTarget(target.container))}
                >Stop watching</button>
              {/if}
            </div>
          {/each}
        </div>
      {/if}

      {#if canAct}
        <form class="add" onsubmit={add}>
          <input
            name="container"
            placeholder="container name"
            aria-label="Container to watch"
            bind:value={newContainer}
            disabled={!!busy}
          />
          <select name="kind" aria-label="How it is supervised" bind:value={newKind} disabled={!!busy}>
            <option value="docker">docker</option>
            <option value="systemd">systemd</option>
            <option value="pm2">pm2</option>
          </select>
          <button class="btn primary" type="submit" disabled={!!busy || !newContainer.trim()}>
            {busy === 'add' ? 'Adding…' : 'Watch it'}
          </button>
        </form>
        {#if overview.targets.length > 0 && !overview.service.installed}
          <p class="hint note-after">
            Adding it records nothing until a service is installed to poll the list.
          </p>
        {/if}
      {/if}
    </div>

    <div class="card incidents-card">
      <div class="card-header">
        <h2>Incidents</h2>
        <span class="sub">
          {#if overview.retention.max > 0}
            {overview.retention.kept} of {overview.retention.max} kept
          {:else}
            {overview.retention.kept} kept · unlimited
          {/if}
        </span>
      </div>

      {#if !incidents}
        <p class="loading">Loading incidents…</p>
      {:else if incidents.length === 0}
        <p class="empty">No incidents recorded. Nothing being watched has restarted.</p>
      {:else}
        <div class="incidents">
          {#each incidents as incident}
            <div class="incident" class:open={openId === incident.id}>
              <button
                class="incident-head"
                aria-expanded={openId === incident.id}
                onclick={() => toggle(incident.id)}
              >
                <span class="container">{incident.container}</span>
                <span class="tags">
                  {#if flapping(incident)}
                    <span class="pill warn">flapping · {incident.flapping.count} in {incident.flapping.window}</span>
                  {/if}
                  {#if incident.oom_killed}
                    <span class="pill bad">OOM killed</span>
                  {/if}
                  {#if incident.exit_code !== undefined && incident.exit_code !== null}
                    <span class="pill">exit {incident.exit_code}</span>
                  {/if}
                  <span class="pill">restart #{incident.restart_count}</span>
                </span>
                <span class="when meta" title={exact(incident.detected_at)}>{when(incident.detected_at)}</span>
                <span class="chev"><Icon name="chevron" size={16} /></span>
              </button>

              {#if openId === incident.id}
                <div class="detail">
                  {#if openError}
                    <p class="error">{openError}</p>
                  {:else if !openIncident}
                    <p class="loading">Loading logs…</p>
                  {:else}
                    <div class="logs">
                      <div class="log-block">
                        <span class="log-label">Before the restart</span>
                        <pre>{openIncident.pre_logs || '(nothing captured)'}</pre>
                      </div>
                      <div class="log-block">
                        <span class="log-label">After</span>
                        <pre>{openIncident.post_logs || '(nothing captured)'}</pre>
                      </div>
                    </div>
                  {/if}
                </div>
              {/if}
            </div>
          {/each}
        </div>
      {/if}
    </div>

    <p class="hint wide center">Recorded by <code>homebutler watch</code> on this machine.</p>
  {/if}
</div>

<style>
  .watch-view {
    display: grid;
    grid-template-columns: repeat(12, minmax(0, 1fr));
    gap: 16px;
    align-items: start;
  }

  .wide {
    grid-column: span 12;
  }

  .watched {
    grid-column: span 5;
  }

  .incidents-card {
    grid-column: span 7;
  }

  .banner {
    display: flex;
    align-items: flex-start;
    gap: 14px;
  }

  .banner .grow {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .banner strong {
    font-size: 16px;
    line-height: 1.4;
  }

  .say {
    font-size: 14px;
    color: var(--text-2);
  }

  .banner .command {
    margin-top: 6px;
  }

  .icon-tile.ok {
    background: var(--ok-weak);
    color: var(--ok-text);
  }

  .note {
    margin-bottom: 8px;
  }

  .mini-card {
    align-items: center;
  }

  .head {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px 8px;
  }

  .unit {
    display: inline-block;
    margin-top: 4px;
    font-size: 12px;
  }

  .add {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-top: 16px;
    padding-top: 16px;
    border-top: 1px solid var(--line);
  }

  .add input {
    flex: 1 1 10rem;
  }

  .note-after {
    margin-top: 8px;
  }

  .incidents {
    display: flex;
    flex-direction: column;
  }

  .incident + .incident {
    border-top: 1px solid var(--line);
  }

  .incident-head {
    width: 100%;
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px 10px;
    min-height: 52px;
    padding: 12px 8px;
    margin: 0 -8px;
    width: calc(100% + 16px);
    border: 0;
    border-radius: var(--radius-s);
    background: none;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }

  .incident-head:hover {
    background: var(--row-hover);
  }

  .container {
    font-size: 16px;
    font-weight: 600;
    min-width: 6rem;
  }

  .tags {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    flex: 1;
  }

  .when {
    white-space: nowrap;
  }

  .chev {
    display: inline-flex;
    color: var(--text-3);
    transition: transform 0.15s ease;
  }

  .open .chev {
    transform: rotate(90deg);
  }

  .detail {
    padding: 4px 0 16px;
  }

  .logs {
    display: grid;
    gap: 12px;
  }

  .log-label {
    font-size: 13px;
    font-weight: 600;
    color: var(--text-3);
  }

  pre {
    margin-top: 6px;
    padding: 12px 14px;
    background: var(--bg);
    border-radius: var(--radius-s);
    font-family: var(--mono);
    font-size: 12px;
    line-height: 1.6;
    color: var(--text);
    overflow-x: auto;
    white-space: pre;
  }

  .center {
    text-align: center;
  }

  @media (max-width: 960px) {
    .watched,
    .incidents-card {
      grid-column: span 12;
    }

    .watch-view {
      gap: 12px;
    }
  }
</style>
