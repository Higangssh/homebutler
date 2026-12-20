<script>
  import Sheet from '../Sheet.svelte';

  // The plain confirm tier for a settings save: the server answered that the
  // change needs `confirm: true`, and these are its reasons, as a list. One
  // press sends the same change again with confirm.
  //
  // Cancel is named for the outcome ("Don't add"), comes first and has the
  // focus, so Enter on an unread dialog does not confirm it. Cancelling leaves
  // the change staged in the dock.
  let {
    title = 'Save this change?',
    lede = 'homebutler asks first, because:',
    reasons = [],
    cancelLabel = "Don't save",
    confirmLabel = 'Save it',
    busy = false,
    onconfirm,
    oncancel,
  } = $props();
</script>

<Sheet label={title} {busy} {oncancel}>
  <h3 class="dialog-title">{title}</h3>
  <p class="dialog-body">{lede}</p>
  <ul class="reasons">
    {#each reasons as reason}
      <li>{reason}</li>
    {/each}
  </ul>
  <div class="dialog-actions">
    <!-- svelte-ignore a11y_autofocus -->
    <button type="button" class="btn" autofocus onclick={oncancel} disabled={busy}>{cancelLabel}</button>
    <button type="button" class="btn danger solid" onclick={onconfirm} disabled={busy}>
      {busy ? 'Saving…' : confirmLabel}
    </button>
  </div>
</Sheet>

<style>
  .reasons {
    list-style: none;
    margin-top: 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .reasons li {
    padding: 12px 14px;
    border-radius: var(--radius-s);
    background: var(--bg);
    font-size: 14px;
    line-height: 1.5;
    color: var(--text);
    overflow-wrap: anywhere;
  }
</style>
