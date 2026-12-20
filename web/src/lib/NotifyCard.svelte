<script>
  import { untrack } from 'svelte';
  import { saveNotify, testNotify, StaleConfigError } from './api.js';
  import ReadOnlyHint from './ReadOnlyHint.svelte';

  // revision is shared with every other settings section: they all write the
  // same file, so a save through one hands back the revision the next must
  // use. Reporting it upward rather than keeping a copy is what stops the
  // next save from being refused as stale after this one went through.
  let { channels = [], revision = '', editable = false, onsaved, onreload, ondirty } = $props();

  // What has been typed, per channel, kept beside the loaded data rather than
  // in it: a refused save leaves the typing on screen instead of reverting it.
  //
  // Seeded up front and again whenever the channels are reloaded, rather than
  // filled in on demand while the form renders — Svelte refuses a state change
  // made during render, and the version that did it lazily left the settings
  // screen stuck on "Loading config…".
  function seed(list) {
    const out = {};
    for (const channel of list) {
      const fields = {};
      // A credential box always starts empty. There is nothing to put in it:
      // the server sends whether one is set, never the value.
      for (const f of channel.fields) fields[f.name] = f.secret ? '' : (f.value ?? '');
      out[channel.channel] = fields;
    }
    return out;
  }

  // A reload re-seeds only the channels nobody is typing in, and the one just
  // saved. Saving one channel reloads the list, and re-seeding all of them
  // threw away what was half-typed in the others.
  let drafts = $state(seed(channels));
  let justSaved = new Set();
  $effect(() => {
    const fresh = seed(channels);
    untrack(() => {
      for (const c of channels) {
        if (justSaved.has(c.channel) || !drafts[c.channel]) continue;
        if (Object.keys(patchFor(c)).length) fresh[c.channel] = drafts[c.channel];
      }
      justSaved = new Set();
      drafts = fresh;
    });
  });

  let clearing = $state({});
  let confirmRemove = $state('');
  let busy = $state('');
  let message = $state({});
  let stale = $state(false);

  let testing = $state(false);
  let testResults = $state(null);
  let testError = $state('');

  function isCleared(channel, field) {
    return Boolean(clearing[`${channel}.${field}`]);
  }

  function toggleClear(channel, field) {
    const key = `${channel}.${field}`;
    clearing[key] = !clearing[key];
  }

  // A blank credential box means "leave it alone". Taking it for a deletion
  // loses a working setup because somebody edited the server address on the
  // same screen, so clearing is its own action.
  function patchFor(channel) {
    const draft = drafts[channel.channel] ?? {};
    const values = {};
    const secrets = {};

    for (const f of channel.fields) {
      const typed = draft[f.name] ?? '';
      if (f.secret) {
        if (isCleared(channel.channel, f.name)) secrets[f.name] = { clear: true };
        else if (typed !== '') secrets[f.name] = { value: typed };
        continue;
      }
      if (typed !== (f.value ?? '')) values[f.name] = typed;
    }

    const patch = {};
    if (Object.keys(values).length) patch.values = values;
    if (Object.keys(secrets).length) patch.secrets = secrets;
    return patch;
  }

  async function send(channel, patch, done) {
    busy = channel;
    message = {};
    stale = false;
    try {
      const result = await saveNotify(revision, { [channel]: patch });
      justSaved.add(channel);
      onsaved?.(result.revision, result, channel);
      message = { [channel]: { ok: true, text: done } };
      for (const key of Object.keys(clearing)) {
        if (key.startsWith(`${channel}.`)) clearing[key] = false;
      }
    } catch (err) {
      if (err instanceof StaleConfigError) stale = true;
      message = { [channel]: { ok: false, text: err.message } };
    } finally {
      busy = '';
    }
  }

  async function save(event, channel) {
    event.preventDefault();
    if (busy) return;
    const patch = patchFor(channel);
    if (Object.keys(patch).length === 0) {
      message = { [channel.channel]: { ok: false, text: 'Nothing changed.' } };
      return;
    }
    await send(channel.channel, patch, 'Saved. watch and alerts pick this up when they next start.');
  }

  async function remove(channel) {
    confirmRemove = '';
    await send(channel, { remove: true }, 'Removed.');
  }

  async function runTest() {
    if (testing) return;
    testing = true;
    testError = '';
    testResults = null;
    try {
      const result = await testNotify();
      testResults = result.results ?? [];
    } catch (err) {
      testError = err.message;
    } finally {
      testing = false;
    }
  }

  function label(name) {
    return name.replace(/_/g, ' ').replace(/^./, c => c.toUpperCase());
  }

  const configured = $derived(channels.filter(c => c.configured).length);
  // Whether anything here is typed and not saved, for the settings screen's
  // leave-without-saving question.
  const dirty = $derived(channels.some(c => Object.keys(patchFor(c)).length > 0));
  $effect(() => {
    ondirty?.(dirty);
  });
