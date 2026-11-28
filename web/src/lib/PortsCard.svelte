<script>
  import { answered, failed, pending } from './board.svelte.js';
  import { onMount, onDestroy } from 'svelte';
  import { getPorts } from './api.js';

  let { server = '' } = $props();

  let ports = $state([]);
  let error = $state('');
  let timer;

  async function refresh() {
    const target = server;
    try {
      // /api/ports answers {"ports": [...]}, for this machine and for a
      // named server alike.
      const result = await getPorts(target);
      ports = result.ports ?? [];
      error = '';
      if (target === server) answered('ports', target);
    } catch (err) {
      if (target !== server) return;
      error = err.message;
      failed('ports', err.message, target);
    }
  }

  $effect(() => {
    server;
    pending('ports', server);
    ports = [];
    refresh();
    clearInterval(timer);
    timer = setInterval(refresh, 10000);
  });

  onDestroy(() => clearInterval(timer));

  // The two addresses everybody means the same thing by, said in words. Any
  // other address is shown as it is.
  function reach(address) {
    if (['0.0.0.0', '::', '*', '[::]'].includes(address)) return 'all interfaces';
    if (['127.0.0.1', '::1', '[::1]', 'localhost'].includes(address)) return 'this machine only';
    return address;
  }
</script>

<div class="card">
  <div class="card-header">
    <h2>Network ports</h2>
    {#if ports.length > 0}
      <span class="sub">{ports.length} open</span>
    {/if}
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if ports.length === 0}
    <p class="empty">No open ports detected</p>
  {:else}
    <div class="list">
      {#each ports as p}
        <div class="row port-row">
          <span class="port num">:{p.port}</span>
          <span class="grow meta" title={p.address}>{reach(p.address)}</span>
          <span class="proc">{p.process || '—'}</span>
        </div>
      {/each}
    </div>
  {/if}
</div>

<style>
  .port-row {
    min-height: 0;
    padding: 11px 0;
  }

  .port {
    min-width: 56px;
    font-size: 15px;
    font-weight: 700;
  }

  .proc {
    font-size: 15px;
    font-weight: 600;
    text-align: right;
    overflow-wrap: anywhere;
  }
</style>
