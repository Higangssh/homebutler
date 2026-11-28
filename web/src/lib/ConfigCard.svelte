<script>
  import { onMount } from 'svelte';
  import { getConfig, saveAlerts, StaleConfigError } from './api.js';
  import ReadOnlyHint from './ReadOnlyHint.svelte';
  import NotifyCard from './NotifyCard.svelte';
  import WakeDevicesCard from './WakeDevicesCard.svelte';
  import ServersCard from './ServersCard.svelte';
  import ProxmoxSettingsCard from './ProxmoxSettingsCard.svelte';

  let data = $state(null);
  let error = $state('');

  // Editing state. Kept beside the loaded data rather than in it, so a failed
  // save leaves what the person typed on screen instead of reverting it.
  let draft = $state({ cpu: '', memory: '', disk: '' });
  let saving = $state(false);
  let saved = $state('');
  let saveError = $state('');
  let stale = $state(false);

  async function load() {
    try {
      data = await getConfig();
      draft = {
        cpu: String(data.alerts.cpu ?? ''),
        memory: String(data.alerts.memory ?? ''),
        disk: String(data.alerts.disk ?? ''),
      };
      error = '';
    } catch (err) {
      error = err.message;
    }
  }

  onMount(load);

  function changedThresholds() {
    const out = {};
    for (const key of ['cpu', 'memory', 'disk']) {
      const value = Number(draft[key]);
      if (draft[key] !== '' && Number.isFinite(value) && value !== data.alerts[key]) {
        out[key] = value;
      }
    }
    return out;
  }

  async function submitThresholds(event) {
    event.preventDefault();
    const changed = changedThresholds();
    if (Object.keys(changed).length === 0 || saving) return;

    saving = true;
    saveError = '';
    saved = '';
    stale = false;
    try {
      const result = await saveAlerts(data.revision, changed);
      data = { ...data, alerts: { ...data.alerts, ...changed }, revision: result.revision };
      saved = result.restart_needed?.length
        ? `Saved. ${result.restart_needed.join(' and ')} pick this up when they next start.`
        : 'Saved.';
    } catch (err) {
      if (err instanceof StaleConfigError) {
        // Not a failed request: the file moved on. Reloading is the answer,
        // and doing it silently would throw away what they typed.
        stale = true;
        saveError = err.message;
      } else {
        saveError = err.message;
      }
    } finally {
      saving = false;
    }
  }

  // A notify save rewrites the same file the thresholds form holds a revision
  // for, so the new revision has to reach this component. Only the notify half
  // is refreshed: reloading everything would throw away a threshold someone
  // was halfway through typing.
  async function notifySaved() {
    await refreshSection('notify');
  }

  async function wakeSaved() {
    await refreshSection('wake');
  }

  async function serversSaved() {
    await refreshSection('servers');
  }

  async function proxmoxSaved() {
    await refreshSection('proxmox');
  }

  // One section is refreshed at a time. Reloading everything would throw away
  // a threshold someone is halfway through typing on the same screen.
  async function refreshSection(name) {
    try {
      const fresh = await getConfig();
      data = { ...data, [name]: fresh[name], revision: fresh.revision ?? data.revision };
    } catch (err) {
      saveError = err.message;
    }
  }

  async function reload() {
    stale = false;
    saveError = '';
    saved = '';
    await load();
  }
</script>

