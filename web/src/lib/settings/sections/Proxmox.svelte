<script>
  import { saveProxmox } from '../../api.js';
  import { reportUnsaved } from '../../nav.svelte.js';
  import ProxmoxSettingsCard from '../../ProxmoxSettingsCard.svelte';
  import DurationInput from '../DurationInput.svelte';
  import { words } from '../duration.js';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import Switch from '../Switch.svelte';
  import TrustDetails from '../TrustDetails.svelte';
  import { SectionForm } from '../form.svelte.js';
  import {
    fingerprintGroups,
    isFingerprint,
    shortFingerprint,
    tlsBody,
    tlsKey,
    tlsMode,
    tlsOf,
    tlsOverridden,
    tlsSentence,
    tlsValues,
    trustPrompt,
  } from '../checks.js';

  // Two ways of saving live here. The endpoint card came over from the
  // Config tab as it was: address and tokens, one endpoint at a time, each
  // with its own Save, because a token is sent with the address it is for.
  // How each endpoint's certificate is checked saves through the dock, every
  // endpoint's in one request, sending only the keys that changed.
  let { section, ctx } = $props();

  const UNITS = ['s', 'm'];
  // internal/proxmox/client.go's defaultTimeout.
  const DEFAULT_TIMEOUT = '10s';

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => tlsValues(config.proxmox),
    send: (changes, { revision, confirm }) => saveProxmox(revision, tlsBody(changes), confirm),
    typed: (changes) => {
      const p = trustPrompt(changes, form.base);
      if (!p) return null;
      if (p.kind === 'pin') {
        return {
          name: p.type,
          typeLabel: 'the last 8 characters',
          label: `Trust a new certificate for ${p.endpoint}`,
          title: `Trust a new certificate for ${p.endpoint}?`,
          what: '',
          final: '',
          keepLabel: "Don't trust it",
          confirmLabel: 'Trust and save',
          busyLabel: 'Saving…',
          children: pinDetails,
        };
      }
      const mode = tlsMode(p.tls);
      return {
        name: p.type,
        label: `Change how ${p.endpoint}'s certificate is checked`,
        title:
          mode === 'skip'
            ? `Stop checking ${p.endpoint}'s certificate?`
            : mode === 'ca'
              ? `Trust a new CA for ${p.endpoint}?`
              : `Change how ${p.endpoint}'s certificate is checked?`,
        what: '',
        final: '',
        keepLabel: 'Keep it as it is',
        confirmLabel: mode === 'skip' ? 'Stop checking and save' : 'Trust and save',
        busyLabel: 'Saving…',
        children: nameDetails,
      };
    },
  });

  const endpoints = $derived(ctx.config.proxmox ?? []);
  const prompt = $derived(form.confirming ? trustPrompt(form.changes(), form.base) : null);

  function hostOf(name) {
    const e = endpoints.find((x) => x.name === name);
    return e ? `${e.host}${e.port ? `:${e.port}` : ''}` : 'its address';
  }

  function nameLead(p) {
    switch (tlsMode(p.tls)) {
      case 'skip':
        return `The API token will go to whatever answers at ${hostOf(p.endpoint)}, without checking its certificate.`;
      case 'ca':
        return `The API token will go to any machine with a certificate the CA in ${p.tls.ca_file} signed.`;
      default:
        return '';
    }
  }

  // An endpoint whose TLS keys are edited here.
  const editedNames = $derived(
    new Set(endpoints.filter((e) => ['fingerprint', 'ca_file', 'insecure'].some((f) => form.isChanged(tlsKey(e.name, f)))).map((e) => e.name))
  );

  const show = {
    fingerprint: (v) => (v ? shortFingerprint(v) : 'no pin'),
    ca_file: (v) => v || 'no CA file',
    insecure: (v) => (v ? 'on' : 'off'),
    timeout: (v) => (v ? words(v, UNITS) : `the default, ${words(DEFAULT_TIMEOUT, UNITS)}`),
  };

  // The card's saves move the revision on; the dock's form takes the file
  // as it now is, keeping anything typed here.
  async function cardSaved(_revision, result) {
    await ctx.saved(section.id, result);
    await form.reloadKeep();
  }

  const cardSource = $derived(`card:${section.id}`);
  function cardDirty(on) {
    reportUnsaved(cardSource, section.id, section.title, on ? -1 : 0);
  }
  $effect(() => () => reportUnsaved(cardSource, section.id, section.title, 0));

  function submit(event) {
    event.preventDefault();
    form.save();
  }
