<script>
  import { onMount } from 'svelte';
  import {
    getProxmoxEndpoints,
    getProxmoxStatus,
    startGuest,
    rebootGuest,
    shutdownGuest,
  } from './api.js';
  import ConfirmShutdown from './ConfirmShutdown.svelte';
  import RowMenu from './RowMenu.svelte';
  import { answered, board, failed as sourceFailed } from './board.svelte.js';

  let { canAct = false } = $props();

  let endpoints = $state(null);
  let selectedEndpoint = $state('');
  let data = $state(null);
  let error = $state('');
  let loading = $state(false);
  let now = $state(Date.now());

  onMount(async () => {
    try {
      endpoints = await getProxmoxEndpoints();
      selectedEndpoint = endpoints[0]?.name || '';
    } catch (err) {
      endpoints = [];
      error = err.message;
      // Not knowing which endpoints there are is not the same as having none.
      sourceFailed('proxmox', err.message);
      return;
    }
    if (!endpoints.length) {
      board.proxmox = { configured: false };
      answered('proxmox');
      return;
    }
    // The summary counts every endpoint, not only the one this card shows,
    // so each of the others is read once here. The shown one is read by
    // refresh() below.
    board.proxmox = { configured: true, endpoints: {} };
    for (const endpoint of endpoints) {
      if (endpoint.name === selectedEndpoint) continue;
      getProxmoxStatus(endpoint.name).then(
        (result) => record(endpoint.name, { data: result }),
        (err) => record(endpoint.name, { error: err.message })
      );
    }
  });

  function record(name, answer) {
    if (!board.proxmox?.configured) return;
    board.proxmox.endpoints[name] = answer;
    if (endpoints?.every((e) => e.name in board.proxmox.endpoints)) answered('proxmox');
  }

  onMount(() => {
    const timer = setInterval(() => now = Date.now(), 30_000);
    return () => clearInterval(timer);
  });

  $effect(() => {
    const endpoint = selectedEndpoint;
    if (endpoint) refresh(endpoint);
  });

  async function refresh(endpoint) {
    loading = true;
    data = null;
    if (selectedEndpoint === endpoint) error = '';
    try {
      const result = await getProxmoxStatus(endpoint);
      record(endpoint, { data: result });
      if (selectedEndpoint === endpoint) {
        data = result;
        error = '';
      }
    } catch (err) {
      record(endpoint, { error: err.message });
      if (selectedEndpoint === endpoint) error = err.message;
    } finally {
      if (selectedEndpoint === endpoint) loading = false;
    }
  }

  function failed(collector) {
    return data?.failed_collectors?.includes(collector);
  }

  // The guest an action is running against, and the one whose shutdown is
  // waiting to be confirmed. Keyed by vmid and node together: the same vmid
  // can exist on two nodes of a cluster, which is also why the action itself
  // sends both rather than letting the server guess.
  let acting = $state('');
  let confirming = $state('');
  let actionError = $state('');

  const key = guest => `${guest.node}/${guest.vmid}`;

  let heading;

  async function act(guest, run) {
    if (acting) return;
    acting = key(guest);
    actionError = '';
    try {
      await run(guest, selectedEndpoint);
      const shutDown = confirming === key(guest);
      confirming = '';
      // The table is read again and the guest's row with it, so the ⋯ that
      // opened the dialog is gone. The card heading is where focus goes.
      if (shutDown) queueMicrotask(() => heading?.focus());
      // Proxmox answers with a task id and does the work afterwards, so the
      // list is refreshed rather than edited: whatever it says next is what
      // actually happened.
      await refresh(selectedEndpoint);
    } catch (err) {
      actionError = `${guest.name || guest.vmid}: ${err.message}`;
    } finally {
      acting = '';
    }
  }

  function formatTimestamp(value) {
    return value ? new Date(value).toISOString().replace('T', ' ').replace(/\.\d{3}Z$/, ' UTC') : '';
  }

  function formatAge(value) {
    const seconds = Math.max(0, Math.floor((now - new Date(value).getTime()) / 1000));
    if (seconds < 60) return `${seconds} seconds ago`;
    const minutes = Math.floor(seconds / 60);
    if (minutes < 60) return `${minutes} minute${minutes === 1 ? '' : 's'} ago`;
    const hours = Math.floor(minutes / 60);
    if (hours < 24) return `${hours} hour${hours === 1 ? '' : 's'} ago`;
    const days = Math.floor(hours / 24);
    return `${days} day${days === 1 ? '' : 's'} ago`;
  }

  function failureLabel(value) {
    return {
      tls: 'TLS verification failed',
      authentication: 'Authentication failed',
      authorization: 'Authorization/ACL failure',
      configuration: 'Configuration failed',
      response: 'Unexpected endpoint response',
      transport: 'Transport failure',
    }[value] || '';
  }

  function failedCollectors() {
    const collectors = data?.status === 'stale'
      ? data.refresh_failed_collectors
      : data?.failed_collectors;
    return collectors?.join(', ') || '';
  }

  function failureDetails() {
    const collectors = data?.status === 'stale'
      ? data.refresh_failed_collectors
      : data?.failed_collectors;
    const classes = data?.status === 'stale'
      ? data.refresh_failure_classes
      : data?.failure_classes;
    return collectors?.map((collector) => {
      const reason = failureLabel(classes ? classes[collector] : data.failure_class);
      return reason ? `${collector}: ${reason}` : collector;
    }).join(', ') || '';
  }

  function clusterSummary(entries = []) {
    const summary = { name: 'standalone', quorum: 'n/a', online: 0, total: 0 };
    for (const entry of entries) {
      if (entry.type === 'cluster') {
        summary.name = entry.name || summary.name;
        if (entry.quorate !== undefined) summary.quorum = entry.quorate ? 'yes' : 'no';
      } else if (entry.type === 'node') {
        summary.total++;
        if (entry.online) summary.online++;
      }
    }
    return summary;
  }

  function formatPercent(value) {
    return value == null ? '—' : `${(value * 100).toFixed(1)}%`;
  }

  function formatBytes(value) {
    if (value == null) return '—';
    const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
    let size = value;
    let unit = 0;
    while (size >= 1024 && unit < units.length - 1) {
      size /= 1024;
      unit++;
    }
    return `${size.toFixed(unit < 3 ? 0 : 1)} ${units[unit]}`;
  }

  function formatUptime(seconds) {
    if (seconds == null) return '—';
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor((seconds % 86400) / 3600);
    return days ? `${days}d ${hours}h` : `${hours}h`;
  }

  // A stopped guest is grey, the same as a stopped container: off is not
  // broken. An offline node is red, because a node is meant to be up.
  function statusClass(status) {
    if (['online', 'running', 'available'].includes(status)) return 'ok';
    if (status === 'offline') return 'bad';
    return '';
  }

  const confirmingGuest = $derived(
    confirming ? data?.resources?.guests?.find((g) => key(g) === confirming) : null
  );
