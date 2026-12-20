<script>
  import ServersCard from '../../ServersCard.svelte';
  import CardSection from './CardSection.svelte';

  let { section, ctx } = $props();
</script>

<CardSection {section} {ctx}>
  {#snippet children({ saved, dirty })}
    <ServersCard
      servers={ctx.config.servers ?? []}
      revision={ctx.config.revision ?? ''}
      editable={ctx.editable}
      onsaved={saved}
      onreload={ctx.reload}
      ondirty={dirty}
    />
  {/snippet}
</CardSection>
