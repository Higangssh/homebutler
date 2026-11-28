<script>
  import Sheet from './Sheet.svelte';

  // The second tier, for a guest. Same shape as ConfirmStop and a different
  // sentence, because what is true of a container is not true of a VM: this
  // screen can start a guest that is off, so the thing to say is that it stays
  // off until somebody does, not that there is no way back.
  let { name = '', vmid = 0, busy = false, error = '', onconfirm, oncancel } = $props();
</script>

<Sheet label="Shut down {name}" {busy} {oncancel}>
  <h3 class="dialog-title">Shut down {name}?</h3>
  <p class="dialog-body">
    <strong>{name}</strong> (vmid {vmid}) will shut down and stay off.
  </p>
  <p class="dialog-body">
    Proxmox asks the guest to shut down cleanly. Anything running inside it
    stops, and it stays off until it is started again from here or from Proxmox.
  </p>
  <!-- A refusal is said here, where the person is looking: the card behind
       the scrim is where it used to go, and nobody saw it. -->
  {#if error}
    <p class="dialog-error" role="alert">{error}</p>
  {/if}
  <div class="dialog-actions">
    <button class="btn" onclick={oncancel} disabled={busy}>Leave it running</button>
    <button class="btn danger solid" onclick={onconfirm} disabled={busy}>
      {busy ? 'Shutting down…' : 'Shut it down'}
    </button>
  </div>
</Sheet>
