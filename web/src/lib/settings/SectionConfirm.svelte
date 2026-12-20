<script>
  import ConfirmByName from '../ConfirmByName.svelte';
  import ConfirmReasons from './ConfirmReasons.svelte';

  // Asks the question a SectionForm is waiting on, in the tier the section
  // chose: a plain sheet listing the server's reasons, or, when the section's
  // typed() returned props for it, ConfirmByName with something to type back.
  // Either way, confirming resends the same change with confirm: true.
  let { form, plain = {} } = $props();

  const busy = $derived(form.status === 'saving');
</script>

{#if form.confirming}
  {#if form.confirming.typed}
    <ConfirmByName
      {...form.confirming.typed}
      {busy}
      onconfirm={() => form.save(true)}
      oncancel={() => form.cancelConfirm()}
    />
  {:else}
    <ConfirmReasons
      {...plain}
      reasons={form.confirming.reasons}
      {busy}
      onconfirm={() => form.save(true)}
      oncancel={() => form.cancelConfirm()}
    />
  {/if}
{/if}
