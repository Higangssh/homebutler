<script>
  import { onMount } from 'svelte';

  // The frame the confirmation dialogs share: centred on a wide screen, a
  // sheet from the bottom on a phone, where a thumb reaches it.
  //
  // It renders where it is used rather than being moved to the end of the
  // document. A fixed position escapes the card around it already, and
  // keeping it in place means a test or a screen reader finds it beside the
  // thing it is asking about.
  let { label = '', busy = false, oncancel, children } = $props();

  let panel = $state();
  let layer = $state();

  // Focus goes back where it came from — the button that opened this — so a
  // keyboard user is not dropped at the top of the page after answering. Read
  // when the component is created, before anything in here takes focus.
  const opener = typeof document === 'undefined' ? null : document.activeElement;

  onMount(() => {
    const first = panel.querySelector('[autofocus]') ?? panel.querySelector('button:not(:disabled)');
    first?.focus();
    // The page behind does not scroll while this is open; on a phone it did,
    // under the sheet, with the thumb that was trying to reach the buttons.
    const overflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    // Everything outside the dialog is inert while it is open, so a screen
    // reader or a stray tap cannot reach the page behind the scrim. Only
    // what this set is unset again.
    const quieted = [];
    for (let el = layer; el && el.parentElement && el !== document.body; el = el.parentElement) {
      for (const sibling of el.parentElement.children) {
        if (sibling !== el && !sibling.inert) {
          sibling.inert = true;
          quieted.push(sibling);
        }
      }
    }
    return () => {
      for (const el of quieted) el.inert = false;
      document.body.style.overflow = overflow;
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
    };
  });

  // Pressing the confirming button disables it while the request runs, and a
  // disabled button lets go of focus. When the answer comes back and the
  // dialog is still open — the request failed — focus comes back into it.
  let wasBusy = false;
  $effect(() => {
    if (busy) {
      wasBusy = true;
    } else if (wasBusy && panel) {
      wasBusy = false;
      (panel.querySelector('button:not(:disabled)') ?? panel).focus();
    }
  });

  function focusable() {
    return [...panel.querySelectorAll('button, input, select, textarea, a[href]')].filter(
      (el) => !el.disabled
    );
  }

  function keydown(event) {
    if (event.key === 'Escape') {
      event.preventDefault();
      if (!busy) oncancel?.();
      return;
    }
    // Tab stays inside: the page behind is not something this is asking about.
    if (event.key === 'Tab') {
      const items = focusable();
      if (items.length === 0) return;
      const first = items[0];
      const last = items[items.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    }
  }
</script>

<div class="layer" bind:this={layer}>
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class="scrim" aria-hidden="true" onclick={() => !busy && oncancel?.()}></div>
  <div
    class="panel"
    role="alertdialog"
    aria-modal="true"
    aria-label={label}
    tabindex="-1"
    bind:this={panel}
    onkeydown={keydown}
  >
    {@render children?.()}
  </div>
</div>

<style>
  .layer {
    position: fixed;
    inset: 0;
    z-index: 50;
    display: grid;
    place-items: center;
    padding: 16px;
  }

  .scrim {
    position: absolute;
    inset: 0;
    background: var(--scrim);
    animation: fade 0.15s ease;
  }

  .panel {
    position: relative;
    width: 100%;
    max-width: 420px;
    max-height: calc(100vh - 32px);
    overflow-y: auto;
    background: var(--card);
    color: var(--text);
    border-radius: var(--radius);
    padding: 24px;
    box-shadow: var(--shadow-pop);
    animation: rise 0.18s ease;
  }

  .panel:focus {
    outline: none;
  }

  @media (max-width: 600px) {
    .layer {
      place-items: end stretch;
      padding: 0;
    }

    .panel {
      max-width: none;
      border-radius: var(--radius) var(--radius) 0 0;
      padding: 24px 20px calc(20px + env(safe-area-inset-bottom));
    }
  }

  @keyframes fade {
    from { opacity: 0; }
  }

  @keyframes rise {
    from { opacity: 0; transform: translateY(12px); }
  }
</style>
