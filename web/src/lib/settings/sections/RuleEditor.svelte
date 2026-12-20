<script>
  import ChoiceRows from '../ChoiceRows.svelte';
  import DurationInput from '../DurationInput.svelte';
  import Field from '../Field.svelte';
  import NameList from '../NameList.svelte';
  import SettingsIcon from '../SettingsIcon.svelte';
  import Switch from '../Switch.svelte';
  import { words } from '../duration.js';
  import { ACTIONS, KINDS, METRICS, NAME, isPercent, needsTargets } from '../rules.js';

  // One alert rule, opened from the list: its fields to change, or, for a
  // rule the dashboard may not change, the same things as text.
  //
  // rule      what the form holds for it now (the draft)
  // base      what the file holds, or null for a rule being added
  // file      the rule as GET /api/config returned it, for what the form
  //           does not edit (lock_reason, keys watch does not read)
  // problems  what the browser says is missing or wrong, by field
  // onDisk    { field: value } for an edited field the file also changed,
  //           after "Reload and keep my changes"
  // error     { field, message } from the last refused save about this rule
  let {
    rule,
    base = null,
    file = null,
    readonly = false,
    problems = {},
    onDisk = null,
    targets = [],
    tried = false,
    error = null,
    path = '',
    legacy = false,
    onchange,
    onremove,
    onundo,
    onback,
  } = $props();

  const COOLDOWN_DEFAULT = '5m';

  // A name that is taken or not usable is said as it is typed; the rest
  // waits for a Save, so a rule being filled in is not covered in red.
  const live = (field) => tried || (field === 'name' && rule.name && rule.name !== (base?.name ?? ''));
  const said = (field) => (error && error.field === field ? error.message : '') || (live(field) ? problems[field] ?? '' : '');
  const removed = $derived(Boolean(rule.remove));
  const kind = $derived(rule.kind || 'docker');
  const picks = $derived(targets.filter((t) => (t.kind || 'docker') === kind).map((t) => t.container));

  // Changing what the names are keeps the names. Said, rather than cleared,
  // so a kind picked by mistake loses nothing: the names that were chosen as
  // something else, or that the watch list knows only as something else.
  // For a new rule, the kind each name was picked under.
  let pickedAs = $state({});
  const kindOne = $derived(KINDS.find((k) => k.value === kind)?.one ?? kind);
  const recheck = $derived.by(() => {
    if (readonly || !rule.watch.length) return [];
    const kindChanged = base ? (rule.kind || 'docker') !== (base.kind || 'docker') : false;
    return rule.watch.filter((n) => {
      const listed = targets.filter((t) => t.container === n).map((t) => t.kind || 'docker');
      if (listed.length) return !listed.includes(kind);
      return kindChanged || (!base && pickedAs[n] && pickedAs[n] !== kind);
    });
  });

  const label = (list, value) => list.find((c) => c.value === value)?.label ?? value;

  // Keys a hand-written rule can carry that watch does not read. Shown, so
  // nobody is left wondering why a "for 5 minutes" never waited.
  const unread = $derived(
    [
      file?.duration ? `duration: ${file.duration}` : '',
      file?.max_retries ? `max_retries: ${file.max_retries}` : '',
      file?.notify ? `notify: ${file.notify}` : '',
    ].filter(Boolean)
  );

  let nameBox = $state();
  $effect(() => {
    nameBox?.setCustomValidity(problems.name ?? '');
  });

  let heading = $state();
  $effect(() => {
    heading?.focus({ preventScroll: true });
  });

  function set(patch) {
    onchange?.({ ...rule, ...patch });
  }

  function pickMetric(metric) {
    const patch = { metric };
    if (isPercent(metric) && rule.threshold === null) patch.threshold = metric === 'cpu' ? 90 : 85;
    set(patch);
  }

  let lastCooldown = $state('');
  function waitBetween(on) {
    if (!on) lastCooldown = rule.cooldown;
    set({ cooldown: on ? lastCooldown || COOLDOWN_DEFAULT : '' });
  }

  const dur = (d) => words(d, ['s', 'm', 'h']) || d;

  // "Also changed on disk" for one field of this rule, in the words the
  // field is shown in.
  const show = {
    name: (v) => v,
    metric: (v) => label(METRICS, v),
    threshold: (v) => (v === null || v === undefined ? 'none' : `${v}%`),
    action: (v) => label(ACTIONS, v),
    kind: (v) => label(KINDS, v || 'docker'),
    watch: (v) => (v?.length ? v.join(', ') : 'none'),
    cooldown: (v) => (v ? dur(v) : 'no wait'),
  };
  const disk = (field) => (onDisk && field in onDisk ? `Also changed on disk, to ${show[field](onDisk[field])}. Yours is kept; check it before saving.` : '');
  const nameCheck = (n) => (NAME.test(n) ? '' : 'Use letters, digits, - _ and ., not starting with -.');
</script>

