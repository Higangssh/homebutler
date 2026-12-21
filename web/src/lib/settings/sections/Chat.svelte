<script>
  import { onMount } from 'svelte';
  import { saveChat } from '../../api.js';
  import { go, nav } from '../../nav.svelte.js';
  import { hashFor } from '../../route.js';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import SettingsIcon from '../SettingsIcon.svelte';
  import Switch from '../Switch.svelte';
  import { SectionForm } from '../form.svelte.js';
  import { endHandoff, startHandoff } from '../handoff.svelte.js';
  import { prefs } from '../prefs.svelte.js';
  import {
    ID_ADVICE,
    LOCAL_CHOICES,
    PROVIDERS,
    chatBody,
    chatValues,
    destinationMoved,
    keyRequired,
    localWords,
    parseUserID,
    riskWords,
    shownLocal as localFor,
    typedConfirm,
    unsafeIDs,
    usersText,
  } from '../chat.js';

  // The Telegram chat: who may use it, the model that answers in plain
  // words, the daily summary and the audit log. max_risk is shown and never
  // sent; the server refuses any request that carries it.
  let { section, ctx } = $props();

  const USERS = 'chat.allowed_users';
  const KEY = 'chat.model.api_key';
  const REMOVE = 'chat.model.remove';
  const uid = $props.id();

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: chatValues,
    send: (changes, { revision, confirm }) => saveChat(revision, chatBody(changes), confirm),
    typed: (_changes, reasons) => typedConfirm(reasons, ctx.config.chat?.max_risk),
  });

  const chat = $derived(ctx.config.chat ?? {});
  const model = $derived(chat.model ?? null);
  const keySet = $derived(Boolean(model?.api_key_set));
  const maxRisk = $derived(chat.max_risk || 'read');
  const problems = $derived(chat.problems ?? []);
  const needsToken = $derived(problems.some((p) => p.field === 'notify.telegram.bot_token'));

  const d = $derived(form.draft);
  const removing = $derived(Boolean(d[REMOVE]));
  const adding = $derived(!model && d['chat.model.provider'] !== '');
  const hasModel = $derived(Boolean(model) || adding);
  const provider = $derived(d['chat.model.provider']);
  const hosted = $derived(provider === 'anthropic' || provider === 'openai');
  const local = $derived(localFor(model, form.base, d));
  // The provider or address moved while a key is saved: the key is asked for
  // again, or removed, before anything is sent. The box stays on screen for
  // as long as that is true, typed in or not.
  const moved = $derived(destinationMoved(keySet, form.base, d));
  const required = $derived(keyRequired(keySet, form.base, d));
  const clearing = $derived(Boolean(d[KEY]?.clear));
  // IDs in the file a JavaScript number cannot hold arrive rounded, so the
  // list is not edited from here while it has one.
  const unsafe = $derived(unsafeIDs(chat.allowed_users));
  const usersEditable = $derived(ctx.editable && unsafe.length === 0);

  onMount(() => {
    // Back from Notifications, or never left: no trip is under way.
    endHandoff();
  });

  // The people on the list as the file has them, with the ones removed in
  // this edit kept in place to be put back, and the new ones after them.
  const users = $derived.by(() => {
    const base = form.base[USERS] ?? [];
    const draft = d[USERS] ?? [];
    return [
      ...base.map((id) => ({ id, removed: !draft.includes(id), added: false })),
      ...draft.filter((id) => !base.includes(id)).map((id) => ({ id, removed: false, added: true })),
    ];
  });

  // setUsers keeps the file's order for the IDs it has, so removing one and
  // putting it back is no change at all.
  function setUsers(ids) {
    const base = form.base[USERS] ?? [];
    form.set(USERS, [...base.filter((id) => ids.includes(id)), ...ids.filter((id) => !base.includes(id))]);
  }

  let newID = $state('');
  let addError = $state('');

  function addUser() {
    const got = parseUserID(newID, d[USERS] ?? []);
    if (got.error) {
      addError = got.error;
      return;
    }
    addError = '';
    newID = '';
    setUsers([...(d[USERS] ?? []), got.id]);
  }

  function removeUser(id) {
    setUsers((d[USERS] ?? []).filter((x) => x !== id));
  }

  function restoreUser(id) {
    setUsers([...(d[USERS] ?? []), id]);
  }

  // Typing a key stages it; an empty box sends nothing.
  let replacing = $state(false);
  let keyText = $state('');

  function typeKey(value) {
    keyText = value;
    keyDropped = false;
    form.set(KEY, value === '' ? undefined : { value });
  }

  function cancelReplace() {
    replacing = false;
    typeKey('');
  }

  function clearKey() {
    keyText = '';
    replacing = false;
    form.set(KEY, { clear: true });
  }

  function keepKey() {
    form.set(KEY, undefined);
  }

  // A key typed for one provider and address is not sent to another. When
  // the file's provider or address changes under a typed key (the config
  // was changed on disk and read again with the edits kept), the key is
  // dropped and the section says so.
  let keyDropped = $state(false);
  let lastDestination = $state(destinationOf(form.base));
  function destinationOf(base) {
    return `${base['chat.model.provider']}\u0000${base['chat.model.base_url']}`;
  }
  $effect(() => {
    const now = destinationOf(form.base);
    if (now === lastDestination) return;
    lastDestination = now;
    if (form.draft[KEY]?.value) {
      form.set(KEY, undefined);
      keyText = '';
      keyDropped = true;
    }
  });

  // A discard or a save puts the draft back; the box follows it.
  $effect(() => {
    if (d[KEY] === undefined && keyText !== '') keyText = '';
  });
  $effect(() => {
    if (!form.dirty) replacing = false;
  });

  const MODEL_KEYS = ['chat.model.provider', 'chat.model.model', 'chat.model.base_url', 'chat.model.local', KEY];

  // A model name belongs to its provider. Moving to another provider clears
  // the name the file has, so the form asks for one that provider knows;
  // moving back puts it back.
  function pickProvider(id) {
    const baseProvider = form.base['chat.model.provider'];
    const baseModel = form.base['chat.model.model'];
    form.set('chat.model.provider', id);
    if (!model) return;
    if (id !== baseProvider && d['chat.model.model'] === baseModel) form.set('chat.model.model', '');
    else if (id === baseProvider && d['chat.model.model'] === '') form.set('chat.model.model', baseModel);
  }

  // Arrow keys move between the options of a radio group, as they do
  // between radio buttons, and pick the one they land on.
  function arrows(event, list, current, pick) {
    const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[event.key];
    if (!step) return;
    event.preventDefault();
    const at = list.findIndex((x) => x === current);
    const next = list[(at + step + list.length) % list.length];
    pick(next);
    const group = event.currentTarget;
    queueMicrotask(() => group.querySelector('[aria-checked="true"]')?.focus());
  }

  function addModel() {
    form.set('chat.model.provider', 'anthropic');
  }

  function undoModelEdits() {
    for (const key of MODEL_KEYS) form.set(key, form.base[key]);
    keyText = '';
    replacing = false;
  }

  function removeModel() {
    undoModelEdits();
    form.set(REMOVE, true);
  }

  function keepModel() {
    form.set(REMOVE, undefined);
  }

  // The trip to Notifications is armed before going, since Notifications
  // reads it as it opens. When going asks about unsaved changes first and
  // the answer is to stay, the trip is called off.
  const TRIP = hashFor('settings', 'notifications');
  let tripAsked = $state(false);
  function addToken() {
    startHandoff({ from: section.id, fromTitle: section.title, to: 'notifications', channel: 'telegram' });
    go(TRIP);
    if (nav.asking === TRIP) tripAsked = true;
  }
  $effect(() => {
    if (!tripAsked || nav.asking !== null) return;
    tripAsked = false;
    // Leaving sets the address at once; staying leaves it where it was.
    if (location.hash !== TRIP) endHandoff();
  });

  // The plain confirm sheet, worded for what is being asked about. The
  // typed tier (someone new while max_risk is above read) is typedConfirm.
  const plain = $derived.by(() => {
    const reasons = form.confirming?.reasons ?? [];
    const people = reasons.some((r) => r.startsWith('chat.allowed_users'));
    const other = reasons.some((r) => !r.startsWith('chat.allowed_users'));
    if (people && other) {
      return {
        title: 'Save these changes?',
        lede: `${riskWords(maxRisk, 'Someone new')} ${ID_ADVICE} homebutler asks first, because:`,
        cancelLabel: "Don't save",
        confirmLabel: 'Save them',
      };
    }
    if (people) {
      return {
        title: 'Let someone new use the chat?',
        lede: `${riskWords(maxRisk, 'They')} ${ID_ADVICE}`,
        cancelLabel: "Don't add",
        confirmLabel: 'Add and save',
      };
    }
    return {
      title: 'Change where conversations go?',
      lede: 'homebutler asks first, because:',
      cancelLabel: "Don't change it",
      confirmLabel: 'Save the change',
    };
  });

  const providerName = (id) => PROVIDERS.find((p) => p.id === id)?.label ?? id ?? '';
  const localLabel = (v) => LOCAL_CHOICES.find((c) => c.value === v)?.label ?? 'Automatic';
  const shownLocalChoice = (v) => (v === null || v === undefined ? 'Automatic' : localLabel(v));

  function submit(event) {
    event.preventDefault();
    form.save();
  }
