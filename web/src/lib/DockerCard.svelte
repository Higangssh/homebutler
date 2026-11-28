<script>
  import { onDestroy } from 'svelte';
  import { getDocker, restartContainer, stopContainer } from './api.js';
  import ConfirmStop from './ConfirmStop.svelte';
  import RowMenu from './RowMenu.svelte';
  import { answered, board, failed, pending } from './board.svelte.js';

  let { server = '', canAct = false } = $props();

  let containers = $state([]);
  let available = $state(true);
  let error = $state('');
  let timer;
  let heading;

  // The container an action is running against, and the one whose stop is
  // waiting to be confirmed. Names, not indexes: the list refreshes every five
  // seconds and an index points at a different container afterwards.
  let acting = $state('');
  let doing = $state('');
  let confirming = $state('');
  let actionError = $state('');

  async function act(name, run, label) {
    if (acting) return;
    acting = name;
    doing = label;
    actionError = '';
    try {
      await run(name, server);
      const stopped = confirming === name;
      confirming = '';
      // Docker reports the new state a moment after it accepts the command, so
      // the refresh that matters is the next scheduled one, not this one.
      await refresh();
      // A stopped container loses its ⋯ button, and focus with it. The card
      // heading is where a keyboard user picks up again.
      if (stopped && !heading?.closest('.card')?.contains(document.activeElement)) heading?.focus();
    } catch (err) {
      actionError = `${name}: ${err.message}`;
    } finally {
      acting = '';
      doing = '';
    }
  }

  async function refresh() {
    const target = server;
    try {
      const data = await getDocker(target);
      if (target !== server) return;
      available = data.available ?? true;
      containers = data.containers ?? [];
      error = '';
      board.docker = { available, containers };
      board.dockerServer = target;
      answered('docker', target);
    } catch (err) {
      if (target !== server) return;
      error = err.message;
      board.docker = undefined;
      failed('docker', err.message, target);
    }
  }

  $effect(() => {
    server;
    pending('docker', server);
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
    <h2 bind:this={heading} tabindex="-1">Docker containers</h2>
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
      <!-- Keyed by name, so a row — and the ⋯ menu open on it — stays with
           its container when the list refreshes and something is added above
           it. Unkeyed, an open menu for nginx became the next container's. -->
      {#each containers as c (c.id ?? c.name)}
        <div class="row container-row">
          <span class="dot {tone(c.state)}" aria-hidden="true"></span>
          <div class="grow">
            <div class="name">{c.name}</div>
            <div class="meta detail">{c.image}</div>
          </div>
          {#if acting === c.name}
            <span class="meta status busy" role="status">{doing}</span>
          {:else}
            <span class="meta status">{c.status}</span>
          {/if}
          {#if canAct && c.state === 'running'}
            <RowMenu
              label="Actions for {c.name}"
              identity={c.name}
              items={[
                { label: 'Restart', ariaLabel: `Restart ${c.name}`, disabled: !!acting, onselect: () => act(c.name, restartContainer, 'Restarting…') },
                { label: 'Stop…', ariaLabel: `Stop ${c.name}`, danger: true, disabled: !!acting, onselect: () => (confirming = c.name) },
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
      error={actionError}
      onconfirm={() => act(confirming, stopContainer, 'Stopping…')}
      oncancel={() => {
        confirming = '';
        actionError = '';
      }}
    />
  {/if}

  <!-- While the stop dialog is open its error is said inside it: behind the
       scrim, nobody would see it. -->
  {#if actionError && !confirming}
    <p class="error action-error" role="alert">{actionError}</p>
  {/if}
</div>

<style>
  h2:focus {
    outline: none;
  }

  h2:focus-visible {
    outline: 2px solid var(--focus);
    outline-offset: 2px;
  }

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

  .busy {
    color: var(--text-2);
    font-weight: 600;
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
