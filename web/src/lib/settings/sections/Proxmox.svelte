<script>
  import ProxmoxSettingsCard from '../../ProxmoxSettingsCard.svelte';
  import CardSection from './CardSection.svelte';

  let { section, ctx } = $props();
</script>

<CardSection {section} {ctx}>
  {#snippet children({ saved, dirty })}
    <ProxmoxSettingsCard
      endpoints={ctx.config.proxmox ?? []}
      revision={ctx.config.revision ?? ''}
      editable={ctx.editable}
      onsaved={saved}
      onreload={ctx.reload}
      ondirty={dirty}
    />
  {/snippet}
</CardSection>
