<script>
  import { answered, failed, pending } from './board.svelte.js';
  import { onMount, onDestroy } from 'svelte';
  import { getStatus } from './api.js';

  let { server = '' } = $props();

  let data = $state(null);
  let error = $state('');
  let timer;

  async function refresh() {
    const target = server;
    try {
      data = await getStatus(target);
      error = '';
      if (target === server) answered('status', target);
    } catch (err) {
      if (target !== server) return;
      error = err.message;
      failed('status', err.message, target);
    }
  }

  $effect(() => {
    server;
    pending('status', server);
    data = null;
    refresh();
    clearInterval(timer);
    timer = setInterval(refresh, 5000);
  });

  onDestroy(() => clearInterval(timer));

  // The same 70 and 90 the card has always coloured at. Below 70 a bar is
  // a level, not a verdict, so it is drawn in the accent rather than green.
  function level(pct) {
    if (pct >= 90) return 'bad';
    if (pct >= 70) return 'warn';
    return '';
  }

  const meters = $derived(
    data
      ? [
          { label: 'CPU', pct: data.cpu.usage_percent, of: `${data.cpu.cores} cores` },
          { label: 'Memory', pct: data.memory.usage_percent, of: `${data.memory.used_gb} of ${data.memory.total_gb} GB` },
          ...(data.disks || []).map((d) => ({ label: `Disk ${d.mount}`, pct: d.usage_percent, of: `${d.used_gb} of ${d.total_gb} GB` })),
        ]
      : []
  );
</script>

<div class="card">
  <div class="card-header">
    <h2>System status</h2>
    {#if data}
      <span class="sub">{data.os}/{data.arch} · up {data.uptime}</span>
    {/if}
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if !data}
    <p class="loading">Loading…</p>
  {:else}
    <div class="meters">
      {#each meters as m}
        <div class="meter">
          <div class="label-row">{m.label}</div>
          <div class="big num {level(m.pct)}">{m.pct}<small>%</small></div>
          <div class="meta num">{m.of}</div>
          <div class="bar" role="presentation"><i class={level(m.pct)} style="width:{Math.min(m.pct, 100)}%"></i></div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<style>
  .meters {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: 20px 24px;
  }

  .label-row {
    font-size: 14px;
    font-weight: 600;
    color: var(--text-3);
  }

  .big {
    margin-top: 2px;
    font-size: 28px;
    font-weight: 800;
    line-height: 1.2;
    letter-spacing: -0.02em;
  }

  .big small {
    margin-left: 2px;
    font-size: 15px;
    font-weight: 600;
    color: var(--text-3);
  }

  .big.warn {
    color: var(--warn-text);
  }

  .big.bad {
    color: var(--bad-text);
  }

  .bar {
    margin-top: 8px;
  }
</style>
