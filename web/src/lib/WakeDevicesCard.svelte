<script>
  import { saveWake, StaleConfigError } from './api.js';
  import ReadOnlyHint from './ReadOnlyHint.svelte';

  // Same arrangement as the channels above: the revision is shared with every
  // other form on this screen, so a save hands the new one back rather than
  // keeping a copy that the next save would be refused for.
  let { targets = [], revision = '', editable = false, onsaved, onreload, ondirty } = $props();

  // Only what has been typed is kept, and the input falls back to what the
  // file holds. Seeding a box per target would mean having one ready for a
  // target that is not on screen yet — and a device added here appears in the
  // list on the very next render, which is where the seeded version broke.
  let edits = $state({});

  function shown(target, field) {
    return edits[target.name]?.[field] ?? target[field] ?? '';
  }

  function typed(name, field, value) {
    edits[name] = { ...(edits[name] ?? {}), [field]: value };
  }

  function changed(target) {
    const pending = edits[target.name];
    if (!pending) return false;
    return Object.entries(pending).some(([field, value]) => value !== (target[field] ?? ''));
  }

  let added = $state({ name: '', mac: '', broadcast: '' });
  let adding = $state(false);
  let confirmRemove = $state('');
  let busy = $state('');
  let message = $state({});
  let notice = $state(null);
  let stale = $state(false);

  // Adding and removing take the card the message would have been in with
  // them, so their answer belongs to the section. Editing keeps its card, and
  // its answer stays next to the field that was changed.
  async function send(key, target, done, atSection) {
    busy = key;
    message = {};
    notice = null;
    stale = false;
    try {
      const result = await saveWake(revision, [target]);
      onsaved?.(result.revision, result);
      if (atSection) notice = { ok: true, text: done };
      else message = { [key]: { ok: true, text: done } };
      return true;
    } catch (err) {
      if (err instanceof StaleConfigError) stale = true;
      if (atSection) notice = { ok: false, text: err.message };
      else message = { [key]: { ok: false, text: err.message } };
      return false;
    } finally {
      busy = '';
    }
  }

  async function save(event, target) {
    event.preventDefault();
    if (busy) return;
    if (!changed(target)) {
      message = { [target.name]: { ok: false, text: 'Nothing changed.' } };
      return;
    }
    const saved = await send(
      target.name,
      { name: target.name, mac: shown(target, 'mac'), broadcast: shown(target, 'broadcast') },
      'Saved.'
    );
    if (saved) delete edits[target.name];
  }

  async function remove(name) {
    confirmRemove = '';
    await send(name, { name, remove: true }, `Removed ${name}.`, true);
  }

  async function add(event) {
    event.preventDefault();
    if (busy) return;
    if (await send('new', { ...added }, `Added ${added.name}.`, true)) {
      added = { name: '', mac: '', broadcast: '' };
      adding = false;
    }
  }
  // Whether anything here is typed and not saved, for the settings screen's
  // leave-without-saving question.
  const dirty = $derived(
    targets.some(changed) || (adding && Boolean(added.name || added.mac || added.broadcast))
  );
  $effect(() => {
    ondirty?.(dirty);
  });
</script>

