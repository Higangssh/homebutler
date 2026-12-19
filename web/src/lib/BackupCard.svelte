<script module>
  // The last drill run from this page, kept across tab switches. Nothing on
  // the server answers "when was the last drill" over HTTP yet — the records
  // are on disk for doctor — so this is the only one the card can speak for,
  // and it says so when there is none.
  let remembered = null;
</script>

<script>
  import { onMount } from 'svelte';
  import Icon from './Icon.svelte';
  import ConfirmByName from './ConfirmByName.svelte';
  import ReadOnlyHint from './ReadOnlyHint.svelte';
  import { getBackups, getConfig, createBackup, drillBackup, restoreBackup } from './api.js';

  let { canAct = false } = $props();

  let archives = $state(null);
  let settings = $state(null);
  let error = $state('');

  // Creating, drilling and restoring each hold the whole card: two of them at
  // once would be reading volumes while another writes them.
  let busy = $state('');
  let actionError = $state(null);
  let created = $state(null);
  let drill = $state(remembered);
  let restoring = $state(null);
  let restored = $state(null);

  async function load() {
    const [list, cfg] = await Promise.all([getBackups(), getConfig().catch(() => null)]);
    archives = [...(list ?? [])].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
    settings = cfg?.backup ?? null;
  }

  onMount(async () => {
    try {
      await load();
    } catch (err) {
      error = err.message;
    }
  });

  async function run(label, work, failure) {
    if (busy) return null;
    busy = label;
    actionError = null;
    try {
      return await work();
    } catch (err) {
      actionError = { ...failure, message: err.message };
      return null;
    } finally {
      busy = '';
    }
  }

  async function create() {
    created = null;
    restored = null;
    const answer = await run('create', createBackup, {
      what: 'Could not create a backup',
      next: 'Nothing was written. Check that Docker is running and the compose projects are up, then try again.',
    });
    if (!answer) return;
    created = answer;
    await load().catch((err) => (error = err.message));
  }

  async function runDrill() {
    restored = null;
    const answer = await run('drill', drillBackup, {
      what: 'The drill did not run',
      next: 'Nothing was left running. Check that Docker can start containers on this machine, then run it again.',
    });
    if (!answer) return;
    // One app answers a DrillResult; every app answers a DrillReport.
    const results = answer.results ?? [answer];
    drill = { at: Date.now(), results, passed: results.filter((r) => r.passed).length };
    remembered = drill;
  }

  async function restore(archive) {
    const answer = await run('restore', () => restoreBackup(archive.path), {
      what: 'The restore did not finish',
      next: '',
    });
    if (!answer) return;
    restoring = null;
    created = null;
    restored = answer;
  }

  function closeRestore() {
    restoring = null;
    actionError = null;
  }

  // ---- Reading what the server sends ----------------------------------

  // Sizes arrive as backup.FormatSize writes them, in binary units.
  const UNITS = { B: 1, KB: 1024, MB: 1024 ** 2, GB: 1024 ** 3, TB: 1024 ** 4 };

  function bytesOf(text) {
    const m = /^\s*([\d.]+)\s*([KMGT]?I?B?)\s*$/i.exec(text ?? '');
    if (!m) return 0;
    const unit = m[2].toUpperCase().replace('I', '') || 'B';
    const full = unit.endsWith('B') ? unit : `${unit}B`;
    return parseFloat(m[1]) * (UNITS[full] ?? 1);
  }

  function sizeText(bytes) {
    if (bytes >= UNITS.GB) return `${(bytes / UNITS.GB).toFixed(1)} GB`;
    if (bytes >= UNITS.MB) return `${(bytes / UNITS.MB).toFixed(1)} MB`;
    return `${Math.round(bytes / UNITS.KB)} KB`;
  }

  // A limit as the person wrote it, with a space before the unit.
  function limitText(text) {
    return String(text).replace(/^\s*([\d.]+)\s*/, '$1 ');
  }

  function ago(value) {
    const at = typeof value === 'number' ? value : Date.parse(value);
    const minutes = Math.round((Date.now() - at) / 60000);
    if (minutes < 1) return 'just now';
    if (minutes < 60) return `${minutes}m ago`;
    const hours = Math.round(minutes / 60);
    if (hours < 48) return `${hours}h ago`;
    return `${Math.round(hours / 24)}d ago`;
  }

  function exact(value) {
    return new Date(value).toLocaleString();
  }

  function plural(n, one, many = `${one}s`) {
    return `${n} ${n === 1 ? one : many}`;
  }

  const folder = $derived(
    settings?.path || (archives?.[0]?.path ? archives[0].path.replace(/\/[^/]*$/, '') : '')
  );

  const latest = $derived(archives?.[0] ?? null);

  // What the newest archive holds is only known when this page made it: the
  // list carries names, sizes and dates, and reading a manifest means opening
  // the archive.
  const latestApps = $derived(
    created && latest && created.archive === latest.path ? created.services?.length ?? 0 : 0
  );

  const retention = $derived.by(() => {
    const r = settings?.retention;
    if (!r) return null;
    const count = archives?.length ?? 0;
    const used = (archives ?? []).reduce((sum, a) => sum + bytesOf(a.size), 0);
    const max = r.max_archives > 0 ? r.max_archives : 0;
    const cap = r.max_bytes ? bytesOf(r.max_bytes) : 0;
    if (!max && !cap) return { off: true };

    const byCount = max ? count / max : 0;
    const byBytes = cap ? used / cap : 0;
    // The figure shown is the one closer to its limit, which is the one that
    // decides the next prune; the bar follows the same figure.
    const value =
      byBytes > byCount
        ? `${sizeText(used)} / ${limitText(r.max_bytes)}`
        : `${count} / ${plural(max, 'archive')}`;
    let policy;
    if (max && cap) policy = `Keep ${plural(max, 'archive')} or ${limitText(r.max_bytes)}, whichever comes first`;
    else if (max) policy = `Keep the newest ${plural(max, 'archive')}`;
    else policy = `Keep up to ${limitText(r.max_bytes)} of archives`;
    return { value, policy, fill: Math.min(1, Math.max(byCount, byBytes)) };
  });

  function checks(result) {
    const parts = [];
    parts.push(result.integrity ? `${plural(result.file_count, 'file')} read back` : 'Archive did not read back');
    if (result.integrity) parts.push(result.booted ? `booted in ${result.boot_seconds}s` : 'did not boot');
    if (result.booted) {
      parts.push(result.health_status ? `answered ${result.health_status}` : 'did not answer');
    }
    return parts.join(' · ');
  }

  function archiveName(path) {
    return (path ?? '').split('/').pop();
  }
