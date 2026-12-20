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
    // The server's own reasons, when it gave some, listed as it said them.
    reasons = [],
    // How what was typed is compared with name; exact by default.
    same = (typed, name) => typed === name,
    // What to call the thing typed back, when it is not a name: "the last 8
    // characters". children is anything the person should read first, such
    // as the server's reasons.
    typeLabel = '',
    children,
    onconfirm,
    oncancel,
  } = $props();

  let typed = $state('');
  const matches = $derived(same(typed, name));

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
    {#if what}<p class="dialog-body">{what}</p>{/if}
    {#if final}<p class="dialog-body final">{final}</p>{/if}
    {#if reasons.length}
      <p class="said">homebutler asks first, because:</p>
      <ul class="reasons">
        {#each reasons as reason}<li>{reason}</li>{/each}
      </ul>
    {/if}
    {@render children?.()}
    <label class="label typed" for="confirm-{name}">Type {typeLabel ? `${typeLabel} ` : ''}<strong>{name}</strong> to confirm</label>
    <!-- svelte-ignore a11y_autofocus -->
    <input
      id="confirm-{name}"
      autocomplete="off"
      autofocus
      spellcheck="false"
      bind:value={typed}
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

  .said {
    margin-top: 12px;
    font-size: 13px;
    font-weight: 700;
    color: var(--text-2);
  }

  .reasons {
    list-style: none;
    margin-top: 6px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .reasons li {
    padding: 10px 12px;
    border-radius: var(--radius-s);
    background: var(--bg);
    font-size: 14px;
    line-height: 1.5;
    overflow-wrap: anywhere;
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