</script>

<section class="card">
  <div class="card-header">
    <h2 bind:this={heading} tabindex="-1">Proxmox VE</h2>
    {#if endpoints?.length === 1}
      <span class="sub">{endpoints[0].name}</span>
    {:else if endpoints?.length > 1}
      <label class="end picker">
        <span class="meta">Endpoint</span>
        <select id="proxmox-endpoint" bind:value={selectedEndpoint}>
          {#each endpoints as endpoint}
            <option value={endpoint.name}>{endpoint.name}</option>
          {/each}
        </select>
      </label>
    {/if}
  </div>

  {#if error}
    <p class="error" role="alert">{error}</p>
  {:else if endpoints === null || loading}
    <p class="loading">Loading…</p>
  {:else if endpoints.length === 0}
    <p class="muted" role="status">Proxmox is not configured</p>
  {:else if !data}
    <p class="loading">Loading…</p>
  {:else}
    <p class:unavailable={data.status !== 'current'} class="freshness" role="status">
      {#if data.status === 'current'}
        Current · Updated <time datetime={data.updated_at} title={formatTimestamp(data.updated_at)}>{formatAge(data.updated_at)}</time>
      {:else if data.status === 'partially_readable'}
        Partially readable · Updated <time datetime={data.updated_at} title={formatTimestamp(data.updated_at)}>{formatAge(data.updated_at)}</time>
      {:else if data.status === 'stale'}
        Stale · Last successful update <time datetime={data.updated_at} title={formatTimestamp(data.updated_at)}>{formatAge(data.updated_at)}</time>
      {:else}
        Unavailable
      {/if}
      {#if failureDetails()} · Failed collectors: {failureDetails()}{/if}
      {#if !failedCollectors() && failureLabel(data.failure_class)} · {failureLabel(data.failure_class)}{/if}
      {#if data.message} · {data.message}{/if}
    </p>

    {#if data.status !== 'unavailable'}
    <div class="section">
      <h3>Cluster</h3>
      {#if failed('cluster')}
        <p class="unavailable">Cluster status unavailable</p>
      {:else}
        {@const cluster = clusterSummary(data.cluster)}
        <div class="summary">
          <span class="cluster-name">{cluster.name}</span>
          <span>Quorum: {cluster.quorum}</span>
          <span>Nodes: {cluster.online}/{cluster.total} online</span>
        </div>
      {/if}
    </div>

    <div class="section">
      <h3>Nodes</h3>
      {#if failed('resources')}
        <p class="unavailable">Node inventory unavailable</p>
      {:else if !data.resources?.nodes?.length}
        <p class="muted">No nodes found</p>
      {:else}
        <div class="table-wrap">
          <table class="list">
            <thead><tr><th>Name</th><th>Status</th><th>CPU</th><th>Memory</th><th>Uptime</th></tr></thead>
            <tbody>
              {#each data.resources.nodes as node}
                <tr>
                  <td class="strong">{node.name}</td>
                  <td><span class="pill {statusClass(node.status)}">{node.status}</span></td>
                  <td class="num">{formatPercent(node.cpu)}</td>
                  <td class="num">{formatBytes(node.mem)} / {formatBytes(node.max_mem)}</td>
                  <td class="num">{formatUptime(node.uptime)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>

    <div class="section">
      <h3>Guests</h3>
      {#if failed('resources')}
        <p class="unavailable">Guest inventory unavailable</p>
      {:else if !data.resources?.guests?.length}
        <p class="muted">No guests found</p>
      {:else}
        <div class="table-wrap">
          <table class="list">
            <thead><tr><th>VMID</th><th>Name</th><th>Type</th><th>Node</th><th>Status</th>{#if canAct}<th><span class="visually-hidden">Actions</span></th>{/if}</tr></thead>
            <tbody>
              {#each data.resources.guests as guest (key(guest))}
                <tr>
                  <td class="num">{guest.vmid}</td>
                  <td class="strong">{guest.name || '—'}</td>
                  <td>{guest.type.toUpperCase()}</td>
                  <td>{guest.node}</td>
                  <td><span class="pill {statusClass(guest.status)}">{guest.status}</span></td>
                  {#if canAct}
                    <td class="guest-actions">
                      {#if guest.template}
                        <span class="muted">template</span>
                      {:else if guest.status === 'running'}
                        <RowMenu
                          label="Actions for {guest.name || guest.vmid}"
                          identity={key(guest)}
                          items={[
                            { label: 'Reboot', ariaLabel: `Reboot ${guest.name || guest.vmid}`, disabled: !!acting, onselect: () => act(guest, rebootGuest) },
                            { label: 'Shut down…', ariaLabel: `Shut down ${guest.name || guest.vmid}`, danger: true, disabled: !!acting, onselect: () => (confirming = key(guest)) },
                          ]}
                        />
                      {:else if guest.status === 'stopped'}
                        <button
                          type="button"
                          class="btn"
                          aria-label="Start {guest.name || guest.vmid}"
                          disabled={!!acting}
                          onclick={() => act(guest, startGuest)}
                        >Start</button>
                      {/if}
                    </td>
                  {/if}
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        {#if confirmingGuest}
          <ConfirmShutdown
            name={confirmingGuest.name || String(confirmingGuest.vmid)}
            vmid={confirmingGuest.vmid}
            busy={acting === key(confirmingGuest)}
            error={actionError}
            onconfirm={() => act(confirmingGuest, shutdownGuest)}
            oncancel={() => {
              confirming = '';
              actionError = '';
            }}
          />
        {/if}
        {#if actionError && !confirmingGuest}
          <p class="unavailable">{actionError}</p>
        {/if}
      {/if}
    </div>

    <div class="section">
      <h3>Storage</h3>
      {#if failed('resources')}
        <p class="unavailable">Storage inventory unavailable</p>
      {:else if !data.resources?.storage?.length}
        <p class="muted">No storage found</p>
      {:else}
        <div class="table-wrap">
          <table class="list">
            <thead><tr><th>Name</th><th>Node</th><th>Status</th><th>Used</th></tr></thead>
            <tbody>
              {#each data.resources.storage as store}
                <tr>
                  <td class="strong">{store.name}</td>
                  <td>{store.node || '—'}</td>
                  <td>{#if store.status}<span class="pill {statusClass(store.status)}">{store.status}</span>{:else}—{/if}</td>
                  <td class="num">{formatBytes(store.used)} / {formatBytes(store.total)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>

    {#if data.warnings?.length}
      <div class="notice warn warnings" role="status">
        <strong>Warnings</strong>
        <ul>
          {#each data.warnings as warning}<li>{warning}</li>{/each}
        </ul>
      </div>
    {/if}
    {/if}
  {/if}
</section>

<style>
  .picker {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .picker select {
    min-height: 36px;
    padding: 6px 10px;
    font-size: 14px;
  }

  .freshness {
    font-size: 14px;
    color: var(--text-3);
  }

  .unavailable {
    font-size: 14px;
    color: var(--warn-text);
  }

  .section {
    margin-top: 20px;
  }

  h3 {
    font-size: 15px;
    font-weight: 700;
    margin-bottom: 8px;
  }

  .summary {
    display: flex;
    flex-wrap: wrap;
    gap: 6px 16px;
    font-size: 14px;
    color: var(--text-2);
  }

  .cluster-name,
  .strong {
    font-weight: 600;
    color: var(--text);
  }

  h2:focus {
    outline: none;
  }

  h2:focus-visible {
    outline: 2px solid var(--focus);
    outline-offset: 2px;
  }

  .guest-actions {
    text-align: right;
    width: 1%;
  }

  .guest-actions .btn {
    min-height: 32px;
    padding: 6px 12px;
  }

  .warnings {
    margin-top: 16px;
    flex-direction: column;
    align-items: flex-start;
  }

  .warnings ul {
    margin-left: 1.25rem;
  }

  .visually-hidden {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }
</style>
