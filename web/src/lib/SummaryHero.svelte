<script>
  import { board, resetBoard } from './board.svelte.js';
  import { attention, checkedScope } from './attention.js';

  // This is the first thing on the Dashboard, so it is created before any card
  // asks for anything. What the board held from the last visit is not an
  // answer to this one, and showing it would print the old all-clear while
  // the new requests are still out.
  resetBoard();

  // The sentence at the top of the dashboard. It counts what the "Needs
  // attention" card lists and nothing else, and it says "checking" until the
  // sources behind that card have answered: an all-clear printed before the
  // first response is the one this screen must never show.
  const summary = $derived(attention(board));
  const count = $derived(summary.items.length);
  const worst = $derived(summary.items[0]?.tone ?? '');

  const servers = $derived(board.overview?.servers?.length ?? 0);
  const containers = $derived(
    board.docker?.available === false ? null : board.docker?.containers ?? null
  );
  const running = $derived(containers ? containers.filter((c) => c.state === 'running').length : 0);

  const scope = $derived(checkedScope(board));

  const eyebrow = $derived.by(() => {
    const parts = [];
    if (servers > 0) parts.push(`${servers} ${servers === 1 ? 'server' : 'servers'}`);
    if (containers?.length) {
      const where = board.dockerServer ? ` on ${board.dockerServer}` : '';
      parts.push(`${running} of ${containers.length} containers running${where}`);
    }
    return parts.join(' · ');
  });
</script>

<section class="hero" aria-live="polite">
  {#if eyebrow}
    <p class="eyebrow">{eyebrow}</p>
  {/if}
  {#if !summary.ready}
    <h2 class="title">Checking your servers…</h2>
  {:else if count === 0}
    <h2 class="title">Everything looks fine.</h2>
    <!-- Its scope, said: the thresholds are only read on the picked server. -->
    {#if scope}<p class="scope">Checked {scope}.</p>{/if}
  {:else}
    <h2 class="title">
      <em class={worst}>{count} {count === 1 ? 'thing needs' : 'things need'}</em> you.<br />
      Everything else looks fine.
    </h2>
  {/if}
</section>

<style>
  .hero {
    padding: 8px 4px 4px;
  }

  .eyebrow {
    font-size: 15px;
    font-weight: 600;
    color: var(--text-3);
  }

  .title {
    margin-top: 4px;
    font-size: 30px;
    font-weight: 800;
    line-height: 1.25;
    letter-spacing: -0.025em;
    color: var(--text);
  }

  .scope {
    margin-top: 6px;
    font-size: 15px;
    color: var(--text-2);
  }

  em {
    font-style: normal;
  }

  em.bad {
    color: var(--bad-text);
  }

  em.warn {
    color: var(--warn-text);
  }

  @media (max-width: 720px) {
    .title {
      font-size: 25px;
    }
  }
</style>
