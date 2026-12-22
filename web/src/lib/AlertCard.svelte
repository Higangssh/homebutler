<script>
  import { onMount, onDestroy } from 'svelte';
  import { getAlerts } from './api.js';
  import { pct } from './attention.js';
  import { answered, board, failed, pending } from './board.svelte.js';

  let { server = '' } = $props();

  let alerts = $state(null);
  let error = $state('');
  let timer;

  async function refresh() {
    const target = server;
    try {
      const answer = await getAlerts(target);
      if (target !== server) return;
      alerts = answer;
      error = '';
      board.alerts = answer;
      board.alertsServer = target;
      answered('alerts', target);
    } catch (err) {
      if (target !== server) return;
      error = err.message;
      board.alerts = undefined;
      board.alertsServer = target;
      failed('alerts', err.message, target);
    }
  }

  $effect(() => {
    server;
    alerts = null;
    board.alerts = undefined;
    pending('alerts', server);
    refresh();
    clearInterval(timer);
    timer = setInterval(refresh, 5000);
  });

  onDestroy(() => clearInterval(timer));

  function tone(status) {
    if (status === 'critical') return 'bad';
    if (status === 'warning') return 'warn';
    return 'ok';
  }

  function statusLabel(status) {
    if (status === 'critical') return 'Critical';
    if (status === 'warning') return 'Warning';
    return 'OK';
  }

  const readings = $derived(
    alerts
      ? [
          { label: 'CPU', ...alerts.cpu },
          { label: 'Memory', ...alerts.memory },
          ...(alerts.disks || []).map((d) => ({ label: `Disk ${d.mount}`, ...d })),
        ]
      : []
  );
</script>

<div class="card">
  <div class="card-header">
    <h2>Alerts</h2>
    {#if alerts}<span class="sub">against the thresholds in Settings</span>{/if}
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if !alerts}
    <p class="loading">Loading…</p>
  {:else}
    <div class="list">
      {#each readings as r}
        <div class="reading">
          <div class="head">
            <span class="what">{r.label}</span>
            <span class="pill {tone(r.status)}">{statusLabel(r.status)}</span>
          </div>
          <div class="bar"><i class={tone(r.status)} style="width:{Math.min(r.current / r.threshold * 100, 100)}%"></i></div>
          <span class="meta num">{pct(r.current)}% of the {pct(r.threshold)}% threshold</span>
        </div>
      {/each}
    </div>
  {/if}
</div>

<style>
  .reading {
    padding: 10px 0;
  }

  .reading:first-child {
    padding-top: 0;
  }

  .reading + .reading {
    border-top: 1px solid var(--line);
  }

  .head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin-bottom: 8px;
  }

  .what {
    font-size: 15px;
    font-weight: 600;
  }

  .bar {
    height: 6px;
    margin-bottom: 6px;
  }
</style>
