<script>
  import { fingerprintGroups } from './checks.js';

  // What a type-to-confirm question shows before the box: the one sentence
  // that says what will happen (lead), the rest of it in plain text (body),
  // a new fingerprint in full when there is one, and the server's own reasons
  // as it sent them.
  let { lead = '', body = '', fingerprint = '', reasons = [] } = $props();

  const groups = $derived(fingerprint ? fingerprintGroups(fingerprint) : []);
</script>

{#if lead || body}
  <p class="dialog-body">
    {#if lead}<strong class="lead">{lead}</strong>{/if}
    {body}
  </p>
{/if}

{#if groups.length}
  <p class="fp" aria-label="New certificate fingerprint">
    {#each groups as g}<span>{g}</span>{/each}
  </p>
{/if}

{#if reasons.length}
  <p class="says">The server says</p>
  <ul class="reasons">
    {#each reasons as r}<li>{r}</li>{/each}
  </ul>
{/if}

<style>
  .lead {
    color: var(--bad-text);
  }

  .fp {
    display: flex;
    flex-wrap: wrap;
    gap: 6px 16px;
    margin-top: 12px;
    padding: 12px 14px;
    border-radius: 12px;
    background: var(--bg);
    font-family: var(--mono);
    font-size: 15px;
    color: var(--text);
  }

  .says {
    margin-top: 14px;
    font-size: 14px;
    font-weight: 700;
    color: var(--text-2);
  }

  .reasons {
    margin: 6px 0 0;
    padding: 10px 14px;
    list-style: none;
    border-radius: 12px;
    background: var(--bg);
    font-family: var(--mono);
    font-size: 13px;
    line-height: 1.5;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .reasons li + li {
    margin-top: 6px;
  }


  .fp span {
    white-space: nowrap;
  }
</style>
