<script>
  import { onMount, tick } from 'svelte';
  import NotifyCard from '../../NotifyCard.svelte';
  import { go } from '../../nav.svelte.js';
  import { hashFor } from '../../route.js';
  import { endHandoff, handoffInto } from '../handoff.svelte.js';
  import CardSection from './CardSection.svelte';

  let { section, ctx } = $props();

  // Sent here from another section to set a channel up (Chat, for the
  // Telegram bot it answers through): say so, start at that channel, and go
  // back once a save of that channel went through.
  // svelte-ignore state_referenced_locally
  const trip = handoffInto(section.id);
  const CHANNEL_NAMES = { telegram: 'Telegram' };
  let root = $state();

  onMount(() => {
    if (!trip) return;
    tick().then(() => {
      const tile = [...(root?.querySelectorAll('.channel') ?? [])].find(
        (el) => el.querySelector('.channel-name')?.textContent.trim() === trip.channel
      );
      tile?.scrollIntoView?.({ block: 'center' });
      tile?.querySelector('input')?.focus({ preventScroll: true });
    });
    // Leaving any other way ends the trip.
    return () => {
      if (handoffInto(section.id)) endHandoff();
    };
  });

  function goBack(event) {
    event?.preventDefault();
    go(hashFor('settings', trip.from));
  }

  async function savedThen(saved, revision, result, channel) {
    await saved(revision, result);
    if (!trip || channel !== trip.channel) return;
    // The card re-reads what it holds after the reload; going before that
    // would find the saved channel still "unsaved" and ask about leaving it.
    await tick();
    goBack();
  }
</script>

{#if trip}
  <div class="trip" role="status">
    <p>
      Set up <strong>{CHANNEL_NAMES[trip.channel] ?? trip.channel}</strong> below and save it, and you'll be back in
      {trip.fromTitle}.
    </p>
    <a class="btn text" href={hashFor('settings', trip.from)} onclick={goBack}>Back to {trip.fromTitle}</a>
  </div>
{/if}

<div class="notify-root" bind:this={root}>
  <CardSection {section} {ctx}>
    {#snippet children({ saved, dirty })}
      <NotifyCard
        channels={ctx.config.notify ?? []}
        revision={ctx.config.revision ?? ''}
        editable={ctx.editable}
        onsaved={(revision, result, channel) => savedThen(saved, revision, result, channel)}
        onreload={ctx.reload}
        ondirty={dirty}
      />
    {/snippet}
  </CardSection>
</div>

<style>
  .notify-root {
    display: contents;
  }

  .trip {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px 12px;
    padding: 12px 16px;
    border-radius: var(--radius);
    background: var(--accent-weak);
    font-size: 15px;
  }

  .trip p {
    flex: 1 1 240px;
  }

  .trip .btn {
    min-height: 44px;
    color: var(--accent-text);
    text-decoration: none;
  }
</style>
