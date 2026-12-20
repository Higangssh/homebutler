<script>
  import NotifyCard from '../../NotifyCard.svelte';
  import CardSection from './CardSection.svelte';

  let { section, ctx } = $props();
</script>

<CardSection {section} {ctx}>
  {#snippet children({ saved, dirty })}
    <NotifyCard
      channels={ctx.config.notify ?? []}
      revision={ctx.config.revision ?? ''}
      editable={ctx.editable}
      onsaved={saved}
      onreload={ctx.reload}
      ondirty={dirty}
    />
  {/snippet}
</CardSection>
