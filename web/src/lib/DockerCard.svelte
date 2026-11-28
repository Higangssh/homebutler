<script>
  import { onDestroy } from 'svelte';
  import { getDocker, restartContainer, stopContainer } from './api.js';
  import ConfirmStop from './ConfirmStop.svelte';
  import RowMenu from './RowMenu.svelte';
  import { board } from './board.svelte.js';

  let { server = '', canAct = false } = $props();

  let containers = $state([]);
  let available = $state(true);
  let message = $state('');
  let error = $state('');
  let timer;

  // The container an action is running against, and the one whose stop is
  // waiting to be confirmed. Names, not indexes: the list refreshes every five
  // seconds and an index points at a different container afterwards.
  let acting = $state('');
  let confirming = $state('');
  let actionError = $state('');

  async function act(name, run) {
    if (acting) return;
    acting = name;
    actionError = '';
    try {
      await run(name, server);
      confirming = '';
      // Docker reports the new state a moment after it accepts the command, so
      // the refresh that matters is the next scheduled one, not this one.
      await refresh();
    } catch (err) {
      actionError = `${name}: ${err.message}`;
    } finally {
      acting = '';
    }
  }

  async function refresh() {
    try {
      const data = await getDocker(server);
      available = data.available ?? true;
      message = data.message ?? '';
      containers = data.containers ?? [];
      error = '';
      board.docker = { available, containers };
      board.dockerServer = server;
    } catch (err) {
      error = err.message;
    }
  }

  $effect(() => {
    server;
    containers = [];
    confirming = '';
    actionError = '';
    refresh();
    clearInterval(timer);
    timer = setInterval(refresh, 5000);
  });

  onDestroy(() => clearInterval(timer));

  // A stopped container is grey, not red. The dashboard cannot tell one that
  // somebody stopped on purpose from one that died, and the Report tab is
  // where that is judged — against a snapshot. Paused and restarting are in
  // between, and say so.
  function tone(state) {
    if (state === 'running') return 'ok';
    if (state === 'exited' || state === 'created' || state === 'dead') return '';
    return 'warn';
  }

  const running = $derived(containers.filter((c) => c.state === 'running').length);
</script>

<div class="card">
  <div class="card-header">
    <h2>Docker containers</h2>
    {#if containers.length > 0}
      <span class="sub">{running} of {containers.length} running</span>
    {/if}
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if !available}
    <p class="empty">Docker is not available</p>
  {:else if containers.length === 0}
    <p class="empty">No containers running</p>
  {:else}
    <div class="list">
      {#each containers as c}
        <div class="row container-row">
          <span class="dot {tone(c.state)}" aria-hidden="true"></span>
          <div class="grow">
            <div class="name">{c.name}</div>
            <div class="meta detail">{c.image}</div>
          </div>
          <span class="meta status">{c.status}</span>
          {#if canAct && c.state === 'running'}
            <RowMenu
              label="Actions for {c.name}"
              disabled={!!acting}
              items={[
                { label: acting === c.name && confirming !== c.name ? 'Restarting…' : 'Restart', ariaLabel: `Restart ${c.name}`, onselect: () => act(c.name, restartContainer) },
                { label: 'Stop…', ariaLabel: `Stop ${c.name}`, danger: true, onselect: () => (confirming = c.name) },
              ]}
            />
          {/if}
        </div>
      {/each}
    </div>
  {/if}

  {#if confirming}
    <ConfirmStop
      name={confirming}
      busy={acting === confirming}
      onconfirm={() => act(confirming, stopContainer)}
      oncancel={() => (confirming = '')}
    />
  {/if}

  {#if actionError}
    <p class="error action-error">{actionError}</p>
  {/if}
</div>

<style>
  .name,
  .detail {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .status {
    flex: none;
    text-align: right;
  }

  .action-error {
    margin-top: 8px;
  }

  @media (max-width: 480px) {
    .status {
      max-width: 34%;
      white-space: normal;
    }
  }
</style>
