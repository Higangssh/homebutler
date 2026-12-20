<script>
  import { onMount, tick, untrack } from 'svelte';
  import { getWatch, saveAlertRules } from '../../api.js';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import SettingsIcon from '../SettingsIcon.svelte';
  import { SectionForm } from '../form.svelte.js';
  import {
    NEW_RULE,
    blankRule,
    checkRule,
    isNewKey,
    ruleKey,
    ruleLine,
    ruleOf,
    rulePatches,
    ruleTitle,
    ruleValues,
    takenNames,
  } from '../rules.js';
  import RuleEditor from './RuleEditor.svelte';

  // The rules watch checks on every round: a list, each rule in words, and
  // one rule open at a time to change. Every change waits in the dock, a
  // deletion included, and one Save sends them all.
  //
  // A rule that runs a command, or that shares keys with another through a
  // YAML anchor, opens read-only with the server's reason. Rules still in
  // ~/.homebutler/alerts.yaml are all read-only, with no Add, until they are
  // moved into the config file.
  let { section, ctx } = $props();

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => ruleValues(config.alert_rules),
    send: (changes, { revision }) => saveAlertRules(revision, rulePatches(changes, form.base)),
    // A rule is one value; a reload after a 409 keeps only the fields that
    // were edited, over the rule as the file now has it.
    perField: true,
  });

  const ar = $derived(ctx.config.alert_rules ?? { source: 'config', path: '', editable: true, rules: [] });
  const legacy = $derived(ar.source === 'legacy');
  const canEdit = $derived(ctx.editable && ar.editable && !legacy);

  // Every rule, in the file's order, then the ones being added.
  const rows = $derived.by(() => {
    const out = [];
    for (const r of ar.rules ?? []) {
      const key = ruleKey(r.name);
      const editable = canEdit && !r.locked;
      const rule = editable ? form.draft[key] ?? ruleOf(r) : ruleOf(r);
      out.push({ key: editable ? key : `file:${r.name}`, rule, base: editable ? form.base[key] ?? null : null, file: r, editable });
    }
    for (const key of Object.keys(form.draft)) {
      if (isNewKey(key)) out.push({ key, rule: form.draft[key], base: null, file: null, editable: true, isNew: true });
    }
    return out;
  });

  let open = $state('');
  let tried = $state(false);
  let next = 1;
  const current = $derived(rows.find((r) => r.key === open) ?? null);

  // A rule that went away (saved under a new name, discarded, added and
  // saved) takes its screen with it.
  $effect(() => {
    if (open && !current) open = '';
  });

  // The name a rule has in the file, which is the name the server's errors
  // use for it; a new rule's is the one typed.
  const serverName = (row) => row.base?.name ?? row.rule.name;

  function errorOf(row) {
    const prefix = ruleKey(serverName(row));
    const message = form.errorFor(prefix);
    if (!message) return null;
    const rest = form.errorKey.slice(prefix.length);
    const m = rest.match(/^\.(\w+)/);
    const field = m ? (m[1] === 'rename' ? 'name' : m[1]) : '';
    return { field, message: message.replace(/^alerts\.rules\[[^\]]*\](?:\.[\w[\]]+)?:\s*/, '') };
  }

  // A refusal about one rule opens that rule, so the sentence is next to the
  // field it is about rather than only in the dock.
  $effect(() => {
    const key = form.errorKey;
    if (!key.startsWith('alerts.rules[')) return;
    const hit = untrack(() => rows.find((r) => r.editable && key.startsWith(ruleKey(serverName(r)))));
    if (hit) open = hit.key;
  });

  const taken = (row) => takenNames(rows, row);
  const problemsOf = (row) => checkRule(row.rule, taken(row), row.base?.name ?? '');

  let watchList = $state([]);
  onMount(async () => {
    try {
      watchList = (await getWatch())?.targets ?? [];
    } catch {
      watchList = [];
    }
  });

  let listTop = $state();
  async function back() {
    const was = open;
    open = '';
    await tick();
    listTop?.querySelector(`[data-key="${CSS.escape(was)}"]`)?.focus();
  }

  function add() {
    const key = `${NEW_RULE}${next++}`;
    form.set(key, blankRule());
    tried = false;
    open = key;
  }

  function change(row, rule) {
    // The refusal was about what is being changed now; it stops being true
    // the moment it is edited, and the next Save says again if it still is.
    if (errorOf(row)) form.errorKey = '';
    form.set(row.key, rule);
  }

  function remove(row) {
    if (row.isNew) {
      delete form.draft[row.key];
      open = '';
      return;
    }
    form.set(row.key, { ...row.rule, remove: true });
  }

  function undo(row) {
    const { remove: _gone, ...rest } = row.rule;
    form.set(row.key, rest);
  }

  // The browser checks the fields on screen; a rule changed and then left
  // for the list is checked here, and opened if something in it is missing.
  function submit(event) {
    event.preventDefault();
    tried = true;
    for (const row of rows) {
      if (!row.editable || row.rule.remove || !form.isChanged(row.key)) continue;
      if (Object.keys(problemsOf(row)).length) {
        open = row.key;
        return;
      }
    }
    // Nothing left to send (a deletion of a rule that is already gone from
    // the file): there is nothing to save, so nothing is sent.
    if (!rulePatches(form.changes(), form.base).length) {
      form.discard();
      return;
    }
    form.save();
  }

  // What "Reload and keep my changes" could not keep, in words.
  function droppedLine(d) {
    const name = d.key.replace(/^alerts\.rules\[(.*)\]$/, '$1');
    const gone = !(ar.rules ?? []).some((r) => r.name === name);
    return gone
      ? `${name} is no longer in the file, so your ${d.value.remove ? 'deletion of it' : 'changes to it'} were dropped.`
      : `${name} can no longer be changed here (${(ar.rules ?? []).find((r) => r.name === name)?.lock_reason ?? 'it is locked'}), so your changes to it were dropped.`;
  }

  $effect(() => {
    if (!form.dirty) tried = false;
  });

  const anyLocked = $derived(!legacy && (ar.rules ?? []).some((r) => r.locked));
