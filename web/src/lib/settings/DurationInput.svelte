<script>
  import { UNITS, format, split, toSeconds, words } from './duration.js';

  // A Go duration as a number you can type, a −/+ stepper, and a unit. Only
  // the units that fit the field are offered: a cooldown measured in days is
  // not one anybody means.
  //
  // value is what the form holds ("5m", or "" for the default); fallback is
  // the default the empty value stands for, shown in the box so there is
  // always a number to step from.
  let {
    id = '',
    value = '',
    fallback = '',
    units = ['s', 'm', 'h'],
    min = 1,
    max = Infinity,
    label = 'Duration',
    onchange,
  } = $props();

  const parts = $derived(split(toSeconds(value || fallback), units) ?? { n: 1, unit: units[0] });

  // What is in the box. It follows the value, except while the box has the
  // focus: re-reading every keystroke's value would turn 60 typed on the way
  // to 605 seconds into "1 min" under the cursor. It catches up on blur.
  let text = $state('');
  let unit = $state('');
  let focused = $state(false);
  // What is wrong with what is in the box, or ''. A number outside the range
  // is not sent, and it is not quietly put back either: it stays in the box,
  // marked, and the form will not submit until it is fixed.
  let invalid = $state('');
  let input = $state(null);
  let shownFor = '';
  $effect.pre(() => {
    const p = parts;
    const key = `${p.n}${p.unit}`;
    if (focused) return;
    // The value did not move and the box holds something it refused: keep
    // it, so the person sees what is wrong rather than the old value.
    if (invalid && key === shownFor) return;
    text = String(p.n);
    unit = p.unit;
    invalid = '';
    shownFor = key;
  });
  $effect(() => {
    input?.setCustomValidity(invalid);
  });

  const rangeWords = $derived.by(() => {
    const all = Object.keys(UNITS);
    const lo = words(`${min}s`, all);
    const hi = Number.isFinite(max) ? words(`${max}s`, all) : '';
    return hi ? `From ${lo} to ${hi}.` : `At least ${lo}.`;
  });

  function seconds(n, u) {
    return Number(n) * UNITS[u].seconds;
  }

  function emit(n, u) {
    const total = seconds(n, u);
    if (!Number.isFinite(total) || total < min || total > max) return false;
    onchange?.(format(n, u));
    return true;
  }

  function typed(event) {
    text = event.currentTarget.value;
    const n = Number(text);
    if (text === '' || !Number.isFinite(n) || n <= 0) {
      invalid = `Enter a number. ${rangeWords}`;
      return;
    }
    invalid = emit(n, unit) ? '' : rangeWords;
  }

  function step(by) {
    const n = Math.max(0, Number(text) || 0) + by;
    if (n <= 0) return;
    if (emit(n, unit)) {
      text = String(n);
      invalid = '';
    }
  }

  function pick(u) {
    if (u === unit) return;
    const n = Number(text) || 1;
    if (emit(n, u)) {
      unit = u;
      invalid = '';
    } else {
      unit = u;
      invalid = rangeWords;
    }
  }

  // A unit whose single step is already past the field's maximum is not
  // offered at all.
  const offered = $derived(units.filter((u) => UNITS[u].seconds <= max));
</script>

<div class="duration" role="group" aria-label={label}>
  <span class="stepper">
    <button type="button" class="step" aria-label="Less" onclick={() => step(-1)}>−</button>
    <input
      {id}
      bind:this={input}
      aria-invalid={invalid ? 'true' : undefined}
      aria-describedby={invalid && id ? `${id}-invalid` : undefined}
      class="num-in"
      inputmode="decimal"
      autocomplete="off"
      value={text}
      oninput={typed}
      onfocus={() => (focused = true)}
      onblur={() => (focused = false)}
      aria-label={`${label}, in ${UNITS[unit]?.label ?? ''}`}
    />
    <button type="button" class="step" aria-label="More" onclick={() => step(1)}>+</button>
  </span>
  <span class="units" role="radiogroup" aria-label="Unit">
    {#each offered as u}
      <button type="button" role="radio" aria-checked={unit === u} class:on={unit === u} onclick={() => pick(u)}>
        {UNITS[u].label}
      </button>
    {/each}
  </span>
  {#if invalid}
    <p class="invalid" id={id ? `${id}-invalid` : undefined} role="alert">{invalid}</p>
  {/if}
</div>

<style>
  .invalid {
    flex: 1 1 100%;
    font-size: 14px;
    color: var(--bad-text);
  }

  .duration {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .stepper {
    display: inline-flex;
    align-items: stretch;
    border: 1px solid var(--field-line);
    border-radius: var(--radius-s);
    background: var(--field);
    overflow: hidden;
  }

  .step {
    width: 44px;
    min-height: 44px;
    border: 0;
    background: none;
    color: var(--text-2);
    font: inherit;
    font-size: 20px;
    cursor: pointer;
  }

  .step:hover {
    color: var(--text);
  }

  .num-in {
    width: 4.2rem;
    min-height: 44px;
    border: 0;
    border-inline: 1px solid var(--field-line);
    border-radius: 0;
    background: var(--card);
    text-align: center;
    font-weight: 600;
  }

  .units {
    display: inline-flex;
    padding: 3px;
    border-radius: 999px;
    background: var(--field);
  }

  .units button {
    min-width: 44px;
    min-height: 44px;
    padding: 0 12px;
    border: 0;
    border-radius: 999px;
    background: none;
    color: var(--text-2);
    font: inherit;
    font-size: 15px;
    font-weight: 600;
    white-space: nowrap;
    cursor: pointer;
  }

  .units button.on {
    background: var(--card);
    color: var(--text);
    box-shadow: var(--shadow-tab);
  }
</style>
