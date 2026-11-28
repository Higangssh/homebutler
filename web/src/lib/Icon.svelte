<script>
  // The few glyphs the dashboard draws, at one stroke weight, so an
  // exclamation mark beside a tick does not look like it came from another
  // font. Decorative: whatever they mark is also said in words.
  let { name = 'alert', size = 18 } = $props();
</script>

<svg viewBox="0 0 20 20" width={size} height={size} aria-hidden="true" focusable="false">
  {#if name === 'check'}
    <path d="M5 10.5l3.2 3.2L15 7" />
  {:else if name === 'chevron'}
    <path d="M7.5 5l5 5-5 5" />
  {:else}
    <path d="M10 5.2v5.8" />
    <path d="M10 14.6v.1" />
  {/if}
</svg>

<style>
  svg {
    flex: none;
    fill: none;
    stroke: currentColor;
    stroke-width: 2.2;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
</style>
