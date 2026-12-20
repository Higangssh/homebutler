<script>
  import { saveBackupSettings } from '../../api.js';
  import { go } from '../../nav.svelte.js';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import Switch from '../Switch.svelte';
  import TrustDetails from '../TrustDetails.svelte';
  import { SectionForm } from '../form.svelte.js';
  import { SIZE_UNITS, backupBody, folderName, moveLead, splitSize } from '../checks.js';

  let { section, ctx } = $props();

  const DIR = 'backup.dir';
  const COUNT = 'backup.retention.max_archives';
  const BYTES = 'backup.retention.max_bytes';

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => ({
      [DIR]: config.backup?.dir ?? '',
      [COUNT]: config.backup?.retention?.max_archives ?? 0,
      [BYTES]: config.backup?.retention?.max_bytes ?? '',
    }),
    send: (changes, { revision, confirm }) => saveBackupSettings(revision, backupBody(changes), confirm),
    // Moving the folder while retention is on: the next backup deletes in
    // the new folder, so the folder's name is typed back.
    // What it says is worked out here, once, from what was sent, so an edit
    // made while the question is up cannot change it.
    typed: (changes, reasons) => {
      if (!(DIR in changes)) return null;
      const dir = String(changes[DIR] ?? '').trim();
      const retention = {
        max_archives: COUNT in changes ? changes[COUNT] : form.base[COUNT],
        max_bytes: BYTES in changes ? changes[BYTES] : form.base[BYTES],
      };
      return {
        lead: moveLead(dir, retention),
        body: `The archives in ${ctx.config.backup?.path || 'the current folder'} stay where they are and stop being counted.`,
        reasons,
        name: folderName(dir),
        label: 'Move backups to another folder',
        title: dir ? `Move backups to ${dir}?` : 'Move backups back to the default folder?',
        what: '',
        final: '',
        keepLabel: 'Keep the current folder',
        confirmLabel: 'Move and save',
        busyLabel: 'Saving…',
        children: moveDetails,
      };
    },
  });

  const backup = $derived(ctx.config.backup ?? {});
  // 0 is keep everything. An emptied box is not: it stays an empty,
  // required box, and nothing is saved until a number is in it.
  const keepAll = $derived(form.draft[COUNT] === 0);
  const noCap = $derived(String(form.draft[BYTES] ?? '').trim() === '');
  const size = $derived(splitSize(form.draft[BYTES]));
  // A cap written in a unit this form does not offer (KiB, plain bytes) is
  // edited as text, so it is not rewritten just by opening the section.
  const sizeAsText = $derived(!noCap && !size);

  let lastCount = 14;
  function setKeepAll(on) {
    if (on) {
      if (Number(form.draft[COUNT]) > 0) lastCount = Number(form.draft[COUNT]);
      form.set(COUNT, 0);
    } else {
      const was = Number(form.base[COUNT]);
      form.set(COUNT, was > 0 ? was : lastCount);
    }
  }

  function stepCount(by) {
    countHint = '';
    const n = Math.max(1, (Number(form.draft[COUNT]) || 0) + by);
    form.set(COUNT, n);
  }

  // Only the switch turns keeping everything on. A 0 typed on the way to
  // another number (deleting the 1 of 10) is not that: the box keeps it,
  // marked, and nothing is saved until it is 1 or more.
  let countHint = $state('');
  function typedCount(raw) {
    if (raw === '') {
      countHint = '';
      return;
    }
    const n = Number(raw);
    if (!Number.isInteger(n) || n < 1) {
      countHint = 'At least 1. To keep every archive, turn on Keep everything.';
      return;
    }
    countHint = '';
    form.set(COUNT, n);
  }

  let lastSize = '20GB';
  function setNoCap(on) {
    if (on) {
      if (!noCap) lastSize = form.draft[BYTES];
      form.set(BYTES, '');
    } else {
      form.set(BYTES, String(form.base[BYTES] ?? '').trim() || lastSize);
    }
  }

  function typedSize(n, unit) {
    // An emptied box is left to the browser's required check; writing ''
    // here would mean "no cap" and flip the switch under the cursor.
    if (n === '') return;
    form.set(BYTES, `${n}${unit}`);
  }

  const dirShown = (v) => v || `the default, ${backup.path || '~/.homebutler/backups'}`;

  function submit(event) {
    event.preventDefault();
    form.save();
  }

  function toBackupTab(event) {
    event.preventDefault();
    go('#backup');
  }
</script>

