<script>
  import Icon from './Icon.svelte';
  import { onMount } from 'svelte';
  import {
    getInstallable,
    getInstallStatus,
    installApp,
    uninstallApp,
    purgeApp,
  } from './api.js';
  import ConfirmByName from './ConfirmByName.svelte';

  let { canAct = false } = $props();

  // install.App has no json tags on the Go side, so the catalogue arrives with
  // Go field names. Adding tags would change what install_list returns to
  // every MCP caller, which is not this view's decision to make — the same
  // reason WatchCard reads incident.flapping.is_flapping.
  let apps = $state(null);
  let error = $state('');

  // Status is asked for one app at a time, when its row is opened. Almost
  // every entry in the catalogue is not installed, and asking for all fifteen
  // on every visit would be fifteen requests to answer a question nobody had.
  let openApp = $state('');
  let status = $state(null);
  let statusError = $state('');

  let port = $state('');
  let busy = $state('');
  let actionError = $state('');
  let result = $state(null);
  let purging = $state('');

  onMount(async () => {
    try {
      apps = await getInstallable();
    } catch (err) {
      error = err.message;
    }
  });

  async function open(app) {
    if (openApp === app.name) {
      openApp = '';
      return;
    }
    openApp = app.name;
    status = null;
    statusError = '';
    actionError = '';
    result = null;
    purging = '';
    port = app.default_port || '';
    try {
      status = await getInstallStatus(app.name);
    } catch (err) {
      statusError = err.message;
    }
  }

  async function run(label, work) {
    if (busy) return;
    busy = label;
    actionError = '';
    try {
      return await work();
    } catch (err) {
      actionError = err.message;
    } finally {
      busy = '';
    }
  }

  async function install(app) {
    result = null;
    const answer = await run('install', () => installApp(app.name, port));
    if (!answer) return;
    result = answer;
    // A refused pre-flight answers 200 with status "failed" and the reasons.
    // It is not a failure of the request: the port is taken, the operator
    // picks another and asks again, so it belongs beside the field. One with
    // a path was installed and did not stay up, so its status is a new one.
    if (answer.status !== 'failed' || answer.path) {
      status = await getInstallStatus(app.name).catch(() => null);
    }
  }

  async function uninstall(app) {
    const answer = await run('uninstall', () => uninstallApp(app.name));
    if (!answer) return;
    result = answer;
    status = await getInstallStatus(app.name).catch(() => null);
  }

  async function purge(app) {
    const answer = await run('purge', () => purgeApp(app.name));
    if (!answer) return;
    result = answer;
    purging = '';
    status = await getInstallStatus(app.name).catch(() => null);
  }
</script>

