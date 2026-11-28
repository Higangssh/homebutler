<script>
  import { onMount } from 'svelte';
  import { getWake, postWake } from './api.js';
  import Icon from './Icon.svelte';
  import ReadOnlyHint from './ReadOnlyHint.svelte';

  // Without a token the wake route is not registered, so the button answered
  // 404 — "no such endpoint" in place of the whole list. It is only offered
  // when it can work, the same rule every other action on this screen follows.
  let { canAct = false } = $props();

  let targets = $state([]);
  let error = $state('');
  let sendError = $state('');
  let waking = $state({});

  onMount(async () => {
    try {
      targets = await getWake();
    } catch (err) {
      error = err.message;
    }
  });

  async function sendWake(name) {
    waking[name] = true;
    waking = waking;
    sendError = '';
    try {
      await postWake(name);
      // Show success briefly
      setTimeout(() => {
        waking[name] = false;
        waking = waking;
      }, 2000);
    } catch (err) {
      waking[name] = false;
      waking = waking;
      // A failed send is about one device. It used to replace the list, which
      // took every other Wake button with it until the page was reloaded.
      sendError = `${name}: ${err.message}`;
    }
  }
</script>

<div class="card">
  <div class="card-header">
    <h2>Wake-on-LAN</h2>
    {#if targets.length > 0}
      <span class="sub">{targets.length} {targets.length === 1 ? 'device' : 'devices'}</span>
    {/if}
  </div>

  {#if error}
    <p class="error">{error}</p>
  {:else if targets.length === 0}
    <p class="empty">No WoL targets configured</p>
  {:else}
    <div class="list">
      {#each targets as t}
        <div class="row wake-row">
          <div class="grow">
            <div class="name">{t.name}</div>
            <div class="meta num mac">{t.mac}</div>
          </div>
          {#if canAct}
            <button
              type="button"
              class="btn primary wake-btn"
              class:sent={waking[t.name]}
              onclick={() => sendWake(t.name)}
              disabled={waking[t.name]}
              aria-label="Wake {t.name}"
            >
              {#if waking[t.name]}
                <Icon name="check" size={16} /> Sent
              {:else}
                Wake
              {/if}
            </button>
          {/if}
        </div>
      {/each}
    </div>
    {#if sendError}
      <p class="error send-error">{sendError}</p>
    {/if}
    {#if !canAct}
      <ReadOnlyHint action="wake a device" />
    {/if}
  {/if}
</div>

<style>
  .mac {
    font-family: var(--mono);
    font-size: 12px;
    letter-spacing: 0;
  }

  /* Sent is a state the button reports, so it takes the ok colours rather
     than staying the accent. */
  .wake-btn.sent,
  .wake-btn.sent:disabled {
    opacity: 1;
    background: var(--ok-weak);
    color: var(--ok-text);
  }

  .send-error {
    margin-top: 8px;
  }
</style>
