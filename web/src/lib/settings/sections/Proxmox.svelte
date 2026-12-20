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
  import ConfirmByName from '../../ConfirmByName.svelte';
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
    parseTlsKey,
    trustSteps,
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
    // One typed question per endpoint whose trust changes, asked in turn.
    // They are worked out once, when the server asks, so an edit made while
    // the question is up cannot change what it shows.
    typed: (changes, reasons) => {
      const steps = trustSteps(changes, form.base, reasons);
      return steps.length ? { steps } : null;
    },
  });

  const endpoints = $derived(ctx.config.proxmox ?? []);

  // Which of the questions is up. confirm: true is sent only after the last.
  let step = $state(0);
  const steps = $derived(form.confirming?.typed?.steps ?? []);
  const current = $derived(steps[step] ?? null);
  $effect.pre(() => {
    // A new question from the server starts at its first endpoint.
    form.confirming;
    step = 0;
  });

  function confirmStep() {
    if (step < steps.length - 1) step += 1;
    else form.save(true);
  }

  function stepProps(p) {
    const last = step === steps.length - 1;
    const of = steps.length > 1 ? ` (${step + 1} of ${steps.length})` : '';
    if (p.kind === 'pin') {
      return {
        name: p.type,
        typeLabel: 'the last 8 characters',
        label: `Trust a new certificate for ${p.endpoint}`,
        title: `Trust a new certificate for ${p.endpoint}?${of}`,
        keepLabel: "Don't trust it",
        confirmLabel: last ? 'Trust and save' : 'Trust it, next endpoint',
      };
    }
    const mode = tlsMode(p.tls);
    return {
      name: p.type,
      label: `Change how ${p.endpoint}'s certificate is checked`,
      title:
        (mode === 'skip'
          ? `Stop checking ${p.endpoint}'s certificate?`
          : mode === 'ca'
            ? `Trust a CA file for ${p.endpoint}?`
            : `Change how ${p.endpoint}'s certificate is checked?`) + of,
      keepLabel: 'Keep it as it is',
      confirmLabel: last ? (mode === 'skip' ? 'Stop checking and save' : 'Trust and save') : 'Yes, next endpoint',
    };
  }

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
    const before = endpoints.map((e) => e.name);
    await ctx.saved(section.id, result);
    await form.reloadKeep();
    // An endpoint renamed or removed on the card takes its staged TLS edits
    // with it: to the new name, or away. Left under the old name they would
    // be a change nobody can see, aimed at an endpoint that is not there.
    const after = (ctx.config.proxmox ?? []).map((e) => e.name);
    const gone = before.filter((n) => !after.includes(n));
    if (!gone.length) return;
    const added = after.filter((n) => !before.includes(n));
    const to = gone.length === 1 && added.length === 1 ? added[0] : null;
    const next = {};
    for (const [key, value] of Object.entries(form.draft)) {
      const k = parseTlsKey(key);
      if (k && gone.includes(k.name)) {
        if (to) next[tlsKey(to, k.field)] = value;
        continue;
      }
      if (!(key in next)) next[key] = value;
    }
    form.draft = next;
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

{#snippet stepDetails()}
  {#if current}
    <TrustDetails
      lead={current.kind === 'pin' ? 'The API token will go to whichever machine holds this certificate.' : nameLead(current)}
      body={[
        current.kind === 'pin' ? 'Compare it with the fingerprint Proxmox shows for this node before you go on.' : '',
        current.newCA
          ? `The CA file ${current.newCA} is saved with it. ${current.kind === 'pin' ? 'It is not used while the pin is set, and decides if the pin is removed.' : ''}`
          : '',
        current.kind === 'pin' && current.newSkip
          ? 'Skip the certificate check is turned on with it. It is not used while the pin is set.'
          : '',
      ]
        .filter(Boolean)
        .join(' ')}
      fingerprint={current.kind === 'pin' ? current.fingerprint : ''}
      reasons={current.reasons}
    />
  {/if}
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

{#if current}
  {#key `${form.confirming?.reasons?.join()}:${step}`}
    <ConfirmByName
      {...stepProps(current)}
      what=""
      final=""
      busyLabel="Saving…"
      busy={form.status === 'saving'}
      onconfirm={confirmStep}
      oncancel={() => form.cancelConfirm()}
    >
      {@render stepDetails()}
    </ConfirmByName>
  {/key}
{:else}
  <SectionConfirm {form} />
{/if}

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