<div class="apps">
  {#if error}
    <div class="card"><p class="error">{error}</p></div>
  {:else if !apps}
    <div class="card"><p class="loading">Loading the catalogue…</p></div>
  {:else}
    <div class="card">
      <div class="card-header">
        <h2>Apps</h2>
        <span class="sub">{apps.length}</span>
      </div>
      <p class="lead">
        Each one installs as a Docker compose project under
        <code>~/.homebutler/apps</code>, on a port you choose.
      </p>

      <div class="app-list">
        {#each apps as app}
          <div class="app" class:open={openApp === app.name}>
            <button class="app-head" onclick={() => open(app)} aria-expanded={openApp === app.name}>
              <span class="text">
                <span class="name">{app.name}</span>
                <span class="detail">{app.description}</span>
              </span>
              <span class="port meta num">:{app.default_port}</span>
              <span class="chev"><Icon name="chevron" size={16} /></span>
            </button>

            {#if openApp === app.name}
              <div class="app-body">
                {#if statusError}
                  <p class="error">{statusError}</p>
                {:else if !status}
                  <p class="loading">Checking…</p>
                {:else if status.installed}
                  <p class="state"><span class="pill" class:ok={status.state === 'running'}>Installed · {status.state}</span></p>
                {:else}
                  <p class="state"><span class="pill">Not installed</span></p>
                {/if}

                {#if canAct && status && !status.installed}
                  <div class="controls">
                    <label class="field port-field" for="port-{app.name}">
                      <span class="label">Host port</span>
                      <input id="port-{app.name}" inputmode="numeric" bind:value={port} disabled={!!busy} />
                    </label>
                    <button class="btn primary" onclick={() => install(app)} disabled={!!busy || !port.trim()}>
                      {busy === 'install' ? 'Installing…' : 'Install'}
                    </button>
                  </div>
                  <p class="hint">
                    It binds {port || app.default_port} on this host to
                    {app.container_port} in the container. The check runs first and
                    says so if something already has that port.
                  </p>
                {/if}

                {#if result && result.status === 'failed'}
                  <div class="notice warn preflight">
                    {#if result.path}
                      <strong>Started, but not known to be running.</strong>
                    {:else}
                      <strong>Not installed — the check found something first.</strong>
                    {/if}
                    <ul>
                      {#each result.issues ?? [] as issue}<li>{issue}</li>{/each}
                    </ul>
                    {#if !result.path}<span>Change the port above and try again.</span>{/if}
                  </div>
                  {#if result.warning}<p class="partial">{result.warning}</p>{/if}
                {:else if result && result.status === 'installed'}
                  <p class="ok">Installed on port {result.port} · {result.path}</p>
                  {#if result.warning}<p class="partial">{result.warning}</p>{/if}
                {:else if result && result.status === 'uninstalled'}
                  <!-- data_preserved names the operation. warning says when
                       part of the data is somewhere the app directory is not. -->
                  <p class="ok">Stopped and removed. Its data is still on disk.</p>
                  {#if result.warning}<p class="partial">{result.warning}</p>{/if}
                {:else if result && result.status === 'purged'}
                  <!-- data_preserved is false on every purge: it names the
                       operation. What is actually left is in these two. -->
                  {#if result.kept_volumes?.length || result.unchecked_volumes?.length}
                    <div class="partial">
                      <strong>Removed, except:</strong>
                      <ul>
                        {#each result.kept_volumes ?? [] as v}<li>volume {v} (still exists)</li>{/each}
                        {#each result.unchecked_volumes ?? [] as v}<li>volume {v} (could not check whether it was removed)</li>{/each}
                      </ul>
                    </div>
                  {:else}
                    <p class="ok">Removed, with its data.</p>
                  {/if}
                {/if}

                {#if canAct && status && status.installed}
                  <div class="controls">
                    <button class="btn" onclick={() => uninstall(app)} disabled={!!busy}>
                      {busy === 'uninstall' ? 'Removing…' : 'Uninstall'}
                    </button>
                    <button
                      class="btn danger"
                      aria-label="Remove {app.name} and its data"
                      onclick={() => (purging = purging === app.name ? '' : app.name)}
                      disabled={!!busy}
                    >Remove with data…</button>
                  </div>
                  <p class="hint">
                    Uninstall stops it and leaves its data, so installing it again
                    finds it. Remove with data does not.
                  </p>
                {/if}

                {#if purging === app.name}
                  <ConfirmByName
                    name={app.name}
                    what="{app.name} and everything it has stored will be deleted."
                    busy={busy === 'purge'}
                    error={actionError}
                    onconfirm={() => purge(app)}
                    oncancel={() => {
                      purging = '';
                      actionError = '';
                    }}
                  />
                {/if}

                <!-- While the removal dialog is open its error is said inside
                     it; behind the scrim nobody would see it. -->
                {#if actionError && purging !== app.name}
                  <p class="error">{actionError}</p>
                {/if}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    </div>
  {/if}
</div>

<style>
  .lead {
    font-size: 14px;
    color: var(--text-2);
    margin-bottom: 8px;
  }

  .app + .app {
    border-top: 1px solid var(--line);
  }

  .app-head {
    display: flex;
    align-items: center;
    gap: 12px;
    width: calc(100% + 16px);
    margin: 0 -8px;
    min-height: 56px;
    padding: 10px 8px;
    border: 0;
    border-radius: var(--radius-s);
    background: none;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }

  .app-head:hover {
    background: var(--row-hover);
  }

  .text {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: baseline;
    gap: 2px 12px;
  }

  .name {
    flex: none;
  }

  .detail {
    min-width: 0;
    font-size: 14px;
    color: var(--text-3);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .port {
    flex: none;
  }

  .chev {
    display: inline-flex;
    color: var(--text-3);
    transition: transform 0.15s ease;
  }

  .open .chev {
    transform: rotate(90deg);
  }

  .app-body {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 10px;
    padding: 4px 0 18px;
  }

  .state {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 14px;
    color: var(--text-2);
  }

  .controls {
    display: flex;
    align-items: flex-end;
    flex-wrap: wrap;
    gap: 8px;
  }

  .port-field input {
    width: 7rem;
  }

  .preflight {
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .preflight ul,
  .partial ul {
    margin-left: 1.1rem;
  }

  .preflight span {
    font-size: 13px;
    color: var(--text-2);
  }

  .ok {
    font-size: 14px;
    color: var(--ok-text);
    overflow-wrap: anywhere;
  }

  .partial {
    font-size: 14px;
    color: var(--warn-text);
    overflow-wrap: anywhere;
  }

  @media (max-width: 600px) {
    .text {
      flex-direction: column;
      align-items: flex-start;
    }

    .detail {
      white-space: normal;
    }
  }
</style>