<div class="card section">
  <div class="card-header">
    <span class="sub">{targets.length} {targets.length === 1 ? 'device' : 'devices'}</span>
    {#if editable && !adding}
      <button type="button" class="btn add end" onclick={() => (adding = true)}>Add a device</button>
    {/if}
  </div>

  <!-- A failed add is answered inside the form it came from. A failed remove
       has no form left to answer in, and was answered nowhere: the device
       stayed on screen with nothing said about why. -->
  {#if notice && (notice.ok || !adding)}
    <p class="section-notice" class:saved={notice.ok} class:error={!notice.ok}>{notice.text}</p>
  {/if}

  {#if stale}
    <div class="notice warn stale">
      <p>The config file changed on disk since this page loaded it; reload before saving.</p>
      <button type="button" class="btn" onclick={() => onreload?.()}>Reload</button>
    </div>
  {/if}

  {#if !editable}
    {#if targets.length === 0}
      <p class="empty">No WoL targets configured</p>
    {:else}
      <div class="wake-list">
        {#each targets as target}
          <div class="wake-item">
            <span class="wake-name">{target.name}</span>
            <div class="wake-details">
              <code class="value">{target.mac}</code>
              {#if target.broadcast}
                <span class="wake-sep">·</span>
                <code class="value">{target.broadcast}</code>
              {/if}
            </div>
          </div>
        {/each}
      </div>
    {/if}
    <ReadOnlyHint what="devices" />
  {:else}
    {#if targets.length === 0 && !adding}
      <p class="empty">No WoL targets configured</p>
    {/if}

    <div class="tiles devices">
      {#each targets as target (target.name)}
        <form class="tile device" onsubmit={e => save(e, target)}>
          <div class="device-header">
            <span class="wake-name">{target.name}</span>
            {#if confirmRemove === target.name}
              <span class="confirm">
                Remove {target.name}?
                <button type="button" class="btn danger solid" onclick={() => remove(target.name)}>Remove</button>
                <button type="button" class="btn text" onclick={() => (confirmRemove = '')}>Cancel</button>
              </span>
            {:else}
              <button type="button" class="btn danger" onclick={() => (confirmRemove = target.name)}>Remove</button>
            {/if}
          </div>

          <label class="field">
            <span class="label">MAC address</span>
            <input
              name={`${target.name}.mac`}
              autocomplete="off"
              spellcheck="false"
              placeholder="AA:BB:CC:DD:EE:FF"
              value={shown(target, 'mac')}
              oninput={e => typed(target.name, 'mac', e.currentTarget.value)}
            />
          </label>
          <label class="field">
            <span class="label">Broadcast <span class="optional">optional</span></span>
            <input
              name={`${target.name}.broadcast`}
              autocomplete="off"
              spellcheck="false"
              placeholder="255.255.255.255"
              value={shown(target, 'broadcast')}
              oninput={e => typed(target.name, 'broadcast', e.currentTarget.value)}
            />
          </label>

          <div class="actions">
            <button class="btn primary" type="submit" disabled={busy === target.name}>
              {busy === target.name ? 'Saving…' : 'Save'}
            </button>
          </div>

          {#if message[target.name]}
            <p class:saved={message[target.name].ok} class:error={!message[target.name].ok}>
              {message[target.name].text}
            </p>
          {/if}
        </form>
      {/each}

      {#if adding}
        <form class="tile device new" onsubmit={add}>
          <div class="device-header">
            <span class="wake-name">New device</span>
          </div>

          <label class="field">
            <span class="label">Name</span>
            <!-- The name is how the target is addressed, by `homebutler wake`
                 and by the save itself, so it is set once here rather than
                 edited in place: changing it is removing one and adding another. -->
            <input name="new.name" autocomplete="off" required bind:value={added.name} />
          </label>
          <label class="field">
            <span class="label">MAC address</span>
            <input name="new.mac" autocomplete="off" spellcheck="false" required placeholder="AA:BB:CC:DD:EE:FF" bind:value={added.mac} />
          </label>
          <label class="field">
            <span class="label">Broadcast <span class="optional">optional</span></span>
            <input name="new.broadcast" autocomplete="off" spellcheck="false" placeholder="255.255.255.255" bind:value={added.broadcast} />
          </label>

          <div class="actions">
            <button class="btn primary" type="submit" disabled={busy === 'new'}>{busy === 'new' ? 'Saving…' : 'Add'}</button>
            <button type="button" class="btn text" onclick={() => (adding = false)}>Cancel</button>
          </div>

          {#if notice && !notice.ok}
            <p class="error">{notice.text}</p>
          {/if}
        </form>
      {/if}
    </div>
  {/if}
</div>

<style>
  .wake-item .value {
    font-family: var(--mono);
    font-size: 13px;
    color: var(--text-2);
  }
</style>
