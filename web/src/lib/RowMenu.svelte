<script>
  import { tick } from 'svelte';

  // The "⋯" on a row: the actions that row has, behind one button, so a list
  // of twenty containers is not forty buttons — half of them a red Stop.
  //
  // It is a disclosure of ordinary buttons rather than an ARIA menu. Each item
  // keeps the accessible name it had as a button on the row ("Stop nginx"),
  // Tab moves through them, and the arrow keys do too. It is positioned fixed,
  // so a table that scrolls sideways does not clip it.
  // identity names what the items act on. If it changes while the menu is
  // open — the row was reused for another container — the menu closes rather
  // than offer the same buttons against something else.
  let { label = 'More actions', items = [], disabled = false, identity = '' } = $props();

  let open = $state(false);
  let trigger;
  let menu = $state();
  let place = $state('');
  const id = `menu-${Math.random().toString(36).slice(2, 9)}`;

  let openedFor = '';
  $effect(() => {
    if (open && identity !== openedFor) hide(false);
  });

  function position() {
    const rect = trigger.getBoundingClientRect();
    const right = document.documentElement.clientWidth - rect.right;
    // Upward when the row is near the bottom of the screen, so the items are
    // never below the fold where they cannot be seen being opened.
    const below = window.innerHeight - rect.bottom;
    place = below < 140
      ? `right:${right}px;bottom:${window.innerHeight - rect.top + 6}px`
      : `right:${right}px;top:${rect.bottom + 6}px`;
  }

  // It stays with its row when the page moves under it. Closing on scroll
  // instead closed it on the scroll that bringing the row into view causes.
  function follow() {
    if (open) position();
  }

  async function show() {
    position();
    openedFor = identity;
    open = true;
    await tick();
    menu?.querySelector('button:not(:disabled)')?.focus();
  }

  function hide(refocus = true) {
    if (!open) return;
    open = false;
    if (refocus) trigger?.focus();
  }

  function toggle() {
    if (open) hide();
    else show();
  }

  function choose(item) {
    hide();
    item.onselect?.();
  }

  function keydown(event) {
    const buttons = [...menu.querySelectorAll('button:not(:disabled)')];
    const at = buttons.indexOf(document.activeElement);
    if (event.key === 'Escape') {
      event.preventDefault();
      hide();
    } else if (event.key === 'ArrowDown') {
      event.preventDefault();
      buttons[(at + 1) % buttons.length]?.focus();
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      buttons[(at - 1 + buttons.length) % buttons.length]?.focus();
    } else if (event.key === 'Tab') {
      // Tab is left to the browser, which decides where it goes — Safari, by
      // default, skips buttons altogether. Once it has moved, a menu that no
      // longer holds focus closes, even when focus went nowhere focusout
      // could name.
      setTimeout(() => {
        const at = document.activeElement;
        if (!menu?.contains(at) && !trigger?.contains(at)) hide(false);
      });
    } else if (event.key === 'Home') {
      event.preventDefault();
      buttons[0]?.focus();
    } else if (event.key === 'End') {
      event.preventDefault();
      buttons[buttons.length - 1]?.focus();
    }
  }

  function outside(event) {
    if (!open) return;
    if (menu?.contains(event.target) || trigger?.contains(event.target)) return;
    hide(false);
  }

  // Focus moving to something else — Tab past the last item — closes it, the
  // way a click outside does. Only a move to a known element counts: WebKit
  // does not focus a button it clicks, so pressing an item there blurs to
  // nothing first, and closing on that removed the item before its click
  // arrived. Clicks outside are handled by the pointerdown above.
  function focusout(event) {
    const next = event.relatedTarget;
    if (!next || menu?.contains(next) || trigger?.contains(next)) return;
    hide(false);
  }
</script>

<svelte:window onpointerdown={outside} onresize={follow} onscroll={follow} />

<span class="holder">
  <button
    bind:this={trigger}
    type="button"
    class="btn more"
    aria-label={label}
    title={label}
    aria-expanded={open}
    aria-controls={open ? id : undefined}
    {disabled}
    onclick={toggle}
  >
    <svg viewBox="0 0 20 20" width="18" height="18" aria-hidden="true" focusable="false">
      <circle cx="4.5" cy="10" r="1.6" />
      <circle cx="10" cy="10" r="1.6" />
      <circle cx="15.5" cy="10" r="1.6" />
    </svg>
  </button>
  {#if open}
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="pop" {id} style={place} bind:this={menu} onkeydown={keydown} onfocusout={focusout}>
      {#each items as item}
        <button
          type="button"
          class="item"
          class:danger={item.danger}
          aria-label={item.ariaLabel ?? item.label}
          disabled={item.disabled}
          onclick={() => choose(item)}
        >{item.label}</button>
      {/each}
    </div>
  {/if}
</span>

<style>
  .holder {
    display: inline-flex;
    flex: none;
  }

  .more {
    width: 40px;
    padding: 0;
  }

  .more svg {
    fill: currentColor;
  }

  .pop {
    position: fixed;
    z-index: 40;
    min-width: 168px;
    padding: 6px;
    border-radius: 14px;
    background: var(--card);
    box-shadow: var(--shadow-pop);
    display: flex;
    flex-direction: column;
  }

  .item {
    display: block;
    width: 100%;
    min-height: 40px;
    padding: 10px 12px;
    border: 0;
    border-radius: 10px;
    background: transparent;
    color: var(--text);
    font: inherit;
    font-size: 15px;
    font-weight: 600;
    text-align: left;
    cursor: pointer;
  }

  .item:hover:not(:disabled),
  .item:focus-visible {
    background: var(--bg);
  }

  .item:focus-visible {
    outline-offset: -2px;
  }

  .item.danger {
    color: var(--bad-text);
  }

  .item:disabled {
    opacity: 0.5;
    cursor: default;
  }

  @media (pointer: coarse) {
    .more {
      width: 44px;
    }

    .item {
      min-height: 44px;
    }
  }
</style>
