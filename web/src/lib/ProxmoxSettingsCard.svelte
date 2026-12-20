<script>
  import { saveProxmox, StaleConfigError } from './api.js';
  import ReadOnlyHint from './ReadOnlyHint.svelte';

  let { endpoints = [], revision = '', editable = false, onsaved, onreload, ondirty } = $props();

  let edits = $state({});
  let clearing = $state({});
  let added = $state(null);
  let confirmRemove = $state('');
  let busy = $state('');
  let message = $state({});
  let notice = $state(null);
  let stale = $state(false);

  function shown(endpoint, field, fallback = '') {
    return edits[endpoint.name]?.[field] ?? endpoint[field] ?? fallback;
  }

  // A port of 0 means the file does not set one, so the box is empty and the
  // placeholder says what will be used. Showing 0 made the form fail the
  // browser's own min=1 check, and a form that will not submit says nothing
  // about why.
  function portValue(item) {
    const pending = edits[item.name]?.port;
    return pending !== undefined ? pending : item.port ? String(item.port) : '';
  }

  function typed(name, field, value) {
    edits[name] = { ...(edits[name] ?? {}), [field]: value };
  }

  function isCleared(name, field) {
    return Boolean(clearing[`${name}.${field}`]);
  }

  function toggleClear(name, field) {
    const key = `${name}.${field}`;
    clearing[key] = !clearing[key];
  }

  function patchFor(endpoint) {
    const patch = { name: endpoint.name };
    const pending = edits[endpoint.name] ?? {};

    for (const field of ['host', 'token_id', 'action_token_id']) {
      if (pending[field] !== undefined && pending[field] !== (endpoint[field] ?? '')) {
        patch[field] = pending[field];
      }
    }
    if (pending.port !== undefined && Number(pending.port) !== (endpoint.port ?? 0)) {
      patch.port = Number(pending.port);
    }
    if (pending.rename !== undefined && pending.rename !== endpoint.name && pending.rename !== '') {
      patch.rename = pending.rename;
    }

    for (const [field, key] of [['token', 'token'], ['action_token', 'action_token']]) {
      if (isCleared(endpoint.name, field)) patch[key] = { clear: true };
      else if (pending[field]) patch[key] = { value: pending[field] };
    }

    return patch;
  }

  async function send(key, list, done, atSection) {
    busy = key;
    message = {};
    notice = null;
    stale = false;
    try {
      const result = await saveProxmox(revision, list);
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

  async function save(event, endpoint) {
    event.preventDefault();
    if (busy) return;
    const patch = patchFor(endpoint);
    if (Object.keys(patch).length <= 1) {
      message = { [endpoint.name]: { ok: false, text: 'Nothing changed.' } };
      return;
    }
    if (await send(endpoint.name, [patch], 'Saved.')) {
      delete edits[endpoint.name];
      for (const key of Object.keys(clearing)) {
        if (key.startsWith(`${endpoint.name}.`)) clearing[key] = false;
      }
    }
  }

  async function remove(name) {
    confirmRemove = '';
    await send(name, [{ name, remove: true }], `Removed ${name}.`, true);
  }

  async function add(event) {
    event.preventDefault();
    if (busy) return;
    const endpoint = { name: added.name, host: added.host, token_id: added.token_id };
    if (added.port) endpoint.port = Number(added.port);
    if (added.token) endpoint.token = { value: added.token };
    if (await send('new', [endpoint], `Added ${added.name}.`, true)) added = null;
  }
  // Whether anything here is typed and not saved, for the settings screen's
  // leave-without-saving question.
  const dirty = $derived(
    endpoints.some(e => Object.keys(patchFor(e)).length > 1) ||
      Boolean(added && (added.name || added.host || added.port || added.token_id || added.token))
  );
  $effect(() => {
    ondirty?.(dirty);
  });
</script>

<div class="card section">
  <div class="card-header">
    <span class="sub">{endpoints.length} {endpoints.length === 1 ? 'endpoint' : 'endpoints'}</span>
    {#if editable && !added}
      <button type="button" class="btn add end" onclick={() => (added = { name: '', host: '', port: '', token_id: '', token: '' })}>
        Add an endpoint
      </button>
    {/if}
  </div>

  {#if notice}
    <p class="section-notice" class:saved={notice.ok} class:error={!notice.ok}>{notice.text}</p>
  {/if}

  {#if stale}
    <div class="notice warn stale">
      <p>The config file changed on disk since this page loaded it; reload before saving.</p>
      <button type="button" class="btn" onclick={() => onreload?.()}>Reload</button>
    </div>
  {/if}

  {#if endpoints.length === 0 && !added}
    <p class="empty">No Proxmox endpoint configured</p>
  {/if}

  <div class="tiles endpoints">
    {#each endpoints as endpoint (endpoint.name)}
      <div class="tile endpoint">
        <div class="endpoint-header">
          <span class="endpoint-name">{endpoint.name}</span>
        </div>

        {#if !editable}
          <div class="kv">
            <div class="kv-row"><span class="label">Host</span><code class="value">{endpoint.host}</code></div>
            <div class="kv-row"><span class="label">Token id</span><code class="value">{endpoint.token_id || '—'}</code></div>
            <div class="kv-row">
              <span class="label">Token</span>
              <span class="pill state" class:ok={endpoint.token_set}>{endpoint.token_set ? 'set' : 'not set'}</span>
            </div>
          </div>
        {:else}
          <form class="fields" onsubmit={e => save(e, endpoint)}>
            <label class="field">
              <span class="label">Name</span>
              <input
                name={`${endpoint.name}.rename`}
                autocomplete="off"
                value={shown(endpoint, 'rename', endpoint.name)}
                oninput={e => typed(endpoint.name, 'rename', e.currentTarget.value)}
              />
            </label>
            <div class="pair">
              <label class="field">
                <span class="label">Host</span>
                <input
                  name={`${endpoint.name}.host`}
                  autocomplete="off"
                  spellcheck="false"
                  value={shown(endpoint, 'host')}
                  oninput={e => typed(endpoint.name, 'host', e.currentTarget.value)}
                />
              </label>
              <label class="field port">
                <span class="label">Port</span>
                <input
                  name={`${endpoint.name}.port`}
                  type="number"
                  min="1"
                  max="65535"
                  placeholder="8006"
                  value={portValue(endpoint)}
                  oninput={e => typed(endpoint.name, 'port', e.currentTarget.value)}
                />
              </label>
            </div>

            <label class="field">
              <span class="label">Token id</span>
              <input
                name={`${endpoint.name}.token_id`}
                autocomplete="off"
                spellcheck="false"
                placeholder="root@pam!homebutler"
                value={shown(endpoint, 'token_id')}
                oninput={e => typed(endpoint.name, 'token_id', e.currentTarget.value)}
              />
            </label>

            {#each [{ field: 'token', label: 'Token', set: endpoint.token_set, inFile: endpoint.token_in_file }, { field: 'action_token', label: 'Action token', set: endpoint.action_token_set, inFile: endpoint.action_token_in_file }] as credential}
              <label class="field">
                <span class="label">
                  {credential.label}
                  <span class="pill state" class:ok={credential.set}>{credential.set ? 'set' : 'not set'}</span>
                </span>
                {#if credential.inFile}
                  <p class="hint">Read from a file, so it is changed in the config rather than here.</p>
                {:else}
                  <div class="control">
                    <input
                      name={`${endpoint.name}.${credential.field}`}
                      type="password"
                      autocomplete="off"
                      disabled={isCleared(endpoint.name, credential.field)}
                      placeholder={credential.set ? 'leave blank to keep' : 'not set'}
                      value={edits[endpoint.name]?.[credential.field] ?? ''}
                      oninput={e => typed(endpoint.name, credential.field, e.currentTarget.value)}
                    />
                    {#if credential.set}
                      <button type="button" class="btn text" onclick={() => toggleClear(endpoint.name, credential.field)}>
                        {isCleared(endpoint.name, credential.field) ? 'Keep' : 'Clear'}
                      </button>
                    {/if}
                  </div>
                {/if}
              </label>
            {/each}

            <!-- The action token is the one that can start and stop guests. It
                 stays separate from the read token here because it is separate
                 in the config: an endpoint with only a read token cannot be
                 made to act by accident. -->
            <p class="hint">
              The action token is only used to start, reboot or shut down guests. Without one, those are
              unavailable rather than falling back to the read token.
            </p>

            {#if endpoint.token_set || endpoint.action_token_set}
              <p class="hint">
                Changing the address means sending the token again — homebutler will not carry a saved token
                to a host it was not given for.
              </p>
            {/if}

            <div class="actions">
              <button class="btn primary" type="submit" disabled={busy === endpoint.name}>
                {busy === endpoint.name ? 'Saving…' : 'Save'}
              </button>
              {#if confirmRemove === endpoint.name}
                <span class="confirm">
                  Remove {endpoint.name}?
                  <button type="button" class="btn danger solid" onclick={() => remove(endpoint.name)}>Remove</button>
                  <button type="button" class="btn text" onclick={() => (confirmRemove = '')}>Cancel</button>
                </span>
              {:else}
                <button type="button" class="btn danger" onclick={() => (confirmRemove = endpoint.name)}>Remove</button>
              {/if}
            </div>

            {#if message[endpoint.name]}
              <p class:saved={message[endpoint.name].ok} class:error={!message[endpoint.name].ok}>
                {message[endpoint.name].text}
              </p>
            {/if}
          </form>
        {/if}
      </div>
    {/each}

    {#if added}
      <div class="tile endpoint new">
        <div class="endpoint-header"><span class="endpoint-name">New endpoint</span></div>
        <form class="fields" onsubmit={add}>
          <label class="field">
            <span class="label">Name</span>
            <input name="new.name" autocomplete="off" required bind:value={added.name} />
          </label>
          <div class="pair">
            <label class="field">
              <span class="label">Host</span>
              <input name="new.host" autocomplete="off" spellcheck="false" required bind:value={added.host} />
            </label>
            <label class="field port">
              <span class="label">Port</span>
              <input name="new.port" type="number" min="1" max="65535" placeholder="8006" bind:value={added.port} />
            </label>
          </div>
          <label class="field">
            <span class="label">Token id</span>
            <input name="new.token_id" autocomplete="off" spellcheck="false" required placeholder="root@pam!homebutler" bind:value={added.token_id} />
          </label>
          <label class="field">
            <span class="label">Token</span>
            <input name="new.token" type="password" autocomplete="off" required bind:value={added.token} />
          </label>
          <div class="actions">
            <button class="btn primary" type="submit" disabled={busy === 'new'}>{busy === 'new' ? 'Saving…' : 'Add'}</button>
            <button type="button" class="btn text" onclick={() => (added = null)}>Cancel</button>
          </div>
        </form>
      </div>
    {/if}
  </div>

  {#if !editable}
    <ReadOnlyHint what="endpoints" />
  {/if}
</div>

