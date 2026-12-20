<script>
  import { prefs } from './prefs.svelte.js';

  // One answer out of a few, each a whole row with a line saying what it
  // does: the question is what it means, not what the value is called. The
  // value the file holds is shown small beside it when "Show config keys" is
  // on. Real radio inputs, so the arrow keys and the browser's required
  // check work as they do anywhere.
  let { name, label, choices, value = '', onchange, required = false } = $props();

  const uid = $props.id();
</script>

<div class="choices" role="radiogroup" aria-label={label}>
  {#each choices as c (c.value)}
    <label class="choice" class:on={value === c.value}>
      <input
        type="radio"
        {name}
        value={c.value}
        checked={value === c.value}
        {required}
        aria-describedby={c.description ? `${uid}-${c.value}` : undefined}
        onchange={() => onchange?.(c.value)}
      />
      <span class="text">
        <span class="t">
          {c.label}
          {#if c.default}<span class="def">Default</span>{/if}
        </span>
        {#if c.description}<span class="d" id={`${uid}-${c.value}`}>{c.description}</span>{/if}
      </span>
      {#if prefs.showKeys}<code class="v">{c.value}</code>{/if}
    </label>
  {/each}
</div>

<style>
  .choices {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--line);
    border-radius: 14px;
    overflow: hidden;
  }

  .choice {
    display: flex;
    align-items: flex-start;
    gap: 12px;
    min-height: 48px;
    padding: 12px 14px;
    cursor: pointer;
  }

  .choice + .choice {
    border-top: 1px solid var(--line);
  }

  .choice.on {
    background: var(--accent-weak);
  }

  input {
    flex: none;
    width: 20px;
    height: 20px;
    min-height: 0;
    margin: 1px 0 0;
    padding: 0;
    accent-color: var(--accent-strong);
  }

  .text {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .t {
    font-size: 15px;
    font-weight: 600;
    color: var(--text);
  }

  .def {
    margin-left: 6px;
    padding: 1px 7px;
    border-radius: 999px;
    background: var(--field);
    font-size: 12px;
    font-weight: 700;
    color: var(--text-2);
    vertical-align: 1px;
  }

  .d {
    font-size: 14px;
    color: var(--text-2);
  }

  .v {
    flex: none;
    align-self: center;
    padding: 0;
    background: none;
    font-size: 12px;
    color: var(--text-2);
  }
</style>