</script>

<div class="card section">
  <div class="card-header">
    <span class="sub">{configured} of {channels.length} set up</span>
    {#if editable}
      <button type="button" class="btn test end" onclick={runTest} disabled={testing || configured === 0}>
        {testing ? 'Sending…' : 'Send test'}
      </button>
    {/if}
  </div>

  {#if testError}
    <p class="error">{testError}</p>
  {/if}

  {#if testResults}
    <ul class="results">
      {#each testResults as result}
        <li class:failed={!result.sent}>
          <span class="pill" class:ok={result.sent} class:bad={!result.sent}>{result.sent ? 'Sent' : 'Failed'}</span>
          <span class="result-channel">{result.channel}</span>
          <span class="result-detail">{result.sent ? 'sent' : result.error}</span>
        </li>
      {:else}
        <li><span class="result-detail">No channel was configured to send through.</span></li>
      {/each}
    </ul>
  {/if}

  {#if stale}
    <div class="notice warn stale">
      <p>The config file changed on disk since this page loaded it; reload before saving.</p>
      <button type="button" class="btn" onclick={() => onreload?.()}>Reload</button>
    </div>
  {/if}

  <div class="tiles channels">
    {#each channels as channel (channel.channel)}
      <div class="tile channel" class:configured={channel.configured}>
        <div class="channel-header">
          <span class="channel-name">{channel.channel}</span>
          <span class="pill state" class:ok={channel.configured}>
            {channel.configured ? 'configured' : 'not set up'}
          </span>
        </div>

        {#if !editable}
          <div class="fields">
            {#each channel.fields as f}
              <div class="kv-row">
                <span class="label">{label(f.name)}</span>
                {#if f.secret}
                  <span class="pill state" class:ok={f.set}>{f.set ? 'set' : 'not set'}</span>
                {:else}
                  <code class="value">{f.value || '—'}</code>
                {/if}
              </div>
            {/each}
          </div>
        {:else}
          <form class="fields" onsubmit={e => save(e, channel)}>
            {#each channel.fields as f}
              <label class="field">
                <span class="label">
                  {label(f.name)}
                  {#if f.optional}<span class="optional">optional</span>{/if}
                  {#if f.secret}
                    <span class="pill state" class:ok={f.set}>{f.set ? 'set' : 'not set'}</span>
                  {/if}
                </span>
                <div class="control">
                  <input
                    type={f.secret ? 'password' : 'text'}
                    name={`${channel.channel}.${f.name}`}
                    autocomplete="off"
                    disabled={isCleared(channel.channel, f.name)}
                    placeholder={f.secret ? (f.set ? 'leave blank to keep' : 'not set') : ''}
                    bind:value={drafts[channel.channel][f.name]}
                  />
                  {#if f.secret && f.set}
                    <button type="button" class="btn text" onclick={() => toggleClear(channel.channel, f.name)}>
                      {isCleared(channel.channel, f.name) ? 'Keep' : 'Clear'}
                    </button>
                  {/if}
                </div>
              </label>
            {/each}

            <div class="actions">
              <button class="btn primary" type="submit" disabled={busy === channel.channel}>
                {busy === channel.channel ? 'Saving…' : 'Save'}
              </button>
              {#if channel.configured}
                {#if confirmRemove === channel.channel}
                  <span class="confirm">
                    Remove {channel.channel}?
                    <button type="button" class="btn danger solid" onclick={() => remove(channel.channel)}>Remove</button>
                    <button type="button" class="btn text" onclick={() => (confirmRemove = '')}>Cancel</button>
                  </span>
                {:else}
                  <button type="button" class="btn danger" onclick={() => (confirmRemove = channel.channel)}>
                    Remove
                  </button>
                {/if}
              {/if}
            </div>
          </form>
        {/if}

        {#if message[channel.channel]}
          <p class:saved={message[channel.channel].ok} class:error={!message[channel.channel].ok}>
            {message[channel.channel].text}
          </p>
        {/if}
      </div>
    {/each}
  </div>

  {#if !editable}
    <ReadOnlyHint what="channels" />
  {/if}
</div>

<style>
  .results {
    list-style: none;
    margin-bottom: 14px;
    padding: 4px 14px;
    border-radius: var(--radius-s);
    background: var(--bg);
  }

  .results li {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 4px 10px;
    padding: 10px 0;
    font-size: 14px;
  }

  .results li + li {
    border-top: 1px solid var(--line);
  }

  .result-channel {
    font-weight: 600;
  }

  .result-detail {
    color: var(--text-2);
    overflow-wrap: anywhere;
  }
</style>