{#snippet moveDetails()}
  <TrustDetails
    lead={form.confirming?.typed?.lead ?? ''}
    body={form.confirming?.typed?.body ?? ''}
    reasons={form.confirming?.typed?.reasons ?? []}
  />
{/snippet}

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

{#snippet fields()}
  {#if backup.legacy_dir}
    <div class="settings-block legacy" role="note">
      <p>
        This folder comes from the older <code>backup_dir</code> key. Saving a folder here writes
        <code>backup.dir</code> and removes <code>backup_dir</code>, so clearing it later really goes back to the default.
      </p>
    </div>
  {/if}

  <div class="settings-block">
    <Field
      {form}
      name={DIR}
      label="Where backups go"
      readonly={!ctx.editable}
      display={dirShown(ctx.config.backup?.dir)}
      show={dirShown}
      hint="A full path to a folder of its own. Leave it empty for the default. Backups read this each time they run, so nothing needs restarting."
    >
      {#snippet children(id)}
        <input
          {id}
          class="path"
          autocomplete="off"
          spellcheck="false"
          placeholder={backup.path || '~/.homebutler/backups'}
          value={form.draft[DIR] ?? ''}
          oninput={(e) => form.set(DIR, e.currentTarget.value)}
        />
      {/snippet}
    </Field>
  </div>

  <div class="settings-block">
    <Field
      {form}
      name={COUNT}
      label="How many to keep"
      readonly={!ctx.editable}
      display={Number(ctx.config.backup?.retention?.max_archives) > 0
        ? `The newest ${ctx.config.backup.retention.max_archives} archives`
        : 'Every archive'}
      show={(v) => (Number(v) > 0 ? `${v} archives` : 'every archive')}
    >
      {#snippet children(id)}
        <Switch checked={keepAll} label="Keep everything" description="Never delete an archive by count" onchange={setKeepAll} />
        {#if !keepAll}
          <span class="row">
            <span class="stepper">
              <button type="button" class="step" aria-label="Fewer" onclick={() => stepCount(-1)}>−</button>
              <input
                {id}
                class="num-in"
                type="number"
                min="1"
                step="1"
                required
                aria-label="Archives to keep"
                value={form.draft[COUNT] ?? ''}
                oninput={(e) => typedCount(e.currentTarget.value)}
              />
              <button type="button" class="step" aria-label="More" onclick={() => stepCount(1)}>+</button>
            </span>
            <span class="lbl">newest archives</span>
          </span>
          {#if countHint}<p class="count-hint" role="alert">{countHint}</p>{/if}
        {/if}
      {/snippet}
    </Field>

    <Field
      {form}
      name={BYTES}
      label="Size cap"
      readonly={!ctx.editable}
      display={ctx.config.backup?.retention?.max_bytes || 'No cap'}
      show={(v) => v || 'no cap'}
    >
      {#snippet children(id)}
        <Switch checked={noCap} label="No size cap" description="Never delete an archive to stay under a size" onchange={setNoCap} />
        {#if sizeAsText}
          <input
            {id}
            class="size-text"
            autocomplete="off"
            spellcheck="false"
            value={form.draft[BYTES] ?? ''}
            oninput={(e) => form.set(BYTES, e.currentTarget.value)}
          />
        {:else if !noCap}
          <span class="row">
            <input
              {id}
              class="num-in solo"
              type="number"
              min="0"
              step="any"
              required
              aria-label="Size cap"
              value={size?.n ?? ''}
              oninput={(e) => typedSize(e.currentTarget.value, size?.unit ?? 'GB')}
            />
            <span class="units" role="radiogroup" aria-label="Size unit">
              {#each SIZE_UNITS as u}
                <button
                  type="button"
                  role="radio"
                  aria-checked={(size?.unit ?? 'GB') === u}
                  class:on={(size?.unit ?? 'GB') === u}
                  onclick={() => typedSize(size?.n ?? 20, u)}>{u}</button
                >
              {/each}
            </span>
          </span>
          <span class="lbl">The archives together stay under this size.</span>
        {/if}
      {/snippet}
    </Field>

    <p class="block-lede">
      {#if keepAll && noCap}
        Nothing is ever deleted; the folder grows until you clear it.
      {:else}
        The oldest archives are deleted first, after each backup. Retention deletes every <code>.tar.gz</code> in the
        folder, so homebutler refuses to turn it on over a folder that holds archives it did not write.
      {/if}
    </p>
    <a class="tab-link" href="#backup" onclick={toBackupTab}>See the archives in the Backup tab</a>
  </div>
{/snippet}

{#if ctx.editable}
  <form class="backup-settings" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Used by the next backup." />
  </form>
{:else}
  <div class="backup-settings">{@render fields()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .backup-settings {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .path,
  .size-text {
    width: 100%;
    min-height: 44px;
    font-family: var(--mono);
  }

  .row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .lbl {
    font-size: 15px;
    color: var(--text-2);
  }

  .stepper {
    display: inline-flex;
    align-items: stretch;
    border: 1px solid var(--field-line);
    border-radius: var(--radius-s);
    background: var(--field);
    overflow: hidden;
  }

  .step {
    width: 44px;
    min-height: 44px;
    border: 0;
    background: none;
    color: var(--text-2);
    font: inherit;
    font-size: 20px;
    cursor: pointer;
  }

  .num-in {
    width: 4.6rem;
    min-height: 44px;
    border: 0;
    border-inline: 1px solid var(--field-line);
    border-radius: 0;
    background: var(--card);
    text-align: center;
    font-weight: 600;
  }

  .num-in.solo {
    border: 1px solid var(--field-line);
    border-radius: var(--radius-s);
  }

  .units {
    display: inline-flex;
    padding: 3px;
    border-radius: 999px;
    background: var(--field);
  }

  .units button {
    min-width: 44px;
    min-height: 40px;
    padding: 0 12px;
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

  .block-lede {
    font-size: 14px;
    line-height: 1.5;
    color: var(--text-2);
  }

  .tab-link {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    min-height: 44px;
    color: var(--accent-text);
    text-decoration: none;
    font-weight: 600;
  }

  .count-hint {
    font-size: 14px;
    color: var(--bad-text);
  }

  .legacy p {
    font-size: 14px;
    line-height: 1.5;
  }
</style>
