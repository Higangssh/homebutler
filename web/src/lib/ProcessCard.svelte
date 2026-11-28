<script>
  import { answered, failed, pending } from './board.svelte.js';
  import { onMount, onDestroy } from 'svelte';
  import { getProcesses } from './api.js';

  let { server = '' } = $props();

  let processes = $state([]);
  let error = $state('');
  let timer;

  async function refresh() {
    const target = server;
    try {
      processes = await getProcesses(target);
      error = '';
      if (target === server) answered('processes', target);
    } catch (err) {
      if (target !== server) return;
      error = err.message;
      failed('processes', err.message, target);
    }
  }

  $effect(() => {
    server;
    pending('processes', server);
    processes = [];
    refresh();
    clearInterval(timer);
    timer = setInterval(refresh, 5000);
  });

  onDestroy(() => clearInterval(timer));
</script>

<div class="card">
  <div class="card-header">
    <h2>Top processes</h2>
    <span class="sub">by CPU</span>
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if processes.length === 0}
    <p class="loading">Loading…</p>
  {:else}
    <div class="table-wrap">
      <table class="list">
        <thead>
          <tr>
            <th>Process</th>
            <th class="r">PID</th>
            <th class="r">CPU</th>
            <th class="r">MEM</th>
          </tr>
        </thead>
        <tbody>
          {#each processes as p}
            <tr>
              <td class="pname">{p.name}</td>
              <td class="r num meta">{p.pid}</td>
              <td class="r num strong">{p.cpu.toFixed(1)}%</td>
              <td class="r num">{p.mem.toFixed(1)}%</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>

<style>
  .r {
    text-align: right;
  }

  .pname {
    max-width: 10rem;
    overflow: hidden;
    text-overflow: ellipsis;
    font-weight: 600;
  }

  .strong {
    font-weight: 700;
  }

  td.meta {
    font-size: 13px;
  }
</style>