</script>

{#snippet pinDetails()}
  <TrustDetails
    lead="The API token will go to whichever machine holds this certificate."
    body="Compare it with the fingerprint Proxmox shows for this node before you go on."
    fingerprint={prompt?.fingerprint ?? ''}
    reasons={form.confirming?.reasons ?? []}
  />
{/snippet}

{#snippet nameDetails()}
  <TrustDetails lead={prompt ? nameLead(prompt) : ''} reasons={form.confirming?.reasons ?? []} />
{/snippet}

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

<ProxmoxSettingsCard
  {endpoints}
  revision={ctx.config.revision ?? ''}
  editable={ctx.editable}
  onsaved={cardSaved}
  onreload={ctx.reload}
  ondirty={cardDirty}
/>

{#snippet tls(endpoint)}
  {@const name = endpoint.name}
  {@const fpKey = tlsKey(name, 'fingerprint')}
  {@const caKey = tlsKey(name, 'ca_file')}
  {@const skipKey = tlsKey(name, 'insecure')}
  {@const timeoutKey = tlsKey(name, 'timeout')}
  {@const onDisk = tlsOf(form.base, name)}
  {@const after = tlsOf(form.draft, name)}
  {@const edited = editedNames.has(name)}
  {@const overridden = tlsOverridden(after)}
  {@const mixedOnDisk = tlsOverridden(onDisk)}
  <div class="settings-block tls" data-endpoint={name}>
    <div class="tls-head">
      <h3>How {name}'s certificate is checked</h3>
      <p class="mode" class:warn={tlsMode(after) === 'skip'}>
        <strong>{edited ? 'After saving:' : 'Now:'}</strong>
        {tlsSentence(after)}
      </p>
      {#if !edited && (mixedOnDisk.insecure || mixedOnDisk.ca_file)}
        <!-- The file holds settings that contradict each other. Said as it
             is, rather than tidied: removing the one that wins changes what
             happens. -->
        <p class="mixed">
          Set in the file: {[onDisk.fingerprint && 'a pin', onDisk.ca_file && 'a CA file', onDisk.insecure && 'skip the check']
            .filter(Boolean)
            .join(', ')}.
          {#if mixedOnDisk.insecure}
            Removing the {onDisk.fingerprint ? 'pin' : 'CA file'}{onDisk.fingerprint && onDisk.ca_file ? ' and the CA file' : ''}
            while skip stays on would leave the certificate unchecked.
          {/if}
        </p>
      {/if}
    </div>

    <Field
      {form}
      name={fpKey}
      label="Pinned certificate"
      readonly={!ctx.editable}
      display={onDisk.fingerprint ? shortFingerprint(onDisk.fingerprint) : 'Not set'}
      show={show.fingerprint}
    >
      {#snippet children(id)}
        <div class="with-action">
          <input
            {id}
            class="mono"
            autocomplete="off"
            spellcheck="false"
            autocapitalize="off"
            placeholder="SHA-256, from the node's Certificates page"
            value={form.draft[fpKey] ?? ''}
            oninput={(e) => form.set(fpKey, e.currentTarget.value)}
          />
          {#if form.draft[fpKey]}
            <button type="button" class="btn text" onclick={() => form.set(fpKey, '')}>Remove</button>
          {/if}
        </div>
        {#if form.isChanged(fpKey) && isFingerprint(form.draft[fpKey])}
          <p class="fp-preview" aria-label="Fingerprint as entered">
            {#each fingerprintGroups(form.draft[fpKey]) as g}<span>{g}</span>{/each}
          </p>
        {/if}
      {/snippet}
    </Field>

    <Field
      {form}
      name={caKey}
      label="Certificate authority file"
      readonly={!ctx.editable}
      display={onDisk.ca_file || 'Not set'}
      show={show.ca_file}
      hint={overridden.ca_file ?? 'A PEM file on this machine. Only the CAs in it are trusted for this endpoint.'}
    >
      {#snippet children(id)}
        <div class="with-action">
          <input
            {id}
            class="mono"
            autocomplete="off"
            spellcheck="false"
            autocapitalize="off"
            placeholder="/etc/ssl/certs/pve-root-ca.pem"
            value={form.draft[caKey] ?? ''}
            oninput={(e) => form.set(caKey, e.currentTarget.value)}
          />
          {#if form.draft[caKey]}
            <button type="button" class="btn text" onclick={() => form.set(caKey, '')}>Remove</button>
          {/if}
        </div>
      {/snippet}
    </Field>

    <Field
      {form}
      name={skipKey}
      label="Skip the certificate check"
      readonly={!ctx.editable}
      display={onDisk.insecure ? (mixedOnDisk.insecure ? 'On, but not used' : 'On') : 'Off'}
      show={show.insecure}
    >
      {#snippet children()}
        <Switch
          checked={after.insecure}
          label="Accept any certificate"
          description={overridden.insecure ?? 'The API token goes to whatever answers at that address.'}
          onchange={(v) => form.set(skipKey, v)}
        />
      {/snippet}
    </Field>

    <Field
      {form}
      name={timeoutKey}
      label="Give up after"
      readonly={!ctx.editable}
      display={show.timeout(endpoint.timeout)}
      show={show.timeout}
    >
      {#snippet children(id)}
        <div class="ttl">
          <DurationInput
            {id}
            value={form.draft[timeoutKey] ?? ''}
            fallback={DEFAULT_TIMEOUT}
            units={UNITS}
            min={1}
            max={3600}
            label="Give up after"
            onchange={(v) => form.set(timeoutKey, v)}
          />
          {#if form.draft[timeoutKey]}
            <button type="button" class="btn text" onclick={() => form.set(timeoutKey, '')}>Use the default ({words(DEFAULT_TIMEOUT, UNITS)})</button>
          {:else}
            <span class="default">The default</span>
          {/if}
        </div>
      {/snippet}
    </Field>
  </div>
{/snippet}

{#snippet order()}
  <p class="order">
    Pin, CA file and skipping the check are separate settings, and saving sends only the ones you change. A pin is
    used first, then a CA file, then skipping the check; with none of them, the system's trusted CAs decide.
  </p>
{/snippet}

{#if endpoints.length}
  {#if ctx.editable}
    <form class="tls-form" onsubmit={submit}>
      {@render order()}
      {#each endpoints as endpoint (endpoint.name)}{@render tls(endpoint)}{/each}
      <SaveDock {form} section={section.id} title={section.title} note="Watch picks them up when it next starts." />
    </form>
  {:else}
    <div class="tls-form">
      {@render order()}
      {#each endpoints as endpoint (endpoint.name)}{@render tls(endpoint)}{/each}
    </div>
  {/if}
{/if}

<SectionConfirm {form} />

<style>
  .tls-form {
    display: flex;
    flex-direction: column;
    gap: 14px;
    margin-top: 14px;
  }

  .tls-head {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .tls-head h3 {
    font-size: 17px;
    font-weight: 700;
    overflow-wrap: anywhere;
  }

  .mode {
    font-size: 14px;
    line-height: 1.5;
    padding: 10px 12px;
    border-radius: 10px;
    background: var(--accent-weak);
    color: var(--text);
  }

  .mode.warn {
    background: var(--warn-weak);
  }

  .mixed {
    font-size: 14px;
    line-height: 1.5;
    color: var(--warn-text);
  }

  .with-action {
    display: flex;
    gap: 8px;
    align-items: center;
  }

  .with-action input {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 44px;
  }

  .with-action .btn,
  .ttl .btn {
    min-height: 44px;
    flex: none;
  }

  .mono {
    font-family: var(--mono);
  }

  .fp-preview {
    display: flex;
    flex-wrap: wrap;
    gap: 4px 14px;
    padding: 10px 12px;
    border-radius: 10px;
    background: var(--bg);
    font-family: var(--mono);
    font-size: 14px;
  }

  .order {
    font-size: 14px;
    line-height: 1.5;
    color: var(--text-2);
  }

  .ttl {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px 12px;
  }

  .default {
    font-size: 14px;
    color: var(--text-3);
  }


  .fp-preview span {
    white-space: nowrap;
  }
</style>
