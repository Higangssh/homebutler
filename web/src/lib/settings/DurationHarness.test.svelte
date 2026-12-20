<script>
  // A parent that holds the value, as a section's form does.
  import DurationInput from './DurationInput.svelte';

  let { value: initial } = $props();
  // svelte-ignore state_referenced_locally
  let value = $state(initial);
</script>

<DurationInput {value} units={['s', 'm', 'h']} onchange={(v) => (value = v)} />
<output>{value}</output>
