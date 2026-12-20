<script>
  import { onMount } from 'svelte';
  import { getWatch, saveWatch } from '../../api.js';
  import ChoiceRows from '../ChoiceRows.svelte';
  import DurationInput from '../DurationInput.svelte';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import Switch from '../Switch.svelte';
  import { toSeconds, words } from '../duration.js';
  import { SectionForm } from '../form.svelte.js';
  import { DEFAULTS, NOTIFY_ON, keepLine, notifyOnLabel, watchBody } from '../watchSettings.js';

  let { section, ctx } = $props();

  const CHANNELS = { telegram: 'Telegram', slack: 'Slack', discord: 'Discord', webhook: 'Webhook', ntfy: 'ntfy', gotify: 'Gotify' };

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => {
      const w = config.watch ?? {};
      return {
        'watch.notify.enabled': Boolean(w.notify?.enabled),
        'watch.notify.notify_on': w.notify?.notify_on || 'flapping',
        'watch.notify.cooldown': w.notify?.cooldown ?? '',
        'watch.flapping.short_threshold': w.flapping?.short_threshold ?? DEFAULTS.short_threshold,
        'watch.flapping.short_window': w.flapping?.short_window ?? DEFAULTS.short_window,
        'watch.flapping.long_threshold': w.flapping?.long_threshold ?? DEFAULTS.long_threshold,
        'watch.flapping.long_window': w.flapping?.long_window ?? DEFAULTS.long_window,
        'watch.retention.max_incidents': w.retention?.max_incidents ?? DEFAULTS.max_incidents,
      };
    },
    send: (changes, { revision }) => saveWatch(revision, watchBody(changes)),
  });

  const v = $derived(form.draft);
  const channels = $derived((ctx.config.notify ?? []).filter((c) => c.configured).map((c) => CHANNELS[c.channel] ?? c.channel));
  const channelLine = $derived(
    channels.length
      ? `Through ${channels.length === 1 ? channels[0] : `${channels.slice(0, -1).join(', ')} and ${channels[channels.length - 1]}`}, set in Notifications.`
      : 'No channel is set up in Notifications yet, so nothing is sent until one is.'
  );

  // How many incidents are on disk now, from GET /api/watch. Only said when
  // it could be read.
  let kept = $state(null);
  onMount(async () => {
    try {
      kept = (await getWatch())?.retention?.kept ?? null;
    } catch {
      kept = null;
    }
  });

  // The last number of incidents to keep, so turning "Keep everything" off
  // again puts back what was there rather than a default.
  // svelte-ignore state_referenced_locally
  let lastCap = $state(form.base['watch.retention.max_incidents'] > 0 ? form.base['watch.retention.max_incidents'] : DEFAULTS.max_incidents);

  function keepAll(on) {
    const now = v['watch.retention.max_incidents'];
    if (on && now > 0) lastCap = now;
    form.set('watch.retention.max_incidents', on ? -1 : lastCap);
  }

  function count(key, raw) {
    form.set(key, raw === '' ? '' : Number(raw));
  }

  const dur = (d, units) => words(d, units) || d;

  // Both windows are checked on their own, so a short window longer than
  // the long one is not refused; it is almost always the two swapped.
  const swapped = $derived(
    toSeconds(v['watch.flapping.short_window']) > toSeconds(v['watch.flapping.long_window'])
  );
  const restarts = (n) => `${n} ${n === 1 ? 'restart' : 'restarts'}`;

  function submit(event) {
    event.preventDefault();
    form.save();
  }
</script>

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

