<script>
  import { reportUnsaved } from '../../nav.svelte.js';
  import ResultBanner from '../ResultBanner.svelte';

  // A section whose card saves one item at a time (a server, a channel, a
  // device, an endpoint), each with its own Save and its own answer beside it.
  // Those cards came over from the Config tab as they were; what the shell
  // adds is the leave-without-saving question and the "not running yet"
  // banner. Each card says whether anything in it is unsaved, not how many
  // things, so the question does not give a count.
  let { section, ctx, children } = $props();

  // The banner's "Saved" and notices are said by the card itself, beside the
  // item that was saved, so only the restart half is shown here.
  async function saved(_revision, result) {
    await ctx.saved(section.id, result);
  }

  const source = $derived(`card:${section.id}`);

  function dirty(on) {
    reportUnsaved(source, section.id, section.title, on ? -1 : 0);
  }

  $effect(() => () => reportUnsaved(source, section.id, section.title, 0));
</script>

<ResultBanner {section} />
{@render children({ saved, dirty })}