</script>

<ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />

{#snippet list()}
  <div class="rules-list" bind:this={listTop}>
    {#if legacy}
      <div class="legacy" role="note">
        <SettingsIcon name="lock" size={18} />
        <div>
          <p><strong>Read from <code>{ar.path}</code>, which the dashboard does not change.</strong></p>
          <p>
            Move the rules into <code>alerts.rules</code> in the config file to edit them here. Until then, adding the first
            notification channel or removing the last one is refused too, because watch would switch which file it reads.
          </p>
        </div>
      </div>
    {/if}

    {#if form.dropped.length}
      <div class="dropped" role="alert">
        <SettingsIcon name="sync" size={18} />
        <div>
          <p><strong>Reloaded. Some of your changes could not be kept:</strong></p>
          <ul>
            {#each form.dropped as d (d.key)}<li>{droppedLine(d)}</li>{/each}
          </ul>
        </div>
      </div>
    {/if}

    {#if rows.length}
      <ul class="rows">
        {#each rows as row (row.key)}
          {@const err = errorOf(row)}
          <li>
            <button type="button" class="rrow" class:gone={row.rule.remove} data-key={row.key} onclick={() => (open = row.key)}>
              <span class="grow">
                <span class="t">{ruleTitle(row.rule)}</span>
                <span class="s">
                  {#if row.file?.locked && !legacy}
                    {row.rule.name} · {row.file.lock_reason}
                  {:else}
                    {ruleLine(row.rule)}
                  {/if}
                </span>
                <span class="tags">
                  {#if row.file?.locked && !legacy}<span class="pill">Locked</span>{/if}
                  {#if row.isNew}<span class="pill info">New, not saved</span>{/if}
                  {#if row.rule.remove}<span class="pill bad">Deleted when you save</span>
                  {:else if !row.isNew && row.editable && form.isChanged(row.key)}<span class="pill info">Changed</span>{/if}
                  {#if err}<span class="pill bad">Not saved: open it to see why</span>{/if}
                </span>
              </span>
              <SettingsIcon name="chevron" size={18} />
            </button>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="empty">
        No rules yet. A rule checks CPU, memory, a disk or a container on every watch round, and messages you or restarts
        something when it trips.
      </p>
    {/if}

    {#if anyLocked}
      <p class="where">Locked rules are in <code>{ar.path}</code> under <code>alerts.rules</code>.</p>
    {/if}

    {#if canEdit}
      <button type="button" class="btn add" onclick={add}>Add a rule</button>
    {/if}
  </div>
{/snippet}

{#snippet body()}
  {#if current}
    <RuleEditor
      rule={current.rule}
      base={current.base}
      file={current.file}
      readonly={!current.editable || Boolean(current.rule.remove)}
      problems={current.editable && !current.rule.remove ? problemsOf(current) : {}}
      onDisk={form.onDisk[current.key] ?? null}
      targets={watchList}
      {tried}
      error={errorOf(current)}
      path={ar.path}
      {legacy}
      onchange={(rule) => change(current, rule)}
      onremove={() => remove(current)}
      onundo={() => undo(current)}
      onback={back}
    />
  {:else}
    {@render list()}
  {/if}
{/snippet}

{#if canEdit}
  <form class="alert-rules" onsubmit={submit}>
    {@render body()}
    <SaveDock {form} section={section.id} title={section.title} note="Watch and alerts pick them up when they next start." />
  </form>
{:else}
  <div class="alert-rules">{@render body()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .alert-rules,
  .rules-list {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .legacy {
    display: flex;
    gap: 12px;
    align-items: flex-start;
    padding: 14px 16px;
    border-radius: var(--radius);
    background: var(--card);
    font-size: 14px;
    line-height: 1.55;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .legacy strong {
    color: var(--text);
  }

  .legacy p + p {
    margin-top: 4px;
  }

  .legacy :global(svg) {
    margin-top: 3px;
  }

  .dropped {
    display: flex;
    gap: 12px;
    align-items: flex-start;
    padding: 14px 16px;
    border-radius: var(--radius);
    background: var(--warn-weak);
    color: var(--warn-text);
    font-size: 14px;
    overflow-wrap: anywhere;
  }

  .dropped ul {
    margin-top: 4px;
    padding-left: 18px;
  }

  .dropped :global(svg) {
    margin-top: 2px;
  }

  .rows {
    list-style: none;
    padding: 0;
    border-radius: var(--radius);
    background: var(--card);
    overflow: hidden;
  }

  .rows li + li {
    border-top: 1px solid var(--line);
  }

  .rrow {
    display: flex;
    align-items: center;
    gap: 12px;
    width: 100%;
    min-height: 56px;
    padding: 12px 16px;
    border: 0;
    background: none;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }

  .rrow:hover {
    background: var(--bg);
  }

  .rrow :global(svg) {
    color: var(--text-3);
  }

  .grow {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }

  .t {
    font-size: 15px;
    font-weight: 700;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .s {
    font-size: 14px;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .gone .t,
  .gone .s {
    text-decoration: line-through;
    color: var(--text-3);
  }

  .tags {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .tags:empty {
    display: none;
  }

  .tags .pill {
    margin-top: 4px;
  }

  .empty,
  .where {
    font-size: 14px;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .empty {
    padding: 16px;
    border-radius: var(--radius);
    background: var(--card);
  }

  .add {
    align-self: flex-start;
    min-height: 44px;
  }
</style>
