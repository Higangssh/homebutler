<script>
  import WakeDevicesCard from '../../WakeDevicesCard.svelte';
  import CardSection from './CardSection.svelte';

  let { section, ctx } = $props();
</script>

<CardSection {section} {ctx}>
  {#snippet children({ saved, dirty })}
    <WakeDevicesCard
      targets={ctx.config.wake ?? []}
      revision={ctx.config.revision ?? ''}
      editable={ctx.editable}
      onsaved={saved}
      onreload={ctx.reload}
      ondirty={dirty}
    />
  {/snippet}
</CardSection>