</script>

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

{#if problems.length}
  <div class="problems" role="alert">
    <p class="p-head">
      <SettingsIcon name="warn" size={18} /><strong>{chat.enabled ? "Won't start" : 'The chat settings have a problem'}</strong>
    </p>
    {#each problems as p, i (i)}
      <div class="problem">
        <p class="p-msg">{p.message}</p>
        {#if p.hint}<p class="p-hint">{p.hint}</p>{/if}
        {#if prefs.showKeys && p.field}<code class="config-key">{p.field}</code>{/if}
      </div>
    {/each}
    {#if ctx.editable}
      <div class="p-actions">
        {#if needsToken}
          <button type="button" class="btn p-btn" onclick={addToken}>Add a bot token</button>
        {/if}
        {#if chat.enabled}
          {#if d['chat.enabled']}
            <button type="button" class="btn text p-alt" onclick={() => form.set('chat.enabled', false)}>Turn chat off</button>
          {:else}
            <span class="p-staged">Chat is off in your changes. Save to keep it off.</span>
          {/if}
        {/if}
      </div>
      {#if needsToken}
        <p class="p-note">Add a bot token opens Notifications and brings you back here once Telegram is saved.</p>
      {/if}
    {/if}
  </div>
{/if}

{#snippet fields()}
  <div class="settings-block">
    {#if ctx.editable}
      <div class="switch-head">
        <Switch
          checked={d['chat.enabled']}
          label="Chat"
          description="Ask homebutler about this machine from a private Telegram chat"
          onchange={(on) => form.set('chat.enabled', on)}
        />
        {#if form.isChanged('chat.enabled')}<span class="tag">Changed</span>{/if}
      </div>
      {#if prefs.showKeys}<code class="config-key">chat.enabled</code>{/if}
      {#if form.fieldErrors['chat.enabled']}<p class="field-error" role="alert">{form.fieldErrors['chat.enabled']}</p>{/if}
    {:else}
      <Field label="Chat" name="chat.enabled" {form} readonly display={chat.enabled ? 'On' : 'Off'} />
    {/if}
  </div>

  <div class="settings-block">
    <Field
      {form}
      name={USERS}
      label="Who can use it"
      readonly={!usersEditable}
      display={usersText(chat) || 'Nobody'}
      hint={ctx.editable && unsafe.length
        ? 'An ID in the file is longer than this page can hold exactly, so the list is changed in config.yaml, not here.'
        : ''}
      show={(v) => (v ?? []).join(', ') || 'nobody'}
    >
      {#snippet children(id)}
        <ul class="people" aria-label="Telegram user IDs">
          {#each users as u (u.id)}
            <li class:removed={u.removed}>
              <span class="ic" class:new={u.added}><SettingsIcon name="user" size={18} /></span>
              <span class="grow num">
                {u.id}
                {#if u.added}<span class="pill info">New</span>{/if}
                {#if u.removed}<span class="pill">Removed</span>{/if}
              </span>
              {#if u.removed}
                <button type="button" class="btn text row-btn" onclick={() => restoreUser(u.id)} aria-label="Keep {u.id}">Undo</button>
              {:else}
                <button type="button" class="btn text row-btn" onclick={() => removeUser(u.id)} aria-label="Remove {u.id}">Remove</button>
              {/if}
            </li>
          {:else}
            <li class="none">Nobody yet. The chat won't start until someone is on the list.</li>
          {/each}
        </ul>
        <div class="add-row">
          <input
            {id}
            inputmode="numeric"
            autocomplete="off"
            placeholder="Telegram user ID"
            aria-label="Telegram user ID to add"
            aria-invalid={addError ? 'true' : undefined}
            bind:value={newID}
            oninput={() => (addError = '')}
            onkeydown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                addUser();
              }
            }}
          />
          <button type="button" class="btn add" onclick={addUser}>Add a person</button>
        </div>
        {#if addError}<p class="field-error" role="alert">{addError}</p>{/if}
        <p class="hint">
          homebutler can't check who an ID belongs to. To find your own, message @userinfobot on Telegram, or send your
          bot a message and read <code>message.from.id</code> from the bot's <code>getUpdates</code>. Adding someone asks
          first.
        </p>
      {/snippet}
    </Field>
  </div>

  <div class="settings-block">
    <div class="block-head">
      <h3 class="block-title">Model</h3>
      {#if MODEL_KEYS.some((k) => form.isChanged(k)) || removing}<span class="tag">Changed</span>{/if}
    </div>
    {#if prefs.showKeys}<code class="config-key">chat.model</code>{/if}

    {#if !ctx.editable}
      {#if model}
        <Field label="Who runs it" readonly display={providerName(model.provider)} />
        <Field label="Model name" readonly display={model.model || 'Not set'} />
        {#if model.base_url || model.provider === 'openai-compatible'}
          <Field label="Address" readonly display={model.base_url || 'Not set'} />
        {/if}
        <Field label="On your network?" readonly display={shownLocalChoice(model.local)} />
        <Field label="API key" readonly display={model.api_key_set ? 'Saved' : 'Not set'} />
        <p class="hint">{localWords(model.is_local)}</p>
      {:else}
        <p class="plain">No model. The chat answers commands only.</p>
      {/if}
    {:else if removing}
      <div class="staged">
        <p>The model and its API key are removed when you save. The chat then answers commands only.</p>
        <button type="button" class="btn" onclick={keepModel}>Keep the model</button>
      </div>
    {:else if !hasModel}
      <p class="plain">No model, so the chat answers commands only. With one, it answers questions in plain words by calling homebutler's tools, and a change it suggests still waits for Approve.</p>
      <button type="button" class="btn add self-start" onclick={addModel}>Add a model</button>
    {:else}
      <div
        class="opts"
        role="radiogroup"
        aria-label="Who runs the model"
        tabindex="-1"
        onkeydown={(e) => arrows(e, PROVIDERS.map((p) => p.id), provider, pickProvider)}
      >
        {#each PROVIDERS as p (p.id)}
          {@const was = Boolean(model) && form.isChanged('chat.model.provider') && form.base['chat.model.provider'] === p.id}
          <button
            type="button"
            role="radio"
            aria-checked={provider === p.id}
            tabindex={provider === p.id || (!PROVIDERS.some((x) => x.id === provider) && p.id === PROVIDERS[0].id) ? 0 : -1}
            class="opt"
            class:on={provider === p.id}
            aria-labelledby={`${uid}-${p.id}`}
            aria-describedby={was ? `${uid}-${p.id}-was ${uid}-${p.id}-what` : `${uid}-${p.id}-what`}
            onclick={() => pickProvider(p.id)}
          >
            <span class="radio" aria-hidden="true"></span>
            <span class="opt-text">
              <span class="opt-label">
                <span id={`${uid}-${p.id}`}>{p.label}</span>
                {#if was}<span class="pill" id={`${uid}-${p.id}-was`}>Was</span>{/if}
              </span>
              <span class="opt-what" id={`${uid}-${p.id}-what`}>{p.what}</span>
            </span>
          </button>
        {/each}
      </div>
      {#if form.fieldErrors['chat.model.provider']}<p class="field-error" role="alert">{form.fieldErrors['chat.model.provider']}</p>{/if}

      <Field
        {form}
        name="chat.model.model"
        label="Model name"
        hint={model && form.isChanged('chat.model.provider') && d['chat.model.model'] === ''
          ? `${form.base['chat.model.model']} was a name ${providerName(form.base['chat.model.provider'])} knows. Name the model ${providerName(provider)} should answer with.`
          : ''}
      >
        {#snippet children(id)}
          <input
            {id}
            class="wide"
            required
            autocomplete="off"
            spellcheck="false"
            placeholder={provider === 'anthropic' ? 'claude-haiku-4-5' : provider === 'openai' ? 'gpt-4o-mini' : 'llama3.1:8b'}
            value={d['chat.model.model']}
            oninput={(e) => form.set('chat.model.model', e.currentTarget.value)}
          />
        {/snippet}
      </Field>

      <Field
        {form}
        name="chat.model.base_url"
        label="Address"
        hint={provider === 'openai-compatible'
          ? 'The server’s OpenAI-style API, such as http://127.0.0.1:11434/v1 for Ollama on this machine.'
          : `Leave empty for ${providerName(provider)}’s own API.`}
      >
        {#snippet children(id)}
          <input
            {id}
            class="wide"
            type="url"
            autocomplete="off"
            spellcheck="false"
            required={provider === 'openai-compatible'}
            placeholder={provider === 'openai-compatible' ? 'http://127.0.0.1:11434/v1' : 'Default'}
            value={d['chat.model.base_url']}
            oninput={(e) => form.set('chat.model.base_url', e.currentTarget.value.trim())}
          />
        {/snippet}
      </Field>

      <Field {form} name="chat.model.local" label="On your network?" show={shownLocalChoice}>
        {#snippet children()}
          <span
            class="units"
            role="radiogroup"
            aria-label="On your network?"
            tabindex="-1"
            onkeydown={(e) => arrows(e, LOCAL_CHOICES.map((c) => c.value), d['chat.model.local'], (v) => form.set('chat.model.local', v))}
          >
            {#each LOCAL_CHOICES as c (c.id)}
              <button
                type="button"
                role="radio"
                tabindex={d['chat.model.local'] === c.value ? 0 : -1}
                aria-checked={d['chat.model.local'] === c.value}
                class:on={d['chat.model.local'] === c.value}
                onclick={() => form.set('chat.model.local', c.value)}
              >{c.label}</button>
            {/each}
          </span>
          {#if d['chat.model.local'] === null}
            <p class="hint">Automatic: only another OpenAI-style server at localhost or a private address counts as local.</p>
          {/if}
          <p class="hint local-now">{localWords(local)}</p>
        {/snippet}
      </Field>

      <Field {form} name={KEY} label="API key">
        {#snippet children(id)}
          {#if clearing}
            <div class="key-row">
              <span class="pill warn">Removed when you save</span>
              <button type="button" class="btn" onclick={keepKey}>Keep the key</button>
            </div>
          {:else if keySet && !replacing && !moved}
            <div class="key-row">
              <span class="pill ok"><SettingsIcon name="check" size={14} />Saved</span>
              <button type="button" class="btn" onclick={() => (replacing = true)}>Replace</button>
              <button type="button" class="btn danger" onclick={clearKey}>Remove</button>
            </div>
            <p class="hint">The key is never shown. Replace and Remove wait for Save like any other change.</p>
          {:else}
            {#if moved}
              <div class="key-row">
                <span class="pill warn">Must be sent again</span>
              </div>
            {/if}
            <div class="key-row">
              <!-- svelte-ignore a11y_autofocus -->
              <input
                {id}
                class="key-in"
                type="password"
                autocomplete="new-password"
                spellcheck="false"
                {required}
                autofocus={replacing}
                placeholder={keySet ? 'The new key' : 'Paste the key'}
                value={keyText}
                oninput={(e) => typeKey(e.currentTarget.value)}
              />
              {#if keySet && !moved}
                <button type="button" class="btn text" onclick={cancelReplace}>Keep the saved one</button>
              {/if}
              {#if keySet}
                <button type="button" class="btn danger" onclick={clearKey}>Remove it</button>
              {/if}
            </div>
            {#if moved}
              <p class="hint warn-hint">
                A saved key is never sent to a new provider or address by itself. Type it again to send it there, or
                remove it.
              </p>
            {:else if !keySet}
              <p class="hint">
                {hosted ? `${providerName(provider)} needs one.` : 'Most servers on your own network need none.'} It is
                never shown again once saved.
              </p>
            {/if}
          {/if}
          {#if keyDropped}
            <p class="hint warn-hint" role="status">
              The provider or address changed in the file, so the key you typed was not kept. Type it again if it is
              meant for the model as it is now.
            </p>
          {/if}
        {/snippet}
      </Field>

      <p class="hint">Changing who runs the model, or where it is, asks you first: conversations and what the tools return would go somewhere new.</p>

      {#if adding}
        <button type="button" class="btn text self-start" onclick={undoModelEdits}>Don't add a model</button>
      {:else}
        <button type="button" class="btn danger self-start" onclick={removeModel}>Remove the model</button>
      {/if}
    {/if}
  </div>

  <div class="settings-block">
    <div class="block-head"><h3 class="block-title">What it's allowed to do</h3></div>
    {#if prefs.showKeys}<code class="config-key">chat.max_risk</code>{/if}
    <div class="locked">
      <SettingsIcon name="lock" size={18} />
      <div>
        <p><strong>Up to {maxRisk}.</strong> {riskWords(maxRisk, 'People on the list')}</p>
        <p class="why">
          Changed only in the config file, as <code>chat.max_risk</code>, by someone at the machine. From here it would let
          whoever holds the dashboard token widen what a Telegram message can do.
        </p>
      </div>
    </div>
  </div>

  <div class="settings-block">
    {#if ctx.editable}
      <div class="switch-head">
        <Switch
          checked={d['chat.digest.at'] !== null}
          label="Daily summary"
          description="What changed and what needs attention, sent to everyone on the list"
          onchange={(on) => form.set('chat.digest.at', on ? (form.base['chat.digest.at'] ?? '08:00') : null)}
        />
        {#if form.isChanged('chat.digest.at')}<span class="tag">Changed</span>{/if}
      </div>
      {#if prefs.showKeys}<code class="config-key">chat.digest.at</code>{/if}
      {#if d['chat.digest.at'] !== null}
        <div class="at">
          <label for="chat-digest-at">At</label>
          <input
            id="chat-digest-at"
            type="time"
            required
            value={d['chat.digest.at']}
            oninput={(e) => form.set('chat.digest.at', e.currentTarget.value)}
          />
          <span class="unit">this machine's time</span>
        </div>
      {/if}
      {#if form.fieldErrors['chat.digest.at']}<p class="field-error" role="alert">{form.fieldErrors['chat.digest.at']}</p>{/if}
    {:else}
      <Field label="Daily summary" readonly display={chat.digest ? `At ${chat.digest.at}, this machine's time` : 'Off'} />
    {/if}
  </div>

  <div class="settings-block">
    <Field
      {form}
      name="chat.audit_log"
      label="Audit log"
      readonly={!ctx.editable}
      display={chat.audit_log || `${chat.audit_log_path} (the default)`}
      show={(v) => v || 'the default'}
      hint="Every request to the chat is written here. A .jsonl file inside ~/.homebutler; leave it empty for the default."
    >
      {#snippet children(id)}
        <input
          {id}
          class="wide"
          autocomplete="off"
          spellcheck="false"
          placeholder={chat.audit_log_path || '~/.homebutler/chat/audit.jsonl'}
          value={d['chat.audit_log']}
          oninput={(e) => form.set('chat.audit_log', e.currentTarget.value.trim())}
        />
      {/snippet}
    </Field>
  </div>
{/snippet}

{#if ctx.editable}
  <form class="chat" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Watch and the chat pick it up when they next start." />
  </form>
{:else}
  <div class="chat">{@render fields()}</div>
{/if}

<SectionConfirm {form} {plain} />

<style>
  .chat {
    display: flex;
    flex-direction: column;
    gap: 12px;
    min-width: 0;
  }

  /* What keeps the chat from starting, in the server's words. */
  .problems {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 16px 18px;
    border-radius: var(--radius);
    background: var(--warn-weak);
  }

  .p-head {
    display: flex;
    align-items: center;
    gap: 8px;
    color: var(--warn-text);
    font-size: 16px;
  }

  .problem + .problem {
    padding-top: 8px;
    border-top: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
  }

  .p-msg {
    font-size: 15px;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .p-hint,
  .p-note {
    font-size: 14px;
    color: var(--text-2);
  }

  .p-note {
    font-size: 13px;
  }

  .p-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
    margin-top: 4px;
  }

  .p-btn {
    min-height: 44px;
    background: var(--card);
    color: var(--text);
  }

  .p-alt {
    min-height: 44px;
    color: var(--text);
  }

  .p-staged {
    font-size: 14px;
    font-weight: 600;
    color: var(--text);
  }

  .config-key {
    align-self: flex-start;
    padding: 0;
    background: none;
    font-size: 12px;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .switch-head,
  .block-head {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .switch-head :global(.switch-row) {
    flex: 1;
  }

  .block-title {
    font-size: 15px;
    font-weight: 700;
  }

  .tag {
    flex: none;
    font-size: 12px;
    font-weight: 700;
    color: var(--accent-text);
    background: var(--accent-weak);
    padding: 2px 8px;
    border-radius: 999px;
  }

  .field-error {
    font-size: 14px;
    color: var(--bad-text);
  }

  .plain {
    font-size: 15px;
    color: var(--text-2);
  }

  .self-start {
    align-self: flex-start;
    min-height: 44px;
  }

  /* People */
  .people {
    list-style: none;
    display: flex;
    flex-direction: column;
  }

  .people li {
    display: flex;
    align-items: center;
    gap: 12px;
    min-height: 52px;
    border-bottom: 1px solid var(--line);
  }

  .people li.none {
    font-size: 14px;
    color: var(--text-3);
  }

  .people li.removed .num {
    color: var(--text-3);
    text-decoration: line-through;
  }

  .people li.removed .pill {
    text-decoration: none;
  }

  .ic {
    display: grid;
    place-items: center;
    flex: none;
    width: 34px;
    height: 34px;
    border-radius: 10px;
    background: var(--bg);
    color: var(--text-2);
  }

  .ic.new {
    background: var(--accent-weak);
    color: var(--accent-text);
  }

  .grow {
    flex: 1;
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    font-size: 16px;
    font-variant-numeric: tabular-nums;
  }

  .row-btn {
    min-height: 44px;
    min-width: 44px;
  }

  .add-row,
  .key-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
  }

  .add-row input {
    flex: 1 1 180px;
    min-height: 44px;
  }

  .btn.add {
    min-height: 44px;
    background: var(--accent-weak);
    color: var(--accent-text);
  }

  .wide {
    width: 100%;
    min-height: 44px;
  }

  .key-in {
    flex: 1 1 220px;
    min-height: 44px;
  }

  .key-row .btn {
    min-height: 44px;
  }

  .local-now {
    color: var(--text-2);
  }

  .warn-hint {
    color: var(--warn-text);
  }

  /* Providers */
  .opts {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .opt {
    display: flex;
    align-items: flex-start;
    gap: 12px;
    width: 100%;
    padding: 12px 14px;
    border: 1.5px solid var(--line);
    border-radius: 14px;
    background: var(--card);
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }

  .opt.on {
    border-color: var(--accent);
    background: var(--accent-weak);
  }

  .radio {
    flex: none;
    width: 20px;
    height: 20px;
    margin-top: 2px;
    border-radius: 50%;
    border: 2px solid var(--field-line);
    background: var(--card);
  }

  .opt.on .radio {
    border-color: var(--accent-strong);
    box-shadow: inset 0 0 0 4px var(--card);
    background: var(--accent-strong);
  }

  .opt-text {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .opt-label {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 15px;
    font-weight: 700;
  }

  .opt-what {
    font-size: 14px;
    color: var(--text-2);
  }

  .units {
    display: inline-flex;
    align-self: flex-start;
    padding: 3px;
    border-radius: 999px;
    background: var(--field);
  }

  .units button {
    min-width: 44px;
    min-height: 44px;
    padding: 0 14px;
    border: 0;
    border-radius: 999px;
    background: none;
    color: var(--text-2);
    font: inherit;
    font-size: 15px;
    font-weight: 600;
    cursor: pointer;
  }

  .units button.on {
    background: var(--card);
    color: var(--text);
    box-shadow: var(--shadow-tab);
  }

  /* max_risk */
  .locked {
    display: flex;
    gap: 10px;
    align-items: flex-start;
    padding: 12px 14px;
    border-radius: var(--radius-s);
    background: var(--bg);
    font-size: 14px;
    line-height: 1.5;
    color: var(--text);
  }

  .locked :global(svg) {
    flex: none;
    margin-top: 2px;
    color: var(--text-2);
  }

  .why {
    margin-top: 4px;
    color: var(--text-2);
  }

  /* Digest */
  .at {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
    font-size: 15px;
  }

  .at label {
    font-weight: 600;
  }

  .at input {
    min-height: 44px;
  }

  .unit {
    color: var(--text-3);
  }

  .staged {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 10px;
    padding: 12px 14px;
    border-radius: var(--radius-s);
    background: var(--bad-weak);
    font-size: 15px;
  }

  .staged .btn {
    min-height: 44px;
    background: var(--card);
    color: var(--text);
  }

</style>
