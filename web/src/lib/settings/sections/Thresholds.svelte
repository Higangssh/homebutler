<script>
  import { saveAlerts } from '../../api.js';
  import DurationInput from '../DurationInput.svelte';
  import Field from '../Field.svelte';
  import NameList from '../NameList.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import Switch from '../Switch.svelte';
  import { toSeconds, words } from '../duration.js';
  import { SectionForm } from '../form.svelte.js';
  import { NAME } from '../rules.js';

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
      'alerts.ignore': [...(config.alerts?.ignore ?? [])],
      'alerts.sustain': config.alerts?.sustain ?? '',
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

  // alerts.sustain: "" is the default minute, "0s" reports every change at
  // once (config.go's SustainFor).
  const SUSTAIN_DEFAULT = '1m';
  const sustain = $derived(form.draft['alerts.sustain'] ?? '');
  const immediate = $derived(toSeconds(sustain) === 0);
  // svelte-ignore state_referenced_locally
  let lastSustain = $state(toSeconds(form.base['alerts.sustain']) ? form.base['alerts.sustain'] : '');
  function setImmediate(on) {
    if (on && !immediate) lastSustain = sustain;
    form.set('alerts.sustain', on ? '0s' : lastSustain);
  }
  const sustainWords = (s) =>
    toSeconds(s) === 0 ? 'Every change is reported at once' : `${words(s || SUSTAIN_DEFAULT, ['s', 'm', 'h'])}${s ? '' : ' (default)'}`;

  const ignored = $derived(form.draft['alerts.ignore'] ?? []);
  // The names watch add accepts, which is what a container name can be.
  const nameCheck = (n) => (NAME.test(n) ? '' : 'Use letters, digits, - _ and ., not starting with -.');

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

  <div class="settings-block">
    <Field
      {form}
      name="alerts.sustain"
      label="Only report a level that lasts"
      labelFor={!immediate}
      readonly={!ctx.editable}
      display={sustainWords(sustain)}
      show={sustainWords}
      hint="CPU, memory or a disk has to stay at a new level this long, over a line or back under it, before it is reported, so one busy moment does not send a pair of messages."
    >
      {#snippet children(id)}
        <Switch checked={immediate} label="Report every change at once" description="Nothing has to last." onchange={setImmediate} />
        {#if !immediate}
          <DurationInput
            {id}
            label="Only report a level that lasts"
            value={sustain}
            fallback={SUSTAIN_DEFAULT}
            units={['s', 'm', 'h']}
            max={86400}
            onchange={(x) => form.set('alerts.sustain', x)}
          />
        {/if}
      {/snippet}
    </Field>

    <Field
      {form}
      name="alerts.ignore"
      label="Containers not to report"
      readonly={!ctx.editable}
      display={ignored.length ? ignored.join(', ') : 'None. Every container is reported.'}
      show={(list) => (list?.length ? list.join(', ') : 'none')}
      hint="Their stopping and starting is not reported, for one a cron job stops every night, say. Every other container still is. Use the name docker ps shows."
    >
      {#snippet children(id)}
        <NameList
          {id}
          label="Containers not to report"
          names={ignored}
          placeholder="Container name"
          check={nameCheck}
          onchange={(list) => form.set('alerts.ignore', list)}
        />
      {/snippet}
    </Field>
  </div>
{/snippet}

<!-- Read-only, the values are text and there is nothing to submit, so there
     is no form either. -->
{#if ctx.editable}
  <form class="thresholds stack" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Watch and alerts pick them up when they next start." />
  </form>
{:else}
  <div class="thresholds stack">{@render fields()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .stack {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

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
