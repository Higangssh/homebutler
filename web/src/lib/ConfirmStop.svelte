<script>
  import Sheet from './Sheet.svelte';

  // The second tier of #242: an action that can be undone, but only by a person
  // going and doing something else.
  //
  // It names what will be down and who has to bring it back, because "are you
  // sure?" is the dialog people learn to click through — and the tier below
  // this one, which asks for a name to be typed, depends on them not having
  // learned that here.
  let { name = '', busy = false, error = '', onconfirm, oncancel } = $props();
</script>

<Sheet label="Stop {name}" {busy} {oncancel}>
  <h3 class="dialog-title">Stop {name}?</h3>
  <p class="dialog-body">
    <strong>{name}</strong> will stop and stay stopped. The dashboard has no way
    to start it again — you would start it yourself on the host.
  </p>
  <!-- A refusal is said here, where the person is looking: the card behind
       the scrim is where it used to go, and nobody saw it. -->
  {#if error}
    <p class="dialog-error" role="alert">{error}</p>
  {/if}
  <div class="dialog-actions">
    <button class="btn" onclick={oncancel} disabled={busy}>Keep it running</button>
    <button class="btn danger solid" onclick={onconfirm} disabled={busy}>
      {busy ? 'Stopping…' : 'Stop it'}
    </button>
  </div>
</Sheet>
