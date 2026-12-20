<script>
  import { tick } from 'svelte';
  import ConfirmByName from '../ConfirmByName.svelte';
  import ConfirmReasons from './ConfirmReasons.svelte';

  // Asks the question a SectionForm is waiting on, in the tier the section
  // chose: a plain sheet listing the server's reasons, or, when the section's
  // typed() returned props for it, ConfirmByName with something to type back.
  // Either way, confirming resends the same change with confirm: true.
  let { form, plain = {} } = $props();

  const busy = $derived(form.status === 'saving');

  // The sheet opens after Save was pressed and disabled for the request, so
  // there is no button for it to hand focus back to. Not saving puts focus
  // back on Save, where the change still waits.
  function cancel() {
    form.cancelConfirm();
    tick().then(() => {
      const at = document.activeElement;
      if (at && at !== document.body) return;
      document.querySelector('[role="region"][aria-label="Unsaved changes"] button[type="submit"]')?.focus();
    });
  }
</script>

{#if form.confirming}
  {#if form.confirming.typed}
    <ConfirmByName
      {...form.confirming.typed}
      {busy}
      onconfirm={() => form.save(true)}
      oncancel={cancel}
    />
  {:else}
    <ConfirmReasons
      {...plain}
      reasons={form.confirming.reasons}
      {busy}
      onconfirm={() => form.save(true)}
      oncancel={cancel}
    />
  {/if}
{/if}