</script>

<div class="card backup">
  <div class="card-header">
    <h2>Backup</h2>
    {#if archives}
      <span class="sub">
        {plural(archives.length, 'archive')}{#if folder}&nbsp;in <code class="folder">{folder}</code>{/if}
      </span>
    {/if}
    <!-- With nothing archived the empty state carries the one button there
         is, and a drill has nothing to read. -->
    {#if canAct && archives?.length && !error}
      <div class="end head-actions">
        <button class="btn" onclick={runDrill} disabled={!!busy}>
          {busy === 'drill' ? 'Drilling…' : 'Run drill'}
        </button>
        <button class="btn primary" onclick={create} disabled={!!busy}>
          {busy === 'create' ? 'Creating…' : 'Create backup'}
        </button>
      </div>
    {/if}
  </div>

  {#if error}
    <div class="notice bad" role="alert">
      <p><strong>Could not read the backups.</strong> {error}</p>
      <p class="next">Check that the backup folder exists and homebutler can read it, then reload this page.</p>
    </div>
  {:else if !archives}
    <p class="loading">Reading the backup folder…</p>
  {:else}
    {#if busy === 'create' || busy === 'drill'}
      <p class="progress" role="status">
        <span class="spinner" aria-hidden="true"></span>
        {#if busy === 'create'}
          Creating a backup. Volumes are read while the apps run, so a large one takes a few minutes.
        {:else}
          Running a drill. Each app boots on its own network from the newest archive, which can take a few minutes.
        {/if}
      </p>
    {/if}

    {#if actionError && !restoring}
      <div class="notice bad" role="alert">
        <p><strong>{actionError.what}.</strong> {actionError.message}</p>
        {#if actionError.next}<p class="next">{actionError.next}</p>{/if}
      </div>
    {/if}

    {#if created}
      <div class="notice done" role="status">
        <span class="mark ok"><Icon name="check" size={16} /></span>
        <p>
          Created <strong class="file">{archiveName(created.archive)}</strong>:
          {created.size}, {plural(created.services?.length ?? 0, 'app')}, {plural(created.volumes ?? 0, 'volume')}.
          {#if created.pruned?.removed?.length}
            Retention removed {plural(created.pruned.removed.length, 'older archive')}.
          {/if}
          {#if created.skipped?.length}
            Left out: {created.skipped.join(', ')}.
          {/if}
        </p>
      </div>
    {/if}

    {#if restored}
      <div class="notice done" class:warn={restored.refused?.length} role="status">
        <p>
          Restored {plural(restored.volumes ?? 0, 'volume')} for {(restored.services ?? []).join(', ') || 'no services'}
          from <strong class="file">{archiveName(restored.archive)}</strong>.
        </p>
        {#if restored.refused?.length}
          <ul class="refused">
            {#each restored.refused as m}
              <li>Not restored: {m.service} {m.type} {m.target} — {m.reason}</li>
            {/each}
          </ul>
        {/if}
      </div>
    {/if}

    <div class="stats">
      <div class="stat">
        <span class="stat-label">Last archive</span>
        {#if latest}
          <span class="stat-value" title={exact(latest.created_at)}>{ago(latest.created_at)}</span>
          <span class="stat-meta">{latest.size}{#if latestApps} · {plural(latestApps, 'app')}{/if}</span>
        {:else}
          <span class="stat-value muted-value">None yet</span>
          <span class="stat-meta">Nothing has been archived here.</span>
        {/if}
      </div>

      <div class="stat">
        <span class="stat-label">Last drill</span>
        {#if drill}
          <span class="stat-value">
            {ago(drill.at)}
            {#if drill.passed === drill.results.length}
              <span class="pill ok">Passed</span>
            {:else}
              <span class="pill bad">Failed</span>
            {/if}
          </span>
          <span class="stat-meta">{drill.passed} of {plural(drill.results.length, 'app')} came back</span>
        {:else}
          <span class="stat-value muted-value">None from this page</span>
          <span class="stat-meta">
            {#if canAct && archives.length}Run one to see whether the newest archive restores.{:else}<code>homebutler doctor</code> reports the drill history.{/if}
          </span>
        {/if}
      </div>

      <div class="stat">
        <span class="stat-label">Retention</span>
        {#if !retention}
          <span class="stat-value muted-value">Not reported</span>
          <span class="stat-meta">This server does not say. See <code>backup.retention</code> in its config.</span>
        {:else if retention.off}
          <span class="stat-value">Keep all</span>
          <span class="stat-meta">Nothing is pruned. Set <code>backup.retention</code> in the config to cap it.</span>
        {:else}
          <span class="stat-value num">{retention.value}</span>
          <div class="bar" role="presentation"><i style="width: {Math.round(retention.fill * 100)}%"></i></div>
          <span class="stat-meta">{retention.policy}</span>
        {/if}
      </div>
    </div>

    {#if drill}
      <section class="drill" aria-label="Drill result">
        <div class="drill-head">
          {#if drill.passed === drill.results.length}
            <span class="pill ok">Passed</span>
          {:else}
            <span class="pill bad">Failed</span>
          {/if}
          <strong>
            {drill.passed} of {plural(drill.results.length, 'app')} came back from
            <span class="file">{archiveName(drill.results[0]?.archive)}</span>
          </strong>
        </div>
        <ul class="checks">
          {#each drill.results as result}
            <li>
              <span class="mark" class:ok={result.passed} class:bad={!result.passed}>
                <Icon name={result.passed ? 'check' : 'alert'} size={16} />
              </span>
              <span class="grow">
                <span class="app">{result.app}</span>
                <span class="meta">{checks(result)}</span>
                {#if result.error}<span class="why">{result.error}</span>{/if}
              </span>
            </li>
          {/each}
        </ul>
        <p class="hint">
          A pass means the archive is not corrupt and the app starts on it, not that every row is there.
          The copy that ran is removed either way.
        </p>
      </section>
    {/if}

    {#if archives.length === 0}
      <div class="empty-state">
        <p class="empty-title">No archives yet</p>
        <p class="empty-body">
          A backup reads the volumes and bind mounts of every running Docker compose project into one
          <code>.tar.gz</code>, with a manifest naming each service and what it mounted, so a restore can
          put the data back where it came from.
        </p>
        {#if canAct}
          <button class="btn primary" onclick={create} disabled={!!busy}>
            {busy === 'create' ? 'Creating…' : 'Create backup'}
          </button>
        {/if}
      </div>
    {:else}
      <h3 class="subhead">Archives</h3>
      <table class="list archives">
        <thead>
          <tr>
            <th>Name</th>
            <th class="right">Size</th>
            <th class="right">Created</th>
            {#if canAct}<th><span class="visually-hidden">Restore</span></th>{/if}
          </tr>
        </thead>
        <tbody>
          {#each archives as archive (archive.path)}
            <tr>
              <td class="name-cell">
                <span class="file" title={archive.path}>{archive.name}</span>
                {#if created?.archive === archive.path}<span class="pill info">New</span>{/if}
                <span class="phone-meta meta num">{archive.size} · {ago(archive.created_at)}</span>
              </td>
              <td class="right num wide-only">{archive.size}</td>
              <td class="right num wide-only" title={exact(archive.created_at)}>{ago(archive.created_at)}</td>
              {#if canAct}
                <td class="right">
                  <button
                    class="btn text"
                    aria-label="Restore {archive.name}"
                    onclick={() => {
                      actionError = null;
                      restoring = archive;
                    }}
                    disabled={!!busy}
                  >Restore…</button>
                </td>
              {/if}
            </tr>
          {/each}
        </tbody>
      </table>
    {/if}

    {#if !canAct}
      <ReadOnlyHint action="create, drill or restore backups" />
    {/if}
  {/if}
</div>

{#if restoring}
  <ConfirmByName
    name={restoring.name}
    label="Restore {restoring.name}"
    title="Restore from this archive?"
    what="The volumes in {restoring.name} replace the data the apps are running on now. Bind mounts it declares are refused from here."
    final="What the apps hold now is not kept. Create a backup first if you may want it."
    confirmLabel="Replace data"
    busyLabel="Restoring…"
    keepLabel="Keep current data"
    busy={busy === 'restore'}
    error={actionError ? actionError.message : ''}
    onconfirm={() => restore(restoring)}
    oncancel={closeRestore}
  />
{/if}

<style>
  .card-header {
    align-items: center;
  }

  .card-header .sub {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .folder {
    font-size: 13px;
  }

  .head-actions {
    display: flex;
    gap: 8px;
  }

  .notice {
    margin-bottom: 14px;
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .notice p {
    flex: none;
    overflow-wrap: anywhere;
  }

  .notice .next {
    color: var(--text-2);
  }

  .notice.done {
    flex-direction: row;
    align-items: flex-start;
    gap: 10px;
  }

  .notice.done.warn {
    flex-direction: column;
  }

  .refused {
    margin-left: 1.1rem;
    color: var(--warn-text);
  }

  .progress {
    display: flex;
    align-items: center;
    gap: 10px;
    margin-bottom: 14px;
    font-size: 14px;
    color: var(--text-2);
  }

  .spinner {
    width: 16px;
    height: 16px;
    flex: none;
    border-radius: 50%;
    border: 2px solid var(--line);
    border-top-color: var(--accent);
    animation: spin 0.8s linear infinite;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  .file {
    font-family: var(--mono);
    font-size: 13px;
    overflow-wrap: anywhere;
  }

  /* ---- Stats ---- */

  .stats {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 12px;
  }

  .stat {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
    padding: 16px;
    border-radius: 16px;
    background: var(--bg);
  }

  .stat-label {
    font-size: 13px;
    font-weight: 600;
    color: var(--text-3);
  }

  .stat-value {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    font-size: 22px;
    font-weight: 700;
    letter-spacing: -0.02em;
    line-height: 1.25;
    color: var(--text);
  }

  /* A tile with nothing to report says so in words, not at headline size. */
  .stat-value.muted-value {
    font-size: 17px;
    color: var(--text-2);
  }

  .stat-meta {
    font-size: 13px;
    line-height: 1.45;
    color: var(--text-3);
  }

  .stat code {
    background: var(--card);
  }

  .stat .bar {
    margin: 6px 0 2px;
    background: var(--card);
  }

  /* ---- Drill ---- */

  .drill {
    margin-top: 16px;
    padding: 16px;
    border-radius: 16px;
    border: 1px solid var(--line);
  }

  .drill-head {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    font-size: 15px;
  }

  .checks {
    list-style: none;
    margin: 10px 0;
  }

  .checks li {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 8px 0;
  }

  .checks li + li {
    border-top: 1px solid var(--line);
  }

  .checks .grow {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 2px 10px;
  }

  .app {
    font-size: 15px;
    font-weight: 600;
  }

  .why {
    flex-basis: 100%;
    font-size: 13px;
    color: var(--bad-text);
    overflow-wrap: anywhere;
  }

  .mark {
    display: inline-grid;
    place-items: center;
    width: 22px;
    height: 22px;
    flex: none;
    border-radius: 50%;
    background: var(--bg);
    color: var(--text-2);
  }

  .mark.ok {
    background: var(--ok-weak);
    color: var(--ok-text);
  }

  .mark.bad {
    background: var(--bad-weak);
    color: var(--bad-text);
  }

  /* ---- Empty ---- */

  .empty-state {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
    margin-top: 20px;
    padding: 20px;
    border-radius: 16px;
    outline: 2px dashed var(--field-line);
    outline-offset: -2px;
  }

  .empty-title {
    font-size: 16px;
    font-weight: 700;
  }

  .empty-body {
    max-width: 60ch;
    font-size: 14px;
    line-height: 1.55;
    color: var(--text-2);
  }

  .empty-state .btn {
    margin-top: 4px;
  }

  /* ---- Archives ---- */

  table.archives {
    table-layout: fixed;
  }

  table.archives th:nth-child(2),
  table.archives th:nth-child(3) {
    width: 7.5rem;
  }

  table.archives th:nth-child(4) {
    width: 6.5rem;
  }

  .right {
    text-align: right !important;
  }

  .name-cell {
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .name-cell .file {
    font-size: 14px;
    color: var(--text);
  }

  .name-cell .pill {
    margin-left: 6px;
  }

  .phone-meta {
    display: none;
  }

  td .btn.text {
    margin-right: -8px;
  }

  .visually-hidden {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }

  /* Narrower, the two short tiles share a row and retention, which has a
     sentence to say, takes the next one whole. */
  @media (max-width: 860px) {
    .stats {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }

    .stat:last-child {
      grid-column: span 2;
    }
  }

  @media (max-width: 600px) {
    .head-actions {
      flex: 1 0 100%;
      margin-left: 0;
      margin-top: 6px;
    }

    .head-actions .btn {
      flex: 1;
    }

    table.archives thead {
      display: none;
    }

    .wide-only {
      display: none;
    }

    .name-cell {
      white-space: normal !important;
    }

    /* The name is what a restore asks to be typed back, so on a phone it
       wraps rather than losing the time that tells two archives apart. */
    .name-cell .file {
      display: block;
      font-size: 13px;
      overflow-wrap: anywhere;
    }

    /* The header is hidden, so a fixed layout would split the row evenly
       between the name and the button. */
    table.archives {
      table-layout: auto;
    }

    table.archives td:last-child {
      width: 1%;
      padding-left: 8px;
    }

    .phone-meta {
      display: block;
      margin-top: 2px;
    }

    table.archives tr:first-child td {
      border-top: 0;
    }
  }
</style>
