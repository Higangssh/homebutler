<script>
  // An on/off setting as a whole row: the label, a line saying what it does,
  // and the switch. The row is the tap target, not just the knob.
  let { checked = false, label, description = '', onchange, disabled = false } = $props();
</script>

<button
  type="button"
  class="switch-row"
  role="switch"
  aria-checked={checked}
  {disabled}
  onclick={() => onchange?.(!checked)}
>
  <span class="text">
    <span class="label-text">{label}</span>
    {#if description}<span class="desc">{description}</span>{/if}
  </span>
  <span class="track" class:on={checked} aria-hidden="true"></span>
</button>

<style>
  .switch-row {
    display: flex;
    align-items: center;
    gap: 14px;
    width: 100%;
    min-height: 48px;
    padding: 4px 0;
    border: 0;
    background: none;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }

  .switch-row:disabled {
    cursor: default;
    opacity: 0.6;
  }

  .text {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .label-text {
    font-size: 15px;
    font-weight: 700;
    color: var(--text);
  }

  .desc {
    font-size: 14px;
    color: var(--text-2);
  }

  .track {
    position: relative;
    flex: none;
    width: 52px;
    height: 32px;
    border-radius: 999px;
    background: var(--field-line);
    transition: background-color 0.15s ease;
  }

  .track::after {
    content: '';
    position: absolute;
    top: 3px;
    left: 3px;
    width: 26px;
    height: 26px;
    border-radius: 50%;
    background: #fff;
    box-shadow: 0 1px 3px rgb(0 0 0 / 0.2);
    transition: transform 0.15s ease;
  }

  .track.on {
    background: var(--accent-strong);
  }

  .track.on::after {
    transform: translateX(20px);
  }

  @media (prefers-reduced-motion: reduce) {
    .track,
    .track::after {
      transition: none;
    }
  }
</style>