<div class="config-view">
  {#if error}
    <div class="card wide">
      <p class="error">{error}</p>
    </div>
  {:else if !data}
    <div class="card wide">
      <p class="loading">Loading config…</p>
    </div>
  {:else}
    <div class="card wide config-path">
      <span class="path-label">Config file</span>
      <code class="path-value">{data.path}</code>
    </div>

    <div class="wide">
      <ServersCard
        servers={data.servers ?? []}
        revision={data.revision ?? ''}
        editable={data.editable}
        onsaved={serversSaved}
        onreload={reload}
      />
    </div>

    <!-- Alert Thresholds -->
    <div class="card section thresholds-card">
      <div class="card-header">
        <h2>Alert thresholds</h2>
      </div>

      {#if data.transport_warning}
        <p class="notice warn transport">{data.transport_warning}</p>
      {/if}

      {#if !data.editable}
        <div class="thresholds">
          <div class="threshold-item">
            <span class="label">CPU</span><span class="value num">{data.alerts.cpu}%</span>
          </div>
          <div class="threshold-item">
            <span class="label">Memory</span><span class="value num">{data.alerts.memory}%</span>
          </div>
          <div class="threshold-item">
            <span class="label">Disk</span><span class="value num">{data.alerts.disk}%</span>
          </div>
        </div>
        <ReadOnlyHint what="settings" />
      {:else}
        <form class="thresholds editable" onsubmit={submitThresholds}>
          <label class="field threshold-item">
            <span class="label">CPU</span>
            <span class="with-unit">
              <input type="number" min="1" max="100" step="0.5" bind:value={draft.cpu} />
              <span class="unit">%</span>
            </span>
          </label>
          <label class="field threshold-item">
            <span class="label">Memory</span>
            <span class="with-unit">
              <input type="number" min="1" max="100" step="0.5" bind:value={draft.memory} />
              <span class="unit">%</span>
            </span>
          </label>
          <label class="field threshold-item">
            <span class="label">Disk</span>
            <span class="with-unit">
              <input type="number" min="1" max="100" step="0.5" bind:value={draft.disk} />
              <span class="unit">%</span>
            </span>
          </label>
          <button class="btn primary" type="submit" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
        </form>

        {#if stale}
          <div class="notice warn stale">
            <p>{saveError}</p>
            <button class="btn" type="button" onclick={reload}>Reload</button>
          </div>
        {:else if saveError}
          <p class="error after">{saveError}</p>
        {:else if saved}
          <p class="saved after">{saved}</p>
        {/if}
      {/if}
    </div>

    <div class="proxmox-cell">
      <ProxmoxSettingsCard
        endpoints={data.proxmox ?? []}
        revision={data.revision ?? ''}
        editable={data.editable}
        onsaved={proxmoxSaved}
        onreload={reload}
      />
    </div>

    <div class="wide">
      <NotifyCard
        channels={data.notify ?? []}
        revision={data.revision ?? ''}
        editable={data.editable}
        onsaved={notifySaved}
        onreload={reload}
      />
    </div>

    <div class="wide">
      <WakeDevicesCard
        targets={data.wake ?? []}
        revision={data.revision ?? ''}
        editable={data.editable}
        onsaved={wakeSaved}
        onreload={reload}
      />
    </div>

    <p class="hint wide center">
      Edit via CLI: <code>homebutler init</code>
    </p>
  {/if}
</div>

<style>
  .config-view {
    display: grid;
    grid-template-columns: repeat(12, minmax(0, 1fr));
    gap: 16px;
    align-items: start;
  }

  .wide {
    grid-column: span 12;
    min-width: 0;
  }

  .thresholds-card {
    grid-column: span 5;
  }

  .proxmox-cell {
    grid-column: span 7;
    min-width: 0;
  }

  .config-path {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 4px 12px;
    padding-top: 18px;
    padding-bottom: 18px;
  }

  .path-label {
    font-size: 15px;
    font-weight: 700;
    white-space: nowrap;
  }

  .path-value {
    /* A path has no spaces to break at, so on a phone it set the width of the
       whole screen and every card below it scrolled sideways. */
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .transport {
    margin-bottom: 14px;
  }

  .thresholds {
    display: flex;
    flex-wrap: wrap;
    gap: 16px 32px;
  }

  .threshold-item {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .value {
    font-size: 24px;
    font-weight: 800;
    letter-spacing: -0.02em;
  }

  .thresholds.editable {
    align-items: flex-end;
    gap: 12px;
    /* Three inputs and a button do not fit across a phone. Without wrapping
       they did not shrink either: they made the whole page wider than the
       screen, and every card on it scrolled sideways. */
    flex-wrap: wrap;
  }

  .with-unit {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  input[type='number'] {
    width: 5.5rem;
  }

  .unit {
    font-size: 14px;
    color: var(--text-3);
  }

  .stale,
  .after {
    margin-top: 12px;
  }

  .center {
    text-align: center;
  }

  @media (max-width: 960px) {
    .thresholds-card,
    .proxmox-cell {
      grid-column: span 12;
    }

    .config-view {
      gap: 12px;
    }
  }

  @media (max-width: 480px) {
    /* flex-end lines the inputs up with the Save button while this is a row.
       Once it wraps, the button gets the full width rather than sitting at
       the end of a short line. */
    .thresholds.editable .btn {
      flex: 1 0 100%;
    }
  }
</style>
