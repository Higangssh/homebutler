<script>
  import { prefs } from './prefs.svelte.js';
  import SettingsIcon from './SettingsIcon.svelte';

  // One setting: a plain-words label, the config key under it when "Show
  // config keys" is on, the control, and whatever the last save said about
  // it. Read-only, the value is shown as text rather than a disabled input:
  // a greyed-out box reads as "you could change this if you found the right
  // button", and there is no such button.
  //
  // With `form` and `name`, the changed mark, the server's error and the
  // "also changed on disk" flag come from the SectionForm; without them the
  // caller passes `changed` and `error` itself, and `diskNote` for the "also
  // changed on disk" sentence. `labelFor` is false when the control is a
  // group (radio rows, a switch) that names itself, so the label does not
  // point at something a label cannot be for.
  let {
    label,
    name = '',
    configKey = '',
    hint = '',
    form = null,
    changed = false,
    error = '',
    diskNote = '',
    labelFor = true,
    readonly = false,
    display = '',
    show = (v) => String(v ?? ''),
    children,
  } = $props();

  const key = $derived(configKey || name);
  const id = $derived(`field-${(name || label).replace(/[^a-zA-Z0-9_-]/g, '-')}`);
  const isChanged = $derived(form && name ? form.isChanged(name) : changed);
  const message = $derived(form && name ? form.fieldErrors[name] || '' : error);
  const disk = $derived(form && name && name in form.onDisk ? { value: form.onDisk[name], yours: form.draft[name] } : null);
</script>

<div class="setting" class:has-error={message}>
  <div class="head">
    {#if labelFor && !readonly}
      <label class="q" for={id}>{label}</label>
    {:else}
      <span class="q">{label}</span>
    {/if}
    {#if isChanged && !readonly}<span class="tag">Changed</span>{/if}
    {#if disk || diskNote}<span class="tag warn">Changed on disk</span>{/if}
  </div>
  {#if prefs.showKeys && key}<code class="config-key">{key}</code>{/if}

  {#if readonly}
    <p class="value">{display}</p>
  {:else}
    {@render children?.(id)}
  {/if}

  {#if message}
    <p class="field-error" role="alert"><SettingsIcon name="warn" size={16} /><span>{message}</span></p>
  {/if}
  {#if disk}
    <p class="disk-flag">
      <SettingsIcon name="sync" size={16} />
      <span>Also changed on disk, to {show(disk.value)}. Yours ({show(disk.yours)}) is kept; check it before saving.</span>
    </p>
  {/if}
  {#if diskNote && !disk}
    <p class="disk-flag"><SettingsIcon name="sync" size={16} /><span>{diskNote}</span></p>
  {/if}
  {#if hint}<p class="hint">{hint}</p>{/if}
</div>

<style>
  .setting {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
  }

  .head {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px 8px;
  }

  .q {
    font-size: 15px;
    font-weight: 700;
    color: var(--text);
  }

  .tag {
    font-size: 12px;
    font-weight: 700;
    color: var(--accent-text);
    background: var(--accent-weak);
    padding: 2px 8px;
    border-radius: 999px;
  }

  .tag.warn {
    color: var(--warn-text);
    background: var(--warn-weak);
  }

  .config-key {
    align-self: flex-start;
    margin-top: -4px;
    padding: 0;
    background: none;
    font-size: 12px;
    color: var(--text-2);
  }

  .value {
    font-size: 15px;
    font-weight: 600;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .field-error,
  .disk-flag {
    display: flex;
    gap: 6px;
    align-items: flex-start;
    font-size: 14px;
    line-height: 1.45;
  }

  .field-error {
    color: var(--bad-text);
  }

  .disk-flag {
    color: var(--warn-text);
    background: var(--warn-weak);
    border-radius: 10px;
    padding: 8px 10px;
  }

  .field-error :global(svg),
  .disk-flag :global(svg) {
    margin-top: 2px;
  }

  .has-error :global(input),
  .has-error :global(select) {
    border-color: var(--bad);
    box-shadow: 0 0 0 1px var(--bad);
  }
</style>