<div class="rule" class:removed>
  <button type="button" class="back" onclick={onback}>
    <SettingsIcon name="back" size={18} />All rules
  </button>

  <div class="settings-block">
    <h3 class="name" tabindex="-1" bind:this={heading}>{base?.name || rule.name || 'New rule'}</h3>

    {#if file?.locked && !legacy}
      <div class="locked">
        <SettingsIcon name="lock" size={18} />
        <div>
          <strong>Read only here.</strong>
          <p>{file.lock_reason}</p>
          <p class="where">Edit it in <code>{path}</code> under <code>alerts.rules</code>.</p>
        </div>
      </div>
    {/if}

    {#if removed}
      <div class="gone" role="status">
        <p><strong>Deleted when you save.</strong> Until then it is still in the file, and watch still runs it.</p>
        <button type="button" class="btn" onclick={onundo}>Keep this rule</button>
      </div>
    {/if}

    {#if error && !error.field}
      <p class="item-error" role="alert"><SettingsIcon name="warn" size={16} /><span>{error.message}</span></p>
    {/if}

    {#if !readonly && !removed}
      <Field
        label="Name"
        configKey="name"
        changed={Boolean(base) && rule.name !== base.name}
        error={said('name')}
        diskNote={disk('name')}
        hint={base && rule.name !== base.name ? `Renamed from ${base.name}.` : 'Letters, digits, - _ or .'}
      >
        {#snippet children(id)}
          <input
            {id}
            bind:this={nameBox}
            class="name-in"
            required
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            value={rule.name}
            oninput={(e) => set({ name: e.currentTarget.value.trim() })}
            onkeydown={(e) => {
              // Enter in the name box is not a Save of every rule.
              if (e.key === 'Enter') e.preventDefault();
            }}
          />
        {/snippet}
      </Field>
    {/if}

    <Field
      label="What to check"
      configKey="metric"
      {readonly}
      display={label(METRICS, rule.metric)}
      changed={Boolean(base) && rule.metric !== base.metric}
      error={said('metric')}
        diskNote={disk('metric')}
        labelFor={false}
    >
      {#snippet children()}
        <ChoiceRows name="metric" label="What to check" choices={METRICS} value={rule.metric} required onchange={pickMetric} />
      {/snippet}
    </Field>

    {#if isPercent(rule.metric)}
      <Field
        label="At or above"
        configKey="threshold"
        {readonly}
        display={`${rule.threshold}%`}
        changed={Boolean(base) && rule.threshold !== base.threshold}
        error={said('threshold')}
        diskNote={disk('threshold')}
        hint={readonly ? '' : '1 to 100. It trips on the first check that reads this much.'}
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
              value={rule.threshold ?? ''}
              oninput={(e) => set({ threshold: e.currentTarget.value === '' ? null : Number(e.currentTarget.value) })}
            />
            <span class="unit">%</span>
          </span>
        {/snippet}
      </Field>
    {/if}
  </div>

  <div class="settings-block">
    <Field
      label="Then"
      configKey="action"
      {readonly}
      display={rule.action === 'exec' ? 'Runs a command' : label(ACTIONS, rule.action)}
      changed={Boolean(base) && rule.action !== base.action}
      error={said('action')}
        diskNote={disk('action')}
        labelFor={false}
      hint={readonly ? '' : 'Rules that run a command are written in config.yaml, not here.'}
    >
      {#snippet children()}
        <ChoiceRows name="action" label="Then" choices={ACTIONS} value={rule.action} required onchange={(action) => set({ action })} />
      {/snippet}
    </Field>
    {#if rule.action === 'exec'}
      <p class="hint">The command itself isn't shown: the dashboard is never sent it.</p>
    {/if}

    {#if needsTargets(rule)}
      <Field
        label="They are"
        configKey="kind"
        {readonly}
        display={label(KINDS, kind)}
        changed={Boolean(base) && rule.kind !== base.kind}
        error={said('kind')}
        diskNote={disk('kind')}
        labelFor={false}
      >
        {#snippet children()}
          <div class="kinds" role="radiogroup" aria-label="They are">
            {#each KINDS as k (k.value)}
              <label class="kind" class:on={kind === k.value}>
                <input
                  type="radio"
                  name="kind"
                  value={k.value}
                  checked={kind === k.value}
                  onchange={() => set({ kind: k.value === 'docker' && base?.kind !== 'docker' ? '' : k.value })}
                />
                {k.label}
              </label>
            {/each}
          </div>
        {/snippet}
      </Field>

      {#if recheck.length}
        <p class="kind-note" role="note">
          <SettingsIcon name="warn" size={16} />
          <span>
            {recheck.join(', ')} {recheck.length === 1 ? 'was' : 'were'} picked as something other than a {kindOne}. Changing
            what they are keeps the names; check each is a {kindOne}, or remove it.
          </span>
        </p>
      {/if}

      <Field
        label={rule.metric === 'container' ? 'Which ones' : 'What to restart'}
        configKey="watch"
        {readonly}
        display={rule.watch.join(', ') || 'None'}
        changed={Boolean(base) && JSON.stringify(rule.watch) !== JSON.stringify(base.watch)}
        error={said('watch')}
        diskNote={disk('watch')}
        hint={readonly ? '' : 'Pick from the watch list, or type a name.'}
      >
        {#snippet children(id)}
          <NameList
            {id}
            label={rule.metric === 'container' ? 'Which ones' : 'What to restart'}
            names={rule.watch}
            suggestions={picks}
            placeholder="Name"
            check={nameCheck}
            missing={problems.watch ?? ''}
            onchange={(watch) => {
              for (const n of watch) if (!(n in pickedAs)) pickedAs[n] = kind;
              set({ watch });
            }}
          />
        {/snippet}
      </Field>
    {/if}
  </div>

  <div class="settings-block">
    <Field
      label="Don't trip again within"
      configKey="cooldown"
      {readonly}
      display={rule.cooldown ? dur(rule.cooldown) : 'No wait: it trips on every check while it lasts'}
      changed={Boolean(base) && rule.cooldown !== base.cooldown}
      error={said('cooldown')}
        diskNote={disk('cooldown')}
        labelFor={false}
      hint={readonly || rule.cooldown
        ? ''
        : 'Without a wait it trips, and messages you, on every check while it lasts: every 30 seconds unless watch was started with another --interval.'}
    >
      {#snippet children(id)}
        <Switch checked={Boolean(rule.cooldown)} label="Wait before tripping again" onchange={waitBetween} />
        {#if rule.cooldown}
          <DurationInput
            {id}
            label="Don't trip again within"
            value={rule.cooldown}
            fallback={COOLDOWN_DEFAULT}
            units={['s', 'm', 'h']}
            onchange={(cooldown) => set({ cooldown })}
          />
        {/if}
      {/snippet}
    </Field>

    {#if unread.length}
      <p class="hint">
        Also in the file: {#each unread as u, i}<code>{u}</code>{i < unread.length - 1 ? ', ' : ''}{/each}. Watch
        doesn't read {unread.length === 1 ? 'that key' : 'those keys'}, so {unread.length === 1 ? 'it changes' : 'they change'}
        nothing. Every rule messages every channel set up in Notifications.
      </p>
    {/if}
  </div>

  {#if !readonly}
    <div class="remove">
      {#if !removed}
        <button type="button" class="btn danger-text" onclick={onremove}>{base ? 'Delete this rule' : 'Remove this new rule'}</button>
        <p class="hint">{base ? 'Deleting waits for Save, like any other change.' : 'It is not in the file yet.'}</p>
      {/if}
    </div>
  {/if}
</div>

<style>
  .rule {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .back {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    align-self: flex-start;
    min-height: 44px;
    padding: 0 8px 0 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: inherit;
    font-size: 15px;
    font-weight: 600;
    cursor: pointer;
  }

  .name {
    font-size: 18px;
    font-weight: 800;
    overflow-wrap: anywhere;
    outline: none;
  }

  .removed .name {
    text-decoration: line-through;
    color: var(--text-2);
  }

  .locked {
    display: flex;
    gap: 12px;
    align-items: flex-start;
    padding: 14px;
    border-radius: 14px;
    background: var(--bg);
    color: var(--text-2);
    font-size: 14px;
  }

  .locked strong {
    color: var(--text);
    font-size: 15px;
  }

  .locked p {
    margin-top: 2px;
    overflow-wrap: anywhere;
  }

  .locked :global(svg) {
    margin-top: 2px;
  }

  .gone {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 10px 14px;
    padding: 12px 14px;
    border-radius: 14px;
    background: var(--bad-weak);
    font-size: 14px;
    color: var(--text);
  }

  .gone p {
    flex: 1 1 220px;
  }

  .gone .btn {
    min-height: 44px;
  }

  .item-error {
    display: flex;
    gap: 6px;
    align-items: flex-start;
    font-size: 14px;
    line-height: 1.45;
  }

  .item-error {
    color: var(--bad-text);
  }

  .kind-note {
    display: flex;
    gap: 6px;
    align-items: flex-start;
    padding: 8px 10px;
    border-radius: 10px;
    background: var(--warn-weak);
    color: var(--warn-text);
    font-size: 14px;
    line-height: 1.45;
  }

  .kind-note :global(svg),
  .item-error :global(svg) {
    margin-top: 2px;
  }

  .name-in {
    width: 100%;
    max-width: 22rem;
    min-height: 44px;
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

  .kinds {
    display: inline-flex;
    flex-wrap: wrap;
    align-self: flex-start;
    gap: 4px;
    padding: 3px;
    border-radius: 22px;
    background: var(--field);
  }

  .kind {
    display: inline-flex;
    align-items: center;
    min-height: 44px;
    padding: 0 14px;
    border-radius: 999px;
    font-size: 15px;
    font-weight: 600;
    color: var(--text-2);
    cursor: pointer;
  }

  .kind:focus-within {
    outline: 2px solid var(--focus);
  }

  .kind.on {
    background: var(--card);
    color: var(--text);
    box-shadow: var(--shadow-tab);
  }

  .kind input {
    position: absolute;
    opacity: 0;
    width: 1px;
    height: 1px;
    min-height: 0;
    padding: 0;
    pointer-events: none;
  }

  .hint {
    font-size: 14px;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .remove {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .danger-text {
    min-height: 44px;
    padding-left: 0;
    color: var(--bad-text);
  }

</style>
