<script>
  import { board } from './board.svelte.js';
  import { attention } from './attention.js';
  import Icon from './Icon.svelte';

  const summary = $derived(attention(board));

  // What was actually looked at, so "nothing needs you" names its own scope
  // instead of sounding like a promise about everything.
  const checked = $derived.by(() => {
    const parts = [];
    const n = board.overview?.servers?.length ?? 0;
    if (n) parts.push(`${n} ${n === 1 ? 'server' : 'servers'}`);
    if (board.alerts) parts.push(`the alert thresholds on ${board.alertsServer || 'this machine'}`);
    if (board.proxmox?.configured) parts.push(`Proxmox ${board.proxmox.endpoint}`);
    if (parts.length < 2) return parts.join('');
    return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`;
  });
</script>

<div class="card attention">
  <div class="card-header">
    <h2>Needs attention</h2>
    {#if summary.ready && summary.items.length}
      <span class="sub">{summary.items.length}</span>
    {/if}
  </div>

  {#if !summary.ready}
    <p class="loading">Checking…</p>
  {:else if summary.items.length === 0}
    <div class="clear">
      <span class="icon-tile ok"><Icon name="check" /></span>
      <div>
        <p class="t">Nothing needs you right now</p>
        {#if checked}<p class="d">Checked {checked}.</p>{/if}
      </div>
    </div>
  {:else}
    <ul>
      {#each summary.items as item (item.key)}
        <li class="item">
          <span class="icon-tile {item.tone}"><Icon /></span>
          <div class="grow">
            <p class="t">{item.title}</p>
            {#if item.detail}<p class="d">{item.detail}</p>{/if}
            {#if item.command}
              <p class="act">
                <code class="command">{item.command}</code>
                {#if item.commandNote}<span class="d">{item.commandNote}</span>{/if}
              </p>
            {/if}
          </div>
          <span class="pill {item.tone}">{item.label}</span>
        </li>
      {/each}
    </ul>
  {/if}
</div>

<style>
  ul {
    list-style: none;
  }

  .item {
    display: flex;
    gap: 14px;
    align-items: flex-start;
    padding: 14px 0;
  }

  .item:first-child {
    padding-top: 4px;
  }

  .item + .item {
    border-top: 1px solid var(--line);
  }

  .t {
    font-size: 16px;
    font-weight: 600;
    line-height: 1.4;
    overflow-wrap: anywhere;
  }

  .d {
    margin-top: 2px;
    font-size: 14px;
    line-height: 1.5;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .act {
    margin-top: 8px;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .act .d {
    font-size: 13px;
    color: var(--text-3);
  }

  .clear {
    display: flex;
    gap: 14px;
    align-items: flex-start;
    padding-top: 4px;
  }

  .icon-tile.ok {
    background: var(--ok-weak);
    color: var(--ok-text);
  }
</style>
