<script>
  import SettingsIcon from './SettingsIcon.svelte';
  import { clearRestart, isPending, restart, restartHow } from './restart.svelte.js';

  // What the last save did, at the top of the section: that it is saved, what
  // it changed in the file besides the values themselves (the server's
  // notices), and, while it is true, that the running watch has not read it
  // yet and how to restart it on this install.
  //
  // section is the registry entry. result is { notices, restartNeeded } from
  // the last save made here, or null. The restart half does not depend on
  // it: a section saved earlier, from this browser, still says "not running
  // yet" after a reload, and so does one whose file the server says changed
  // after watch started.
  let { section, result = null, ondismiss } = $props();

  const pending = $derived(isPending(section));
  const how = $derived(restartHow(restart.service));
  const serverKnows = $derived(restart.server !== null);
  const needed = $derived(
    result?.restartNeeded?.length ? result.restartNeeded : restart.pending[section.id]?.needed ?? section.restarts ?? ['watch']
  );
  const cap = (s) => s.charAt(0).toUpperCase() + s.slice(1);
  const picksUp = $derived(
    needed.length === 1
      ? `${cap(needed[0])} picks this up when it next starts.`
      : `${cap(needed.join(' and '))} pick this up when they next start.`
  );
  const meanwhile = $derived(
    needed.length === 1 ? `Until then, the running ${needed[0]} uses the old settings.` : 'Until then, the running ones use the old settings.'
  );

  let copied = $state(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(how.command);
      copied = true;
      setTimeout(() => (copied = false), 1600);
    } catch {
      // The command is selectable on its own line; copying by hand still works.
    }
  }
</script>

{#if result || pending}
  <div class="result" class:pending role="status">
    <div class="head">
      {#if result}
        <span class="ok"><SettingsIcon name="check" size={18} /></span>
        <strong>Saved</strong>
      {/if}
      {#if pending}<span class="pill info">Not running yet</span>{/if}
      {#if result && !pending}
        <button type="button" class="btn text dismiss" onclick={() => ondismiss?.()}>Dismiss</button>
      {/if}
    </div>

    {#if pending}
      <p>{picksUp} {meanwhile}</p>

      {#if how.kind === 'none'}
        <p class="sub">Restart it where it runs</p>
        <p class="other">
          No watch service is installed here. If you started <code>homebutler watch start</code> yourself, stop it
          and start it again; in a container, restart the container. homebutler can't see that restart, so tell it when
          you have.
        </p>
      {:else}
        <p class="sub">Restart it with</p>
        <div class="cmd">
          <code>{how.command}</code>
          <button type="button" class="btn text copy" onclick={copy}>
            <SettingsIcon name="copy" size={16} />{copied ? 'Copied' : 'Copy'}
          </button>
        </div>
        {#if serverKnows}
          <p class="other">This goes away by itself once watch has restarted.</p>
        {:else if how.kind === 'launchd'}
          <p class="other">homebutler can't see when launchd restarts it, so tell it when you have.</p>
        {:else}
          <p class="other">homebutler can't tell from here whether it has restarted, so tell it when you have.</p>
        {/if}
      {/if}

      {#if !serverKnows}
        <button type="button" class="btn done" onclick={clearRestart}>I restarted it</button>
      {/if}
    {:else if result?.restartNeeded?.length}
      <p>{picksUp}</p>
    {/if}

    {#if result?.notices?.length}
      <p class="sub">What changed in the file</p>
      <ul class="notices">
        {#each result.notices as notice}
          <li>{notice}</li>
        {/each}
      </ul>
    {/if}
  </div>
{/if}

<style>
  .result {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 16px 18px;
    border: 1px solid var(--line);
    border-left: 4px solid var(--ok);
    border-radius: var(--radius);
    background: var(--card);
    font-size: 15px;
    color: var(--text);
  }

  .head {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    font-size: 16px;
  }

  .ok {
    display: inline-flex;
    color: var(--ok-text);
  }

  .dismiss {
    margin-left: auto;
    min-height: 36px;
  }

  .sub {
    margin-top: 6px;
    font-size: 13px;
    font-weight: 700;
    color: var(--text-2);
  }

  .cmd {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 4px 4px 12px;
    border-radius: 10px;
    background: var(--bg);
  }

  .cmd code {
    flex: 1;
    padding: 0;
    background: transparent;
    font-size: 13px;
    color: var(--text);
    overflow-wrap: anywhere;
    user-select: all;
  }

  .copy {
    color: var(--accent-text);
    min-height: 44px;
  }

  .other {
    font-size: 14px;
    color: var(--text-2);
  }

  .done {
    align-self: flex-start;
    min-height: 44px;
    margin-top: 4px;
    color: var(--text);
  }

  .notices {
    padding-left: 18px;
    font-size: 14px;
    color: var(--text-2);
  }
</style>
