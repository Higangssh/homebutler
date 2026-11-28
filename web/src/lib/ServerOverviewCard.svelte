<script>
  import { onMount, onDestroy } from 'svelte';
  import { getOverview } from './api.js';
  import { answered, board, failed } from './board.svelte.js';

  let servers = $state([]);
  let collectedAt = $state('');
  let error = $state('');
  let timer;

  // One request. The previous version asked for the server list and then
  // fetched each server's status in sequence, so ten machines meant ten SSH
  // round trips in series and one slow host stalled every machine behind it.
  async function refresh() {
    try {
      const overview = await getOverview();
      servers = overview.servers;
      collectedAt = overview.collected_at;
      error = '';
      board.overview = overview;
      answered('overview');
    } catch (err) {
      error = err.message;
      // The servers it last listed are not this answer. Leaving them would
      // list them again beside the item that says the list could not be read.
      board.overview = undefined;
      failed('overview', err.message);
    }
  }

  onMount(() => {
    refresh();
    timer = setInterval(refresh, 15000);
  });

  onDestroy(() => clearInterval(timer));

  function tone(server) {
    if (server.status === 'current') return 'ok';
    if (server.status === 'stale') return 'warn';
    return 'bad';
  }

  const answering = $derived(servers.filter((s) => s.status === 'current').length);

  function age(iso) {
    const seconds = Math.round((Date.now() - new Date(iso).getTime()) / 1000);
    if (seconds < 90) return `${seconds}s ago`;
    const minutes = Math.round(seconds / 60);
    if (minutes < 90) return `${minutes}m ago`;
    return `${Math.round(minutes / 60)}h ago`;
  }
</script>

<div class="card">
  <div class="card-header">
    <h2>Server overview</h2>
    {#if servers.length > 0}
      <span class="sub">{answering} of {servers.length} answering</span>
    {/if}
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if servers.length === 0}
    <p class="loading">Loading…</p>
  {:else}
    <div class="list">
      {#each servers as srv}
        <div class="row server-item">
          <span class="dot {tone(srv)}" aria-hidden="true"></span>
          <div class="grow">
            <div class="line">
              <span class="name">{srv.name}</span>
              <span class="meta host">{srv.local ? 'local' : srv.host}</span>
            </div>

            {#if srv.system}
              <div class="meta num metrics">
                CPU {srv.system.cpu?.usage_percent?.toFixed(0) ?? '—'}% · MEM {srv.system.memory?.usage_percent?.toFixed(0) ?? '—'}% · up {srv.system.uptime ?? '—'}
              </div>
              {#if srv.status === 'stale'}
                <!-- The reading is worth showing and so is its age: a number with
                     no timestamp is what makes stale data look healthy. -->
                <div class="why" title={srv.message}>
                  last answered {age(srv.updated_at)} · {srv.failure_class}
                </div>
              {/if}
            {:else}
              <div class="why">
                <span class="pill bad">{srv.failure_class || 'unavailable'}</span>
                {#if srv.message}<span>{srv.message}</span>{/if}
              </div>
              {#if srv.failure_class === 'host_key'}
                <!-- A server added from the settings screen stops here the first
                     time, by design: homebutler will not send a password to a
                     host it has not been told to trust. The fingerprint has to be
                     checked somewhere other than this page for checking it to
                     mean anything, so this says where to go rather than offering
                     a button that would trust whatever answered. -->
                <div class="why action">
                  Run <code>homebutler trust {srv.name}</code> where homebutler is installed, after checking the
                  host key's fingerprint against the machine itself.
                </div>
              {/if}
            {/if}
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<style>
  .server-item {
    align-items: flex-start;
  }

  .dot {
    margin-top: 7px;
  }

  .line {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 2px 10px;
  }

  .host {
    margin-left: auto;
  }

  .metrics {
    margin-top: 2px;
  }

  .why {
    margin-top: 6px;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 4px 8px;
    font-size: 13px;
    line-height: 1.5;
    color: var(--text-2);
  }

  .why.action {
    display: block;
  }
</style>
