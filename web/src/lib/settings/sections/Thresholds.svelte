<script>
  import { saveAlerts } from '../../api.js';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import { SectionForm } from '../form.svelte.js';

  let { section, ctx } = $props();

  const METRICS = [
    { key: 'alerts.cpu', label: 'CPU' },
    { key: 'alerts.memory', label: 'Memory' },
    { key: 'alerts.disk', label: 'Disk' },
  ];

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => ({
      'alerts.cpu': config.alerts?.cpu,
      'alerts.memory': config.alerts?.memory,
      'alerts.disk': config.alerts?.disk,
    }),
    send: (changes, { revision, confirm }) => {
      const body = {};
      for (const [key, value] of Object.entries(changes)) body[key.slice('alerts.'.length)] = value;
      // Thresholds never need confirming today; a confirm the server asks
      // for is still passed on rather than dropped.
      if (confirm) body.confirm = true;
      return saveAlerts(revision, body);
    },
  });

  function typed(key, raw) {
    // An empty box is kept as typed so the browser's required check can say
    // so; a number is stored as a number so 90 and "90" are not a change.
    form.set(key, raw === '' ? '' : Number(raw));
  }

  // A threshold the config does not have says so, rather than "undefined%".
  const shown = (v) => (v === undefined || v === null || v === '' ? 'Not set' : `${v}%`);

  function submit(event) {
    event.preventDefault();
    form.save();
  }
</script>

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

{#snippet fields()}
  <div class="settings-block">
    <p class="block-lede">A reading at or over its line is critical. From nine tenths of the line, it is a warning.</p>
    <div class="metrics">
      {#each METRICS as metric}
        <Field
          {form}
          name={metric.key}
          label={metric.label}
          readonly={!ctx.editable}
          display={shown(ctx.config.alerts?.[metric.key.slice(7)])}
          show={shown}
        >
          {#snippet children(id)}
            <span class="with-unit">
              <input
                {id}
                type="number"
                min="1"
                max="100"
                step="any"
                required
                value={form.draft[metric.key] ?? ''}
                oninput={(e) => typed(metric.key, e.currentTarget.value)}
              />
              <span class="unit">%</span>
            </span>
          {/snippet}
        </Field>
      {/each}
    </div>
  </div>
{/snippet}

<!-- Read-only, the values are text and there is nothing to submit, so there
     is no form either. -->
{#if ctx.editable}
  <form class="thresholds" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Watch and alerts pick them up when they next start." />
  </form>
{:else}
  <div class="thresholds">{@render fields()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .metrics {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 16px;
  }

  .block-lede {
    font-size: 14px;
    color: var(--text-2);
  }

  .with-unit {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .with-unit input {
    width: 6rem;
    min-height: 44px;
  }

  .unit {
    font-size: 15px;
    color: var(--text-3);
  }

  @media (max-width: 480px) {
    .metrics {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