{#snippet fields()}
  <div class="settings-block">
    <Field
      {form}
      name="watch.notify.enabled"
      label="Send watch messages"
      labelFor={false}
      readonly={!ctx.editable}
      display={v['watch.notify.enabled'] ? `On. ${channelLine}` : 'Off'}
      show={(x) => (x ? 'on' : 'off')}
    >
      {#snippet children()}
        <Switch
          checked={v['watch.notify.enabled']}
          label={v['watch.notify.enabled'] ? 'On' : 'Off'}
          description={channelLine}
          onchange={(on) => form.set('watch.notify.enabled', on)}
        />
      {/snippet}
    </Field>
  </div>

  <div class="settings-block">
    <Field
      {form}
      name="watch.notify.notify_on"
      label="What should it message you about?"
      labelFor={false}
      readonly={!ctx.editable}
      display={notifyOnLabel(v['watch.notify.notify_on'])}
      show={notifyOnLabel}
      hint={ctx.editable ? 'A Proxmox guest that stops is sent under any of the first three.' : ''}
    >
      {#snippet children()}
        <ChoiceRows
          name="notify_on"
          label="What should it message you about?"
          choices={NOTIFY_ON}
          value={v['watch.notify.notify_on']}
          onchange={(x) => form.set('watch.notify.notify_on', x)}
        />
      {/snippet}
    </Field>

    <Field
      {form}
      name="watch.notify.cooldown"
      label="Don't repeat a message within"
      readonly={!ctx.editable}
      display={dur(v['watch.notify.cooldown'] || DEFAULTS.cooldown, ['s', 'm', 'h'])}
      show={(x) => dur(x || DEFAULTS.cooldown, ['s', 'm', 'h'])}
      hint="The same message about the same target isn't sent again inside this time."
    >
      {#snippet children(id)}
        <DurationInput
          {id}
          label="Don't repeat a message within"
          value={v['watch.notify.cooldown']}
          fallback={DEFAULTS.cooldown}
          units={['s', 'm', 'h']}
          max={7 * 86400}
          onchange={(x) => form.set('watch.notify.cooldown', x)}
        />
      {/snippet}
    </Field>
  </div>

  <div class="settings-block">
    <div class="block-head">
      <h3>Keeps restarting means</h3>
      <p>Either one is a restart loop. It decides what "Only restart loops" sends, and a restart rule leaves a target in a loop alone.</p>
    </div>
    {#if ctx.editable}
    {#if swapped}
      <p class="warn-note" role="note">
        The first window is longer than the second. Each is checked on its own, so this works, but the two are usually
        meant the other way round: a few restarts in a short time, or more over a long one.
      </p>
    {/if}
    {#each [['short', 'or'], ['long', '']] as [which, after]}
      <div class="loop">
        <Field
          {form}
          name={`watch.flapping.${which}_threshold`}
          label="Restarts"
          readonly={!ctx.editable}
          display={restarts(v[`watch.flapping.${which}_threshold`])}
        >
          {#snippet children(id)}
            <input
              {id}
              class="count"
              type="number"
              min="1"
              step="1"
              required
              value={v[`watch.flapping.${which}_threshold`] ?? ''}
              oninput={(e) => count(`watch.flapping.${which}_threshold`, e.currentTarget.value)}
            />
          {/snippet}
        </Field>
        <Field
          {form}
          name={`watch.flapping.${which}_window`}
          label="Within"
          readonly={!ctx.editable}
          display={dur(v[`watch.flapping.${which}_window`], ['m', 'h', 'd'])}
          show={(x) => dur(x, ['m', 'h', 'd'])}
        >
          {#snippet children(id)}
            <DurationInput
              {id}
              label={`${which === 'short' ? 'Short' : 'Long'} window`}
              value={v[`watch.flapping.${which}_window`]}
              units={['m', 'h', 'd']}
              min={60}
              onchange={(x) => form.set(`watch.flapping.${which}_window`, x)}
            />
          {/snippet}
        </Field>
      </div>
      {#if after}<p class="or">{after}</p>{/if}
    {/each}
    {:else}
      <p class="value">
        {restarts(v['watch.flapping.short_threshold'])} within {dur(v['watch.flapping.short_window'], ['m', 'h', 'd'])}, or
        {restarts(v['watch.flapping.long_threshold'])} within {dur(v['watch.flapping.long_window'], ['m', 'h', 'd'])}
      </p>
    {/if}
  </div>

  <div class="settings-block">
    <Field
      {form}
      name="watch.retention.max_incidents"
      label="Restart history"
      labelFor={false}
      readonly={!ctx.editable}
      display={keepLine(v['watch.retention.max_incidents']) + (kept !== null ? ` · ${kept} kept now` : '')}
      show={keepLine}
      hint="Oldest incidents are removed first. Each one keeps the logs from around the restart."
    >
      {#snippet children(id)}
        <Switch
          checked={v['watch.retention.max_incidents'] === -1}
          label="Keep everything"
          description="Never delete old incidents."
          onchange={keepAll}
        />
        {#if v['watch.retention.max_incidents'] !== -1}
          <span class="keep">
            <label for={id}>Keep the last</label>
            <input
              {id}
              class="count"
              type="number"
              min="1"
              step="1"
              required
              value={v['watch.retention.max_incidents'] ?? ''}
              oninput={(e) => count('watch.retention.max_incidents', e.currentTarget.value)}
            />
            {#if kept !== null}<span class="now">{kept} kept now</span>{/if}
          </span>
        {/if}
      {/snippet}
    </Field>
  </div>
{/snippet}

{#if ctx.editable}
  <form class="watch-settings" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Watch picks them up when it next starts." />
  </form>
{:else}
  <div class="watch-settings">{@render fields()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .watch-settings {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .block-head h3 {
    font-size: 15px;
    font-weight: 700;
  }

  .block-head p {
    margin-top: 2px;
    font-size: 14px;
    color: var(--text-2);
  }

  .loop {
    display: grid;
    grid-template-columns: 7rem minmax(0, 1fr);
    gap: 12px 16px;
    align-items: start;
  }

  .value {
    font-size: 15px;
    font-weight: 600;
    color: var(--text);
  }

  .warn-note {
    padding: 8px 10px;
    border-radius: 10px;
    background: var(--warn-weak);
    color: var(--warn-text);
    font-size: 14px;
  }

  .or {
    font-size: 14px;
    font-weight: 700;
    color: var(--text-2);
  }

  .count {
    width: 6rem;
    min-height: 44px;
  }

  .keep {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
    font-size: 15px;
    color: var(--text);
  }

  .now {
    font-size: 14px;
    color: var(--text-2);
  }

  @media (max-width: 480px) {
    .loop {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
