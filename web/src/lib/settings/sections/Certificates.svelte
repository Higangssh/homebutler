<script>
  import { saveDoctorSettings } from '../../api.js';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import SettingsIcon from '../SettingsIcon.svelte';
  import { SectionForm } from '../form.svelte.js';
  import { reportUnsaved } from '../../nav.svelte.js';
  import { cleanCertificate } from '../checks.js';

  let { section, ctx } = $props();

  const KEY = 'certificates';

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => ({ [KEY]: [...(config.doctor?.certificates ?? [])] }),
    // The list is sent whole, the way the server takes it: it replaces what
    // the file has, and an empty list removes the key.
    send: (changes, { revision }) => saveDoctorSettings(revision, { certificates: changes[KEY] }),
  });

  const list = $derived(form.draft[KEY] ?? []);
  const proxmox = $derived((ctx.config.proxmox ?? []).map((e) => e.name));

  let adding = $state('');
  let addError = $state('');

  // A host typed into the box and not added yet is unsaved too: leaving the
  // section asks, as it does for anything in the dock.
  const typedSource = $derived(`typed:${section.id}`);
  $effect(() => {
    reportUnsaved(typedSource, section.id, section.title, cleanCertificate(adding) ? 1 : 0);
  });
  $effect(() => () => reportUnsaved(typedSource, section.id, section.title, 0));

  function add(event) {
    event?.preventDefault();
    const entry = cleanCertificate(adding);
    if (!entry) return;
    if (list.includes(entry)) {
      addError = `${entry} is already in the list.`;
      return;
    }
    form.set(KEY, [...list, entry]);
    adding = '';
    addError = '';
  }

  function remove(index) {
    form.set(
      KEY,
      list.filter((_, i) => i !== index)
    );
  }

  function onKey(event) {
    // Enter in the add box adds the entry rather than saving the section.
    if (event.key === 'Enter') {
      event.preventDefault();
      add();
    }
  }

  const isNew = (entry) => !(form.base[KEY] ?? []).includes(entry);
  // A refusal about the list as a whole, rather than one entry in it.
  const listError = $derived(form.errorKey === KEY ? form.error : '');

  function submit(event) {
    event.preventDefault();
    form.save();
  }
</script>

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

{#snippet fields()}
  <div class="settings-block">
    <Field
      label="Hosts whose certificate doctor reads"
      configKey={KEY}
      changed={form.isChanged(KEY)}
      error={listError}
      readonly={!ctx.editable}
      display={(ctx.config.doctor?.certificates ?? []).join(', ') || 'None listed'}
    >
      {#snippet children(id)}
        {#if list.length}
          <ul class="items">
            {#each list as entry, i (i)}
              {@const refused = form.errorFor(`${KEY}[${i}]`)}
              <li class:refused>
                <div class="item">
                  <code class="host">{entry}</code>
                  {#if isNew(entry)}<span class="tag">New</span>{/if}
                  <button type="button" class="btn text remove" aria-label={`Remove ${entry}`} onclick={() => remove(i)}>Remove</button>
                </div>
                {#if refused}
                  <p class="item-error" role="alert"><SettingsIcon name="warn" size={16} /><span>{refused}</span></p>
                {/if}
              </li>
            {/each}
          </ul>
        {:else}
          <p class="empty">None listed.</p>
        {/if}

        <div class="add">
          <input
            {id}
            autocomplete="off"
            spellcheck="false"
            autocapitalize="off"
            placeholder="host:port"
            aria-label="Host to add"
            bind:value={adding}
            onkeydown={onKey}
            oninput={() => (addError = '')}
          />
          <button type="button" class="btn" onclick={add} disabled={!cleanCertificate(adding)}>Add</button>
        </div>
        {#if addError}<p class="item-error" role="alert"><SettingsIcon name="warn" size={16} /><span>{addError}</span></p>{/if}
      {/snippet}
    </Field>

    <p class="block-lede">
      <code>host:port</code>, or a host alone for port 443. doctor warns when a certificate has less than 14 days left, and
      fails when it has expired.
      {#if proxmox.length}
        {proxmox.length === 1 ? `The Proxmox endpoint ${proxmox[0]} is` : `The Proxmox endpoints ${proxmox.join(', ')} are`}
        checked too, without being listed here.
      {/if}
    </p>
  </div>
{/snippet}

{#if ctx.editable}
  <form class="checks" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Used by the next doctor run." />
  </form>
{:else}
  <div class="checks">{@render fields()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .checks {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .items {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
  }

  .items li {
    border-bottom: 1px solid var(--line);
    padding: 4px 0;
  }

  .items li:last-child {
    border-bottom: 0;
  }

  .item {
    display: flex;
    align-items: center;
    gap: 8px;
    min-height: 44px;
  }

  .host {
    flex: 1 1 auto;
    min-width: 0;
    overflow-wrap: anywhere;
    font-size: 15px;
    background: none;
    padding: 0;
  }

  .tag {
    font-size: 12px;
    font-weight: 700;
    color: var(--accent-text);
    background: var(--accent-weak);
    padding: 2px 8px;
    border-radius: 999px;
  }

  .remove {
    min-height: 44px;
    color: var(--bad-text);
  }

  .item-error {
    display: flex;
    gap: 6px;
    align-items: flex-start;
    font-size: 14px;
    line-height: 1.45;
    color: var(--bad-text);
    padding-bottom: 6px;
    overflow-wrap: anywhere;
  }

  .item-error :global(svg) {
    flex: none;
    margin-top: 2px;
  }

  .refused .host {
    color: var(--bad-text);
  }

  .add {
    display: flex;
    gap: 8px;
  }

  .add input {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 44px;
    font-family: var(--mono);
  }

  .add .btn {
    min-height: 44px;
  }

  .empty {
    font-size: 15px;
    color: var(--text-2);
  }

  .block-lede {
    font-size: 14px;
    line-height: 1.5;
    color: var(--text-2);
  }
</style>
