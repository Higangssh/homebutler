<script>
  import { reportUnsaved } from '../nav.svelte.js';
  import SettingsIcon from './SettingsIcon.svelte';

  // The bar at the foot of a section that saves through a SectionForm. It is
  // there only while something has changed, says how many things, and is the
  // one place the save's outcome is told when it did not work: saving, the
  // server not answering, the file having moved on, a refused value.
  //
  // It sits inside the section's <form>, and Save is that form's submit
  // button, so the browser's own checks on the inputs (min, max, required)
  // still run before anything is sent.
  let { form, section, title, note = '' } = $props();

  const n = $derived(form.count);
  const changes = $derived(`${n} ${n === 1 ? 'change' : 'changes'}`);
  const shown = $derived(form.dirty || form.status === 'conflict');
  const bad = $derived(['network', 'noanswer', 'error'].includes(form.status));
  const fieldError = $derived(Object.keys(form.fieldErrors).length > 0);

  const source = $derived(`form:${section}`);
  $effect(() => {
    reportUnsaved(source, section, title, form.count);
  });
  $effect(() => () => reportUnsaved(source, section, title, 0));
</script>

{#if shown}
  <div
    class="dock"
    class:bad
    class:warn={form.status === 'conflict'}
    role="region"
    aria-label="Unsaved changes"
  >
    <div class="dock-in">
      {#if form.status === 'conflict'}
        <div class="grow" role="alert">
          <strong><SettingsIcon name="sync" size={18} /> The config changed since you opened this</strong>
          <span class="meta">The file was changed on disk, or serve restarted. Nothing was saved.</span>
          {#if form.error}<span class="meta">{form.error}</span>{/if}
        </div>
        <div class="buttons">
          <button type="button" class="btn big warn-btn" onclick={() => form.reloadKeep()}>Reload and keep my changes</button>
        </div>
      {:else if form.status === 'network' || form.status === 'noanswer'}
        <!-- The request went out and homebutler's answer never came back:
             the connection dropped, or a proxy answered instead. Whether it
             was saved is not known, so this does not say it was not. -->
        <div class="grow" role="alert">
          <strong><SettingsIcon name="offline" size={18} /> No answer came back</strong>
          <span class="meta">
            {form.status === 'noanswer' ? `Something in between answered ${form.error} instead of homebutler. ` : ''}It
            may or may not have been saved. Your {changes} {n === 1 ? 'is' : 'are'} still here.
          </span>
        </div>
        <div class="buttons">
          <button type="button" class="btn text big" onclick={() => form.discard()}>Discard</button>
          <button type="submit" class="btn primary big">Try again</button>
        </div>
      {:else if form.status === 'error'}
        <div class="grow" role="alert">
          <strong>{fieldError ? "Can't save yet" : 'Not saved'}</strong>
          <span class="meta">{fieldError ? 'Fix the marked field.' : form.error}</span>
        </div>
        <div class="buttons">
          <button type="button" class="btn text big" onclick={() => form.discard()}>Discard</button>
          <button type="submit" class="btn primary big">Save</button>
        </div>
      {:else}
        <div class="grow">
          <strong>{form.status === 'saving' ? changes : `${changes}, not saved`}</strong>
          <span class="meta">{form.status === 'saving' ? 'Saving…' : note}</span>
        </div>
        <div class="buttons">
          <button type="button" class="btn text big" onclick={() => form.discard()} disabled={form.status === 'saving'}>Discard</button>
          <button type="submit" class="btn primary big" disabled={form.status === 'saving'}>
            {#if form.status === 'saving'}<span class="spin" aria-hidden="true"></span> Saving…{:else}Save{/if}
          </button>
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .dock {
    position: sticky;
    bottom: 12px;
    z-index: 5;
    margin-top: 4px;
    background: var(--card);
    border: 1px solid var(--line);
    border-radius: 18px;
    box-shadow: 0 -6px 20px rgb(0 0 0 / 0.06), var(--shadow-tab);
  }

  .dock.bad {
    background: var(--bad-weak);
  }

  .dock.bad strong {
    color: var(--bad-text);
  }

  .dock.warn {
    background: var(--warn-weak);
  }

  .dock.warn strong {
    color: var(--warn-text);
  }

  .dock-in {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px 12px;
    padding: 12px 16px;
  }

  .grow {
    flex: 1 1 220px;
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  strong {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 16px;
  }

  .meta {
    font-size: 14px;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .buttons {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
  }

  .big {
    min-height: 48px;
    padding: 10px 22px;
    font-size: 16px;
  }

  .btn.text.big {
    color: var(--text);
  }

  .warn-btn {
    background: var(--card);
    color: var(--warn-text);
    border: 1.5px solid var(--warn);
    white-space: normal;
  }

  .spin {
    display: inline-block;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    border: 2px solid currentColor;
    border-right-color: transparent;
    animation: spin 0.8s linear infinite;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  @media (max-width: 600px) {
    .dock {
      bottom: 0;
      margin-inline: -16px;
      border-radius: 18px 18px 0 0;
      border-inline: 0;
    }

    .dock-in {
      padding: 12px 16px calc(14px + env(safe-area-inset-bottom));
    }

    .buttons {
      flex: 1 1 100%;
    }

    .buttons .btn {
      flex: 1;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .spin {
      animation: none;
    }
  }
</style>
