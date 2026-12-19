<script>
  import Sheet from './Sheet.svelte';

  // The third tier of #242: an action that nothing undoes.
  //
  // A click cannot say which thing the operator meant to lose, so this asks
  // for the name back. That is not friction for its own sake — it is the only
  // input that carries *which one*, and the server refuses anything else:
  // install_purge answers `send confirm_name="uptime-kuma"` and a wrong name
  // is a 400.
  //
  // The wording defaults to removing an app. A caller asking about a
  // different loss — a restore replaces data rather than deleting it — names
  // it, so the dialog never says "remove" about something it will not remove.
  let {
    name = '',
    what = '',
    busy = false,
    error = '',
    label = '',
    title = '',
    final = 'Nothing here brings it back.',
    confirmLabel = '',
    busyLabel = 'Removing…',
    keepLabel = 'Keep it',
    onconfirm,
    oncancel,
  } = $props();

  let typed = $state('');
  const matches = $derived(typed === name);

  function submit(event) {
    event.preventDefault();
    if (matches && !busy) onconfirm();
  }
</script>

<!-- The dialog role is on the frame, not the form: a form is not an
     interactive element and cannot carry one. -->
<Sheet label={label || `Permanently remove ${name}`} {busy} {oncancel}>
  <form onsubmit={submit}>
    <h3 class="dialog-title">{title || `Remove ${name} for good?`}</h3>
    <p class="dialog-body">{what}</p>
    <p class="dialog-body final">{final}</p>
    <label class="label typed" for="confirm-{name}">Type <strong>{name}</strong> to confirm</label>
    <!-- svelte-ignore a11y_autofocus -->
    <input
      id="confirm-{name}"
      autocomplete="off"
      autofocus
      spellcheck="false"
      bind:value={typed}
      placeholder={name}
      disabled={busy}
    />
    <!-- A refusal is said here, where the person is looking: the card behind
         the scrim is where it used to go, and nobody saw it. -->
    {#if error}
      <p class="dialog-error" role="alert">{error}</p>
    {/if}
    <div class="dialog-actions">
      <button type="button" class="btn" onclick={oncancel} disabled={busy}>{keepLabel}</button>
      <button type="submit" class="btn danger solid" disabled={!matches || busy}>
        {busy ? busyLabel : confirmLabel || `Remove ${name} and its data`}
      </button>
    </div>
  </form>
</Sheet>

<style>
  .final {
    font-weight: 600;
    color: var(--bad-text);
  }

  .typed {
    display: block;
    margin-top: 16px;
    margin-bottom: 6px;
  }

  .typed strong {
    color: var(--text);
  }

  input {
    width: 100%;
  }
</style>
