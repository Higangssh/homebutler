<script>
  import { onMount } from 'svelte';
  import Icon from './Icon.svelte';
  import ConfirmByName from './ConfirmByName.svelte';
  import ReadOnlyHint from './ReadOnlyHint.svelte';
  import { getBackups, getConfig, getLatestDrill, createBackup, drillBackup, restoreBackup } from './api.js';
  import { job } from './backupJob.svelte.js';

  let { canAct = false } = $props();

  let archives = $state(null);
  let settings = $state(null);
  let error = $state('');
  // The newest drill record, from the CLI, an agent or this page, and each
  // app's own newest one. The verdict is the second: a drill of every app
  // records one per app, and the newest record is only the app that went last.
  let record = $state(null);
  let drillApps = $state([]);
  let restoring = $state(null);

  // Creating, drilling and restoring each hold the whole card, and the state
  // that says so lives in backupJob.svelte.js so it outlasts a tab switch.
  const busy = $derived(job.busy);
  const actionError = $derived(job.error);
  const created = $derived(job.created);
  const restored = $derived(job.restored);
  const keptNow = $derived((restored?.kept ?? []).filter(k => !k.earlier));
  // The last drill run from this page says more than the record on the
  // server — every app and what was checked — so it stands in for that record
  // until the page is reloaded.
  const drill = $derived(job.drill);

  async function load() {
    const [list, cfg, last] = await Promise.all([
      getBackups(),
      getConfig().catch(() => null),
      // A server from before the route answers 404; the tile then says
      // nothing is on record rather than the card failing.
      getLatestDrill().catch(() => null),
    ]);
    archives = [...(list ?? [])].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
    settings = cfg?.backup ?? null;
    record = last?.latest ?? null;
    drillApps = last?.apps ?? (record ? [record] : []);
  }

  onMount(async () => {
    try {
      await load();
    } catch (err) {
      error = err.message;
    }
  });

  // An action that ends, whichever card started it, is a reason to read the
  // folder again: a new archive, a new drill record, or a restore refused
  // because its archive is gone.
  let seen = job.finished;
  $effect(() => {
    if (job.finished === seen) return;
    seen = job.finished;
    load().catch((err) => (error = err.message));
  });

  // What a failure may say depends on who said it. A refusal homebutler sent
  // means the request was turned down; a dropped connection or a proxy that
  // gave up means nobody knows, and the job may still be running.
  function explain(err, said) {
    if (err.answered) {
      if (err.status === 409) return { what: said.what, message: err.message, next: 'Nothing new was started.' };
      return { what: said.what, message: err.message, next: said.next };
    }
    return {
      what: said.unknown,
      message: err.status ? `The answer was ${err.message}, not one from homebutler.` : 'The connection to the server was lost.',
      next: said.check,
    };
  }

  async function run(label, work, said) {
    if (job.busy) return null;
    job.busy = label;
    job.error = null;
    try {
      return await work();
    } catch (err) {
      job.error = explain(err, said);
      return null;
    } finally {
      job.busy = '';
      job.finished += 1;
    }
  }

  async function create() {
    job.created = null;
    job.restored = null;
    const answer = await run('create', createBackup, {
      what: 'Could not create a backup',
      next: 'Nothing was written. Check that Docker is running and the compose projects are up, then try again.',
      unknown: 'No answer about the backup',
      check: 'It may still be running. Reload in a few minutes and see whether a new archive is in the list before creating another.',
    });
    if (answer) job.created = answer;
  }

  async function runDrill() {
    job.restored = null;
    const answer = await run('drill', drillBackup, {
      what: 'The drill did not run',
      next: 'Nothing was left running. Check that Docker can start containers on this machine, then run it again.',
      unknown: 'No answer about the drill',
      check: 'It may still be running. Its result appears under Last drill when it finishes; reload in a few minutes before running another.',
    });
    if (!answer) return;
    // One app answers a DrillResult; every app answers a DrillReport.
    const results = answer.results ?? [answer];
    job.drill = {
      at: Date.now(),
      results,
      passed: results.filter((r) => r.passed).length,
      notDrilled: answer.not_drilled ?? [],
    };
  }

  async function restore(archive) {
    const answer = await run('restore', () => restoreBackup(archive.path), {
      what: 'The restore did not finish',
      next: '',
      unknown: 'No answer about the restore',
      check: 'It may still be running. Do not start another; reload in a few minutes and check the apps.',
    });
    if (!answer) return;
    restoring = null;
    job.created = null;
    job.restored = answer;
  }

  function closeRestore() {
    restoring = null;
    job.error = null;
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
    if (Number.isNaN(at)) return 'at an unknown time';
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

  // An archive is told apart from the next by when it was taken, so that is
  // its label; the file name is what a restore asks to be typed back.
  function stamp(value) {
    const at = new Date(value);
    const opts = { month: 'short', day: 'numeric' };
    if (at.getFullYear() !== new Date().getFullYear()) opts.year = 'numeric';
    const day = at.toLocaleDateString('en-US', opts);
    const time = at.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
    return `${day}, ${time}`;
  }

  // The file name in two pieces, so a narrow row can elide the middle and
  // keep the end — the time and .tar.gz — rather than cut either. The split
  // is at the last underscore, so the time is never itself cut.
  function cut(name) {
    const at = name.lastIndexOf('_');
    return at > 0 ? at : 0;
  }
  function headOf(name) {
    return name.slice(0, cut(name));
  }
  function tailOf(name) {
    return name.slice(cut(name));
  }

  function plural(n, one, many = `${one}s`) {
    return `${n} ${n === 1 ? one : many}`;
  }

  const folder = $derived(
    settings?.path || (archives?.[0]?.path ? archives[0].path.replace(/\/[^/]*$/, '') : '')
  );

  // The newest one that can be restored. An archive that was cut short is
  // still listed, and its age says nothing about how old the last backup is.
  const latest = $derived(archives?.find((a) => !a.incomplete) ?? archives?.[0] ?? null);

  // What the newest archive holds is only known when this page made it: the
  // list carries names, sizes and dates, and reading a manifest means opening
  // the archive.
  const latestApps = $derived(
    created && latest && created.archive === latest.path ? created.services?.length ?? 0 : 0
  );

  // An archive named by when it was taken while it is still in the list, and
  // by its file name once retention has removed it.
  function archiveLabel(path) {
    const hit = archives?.find((a) => a.path === path);
    return hit ? `the ${stamp(hit.created_at)} archive` : archiveName(path);
  }

  const drilledFrom = $derived(record ? archiveLabel(record.archive) : '');
  const failedApps = $derived(drillApps.filter((a) => !a.passed));

  // doctor's sharper warning, said here too: what passed is not what you
  // would restore from.
  const staleDrill = $derived(
    !!record && !!latest && Date.parse(record.at) < Date.parse(latest.created_at)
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
          Creating a backup. An app is paused while its data is copied, so it doesn't answer until that is done.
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
      <div class="notice done" class:warn={created.left_out?.length || created.warnings?.length} role="status">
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
          {#if created.paused?.length}
            Paused for the copy: {created.paused.map(p => `${p.container} for ${p.seconds}s`).join(', ')}.
          {/if}
        </p>
        {#if created.left_out?.length}
          <ul class="refused">
            {#each created.left_out as l}
              <li>Not in the archive: {l.service ?? l.project} {l.type} {l.target} — {l.reason}</li>
            {/each}
          </ul>
        {/if}
        {#each created.warnings ?? [] as w}
          <p>{w}</p>
        {/each}
      </div>
    {/if}

    {#if restored}
      <div class="notice done" class:warn={restored.refused?.length || restored.warnings?.length} role="status">
        <p>
          {#if restored.status === 'none'}
            Nothing was restored from <strong class="file">{archiveName(restored.archive)}</strong>.
          {:else}
            {restored.status === 'partial' ? 'Partly restored:' : 'Restored'}
            {plural(restored.restored?.length ?? restored.volumes ?? 0, 'volume')} for {(restored.services ?? []).join(', ') || 'no services'}
            from <strong class="file">{archiveName(restored.archive)}</strong>.
          {/if}
          {#if restored.started?.length}
            Stopped for the swap and started again: {restored.started.join(', ')}.
          {/if}
        </p>
        {#if restored.refused?.length}
          <ul class="refused">
            {#each restored.refused as m}
              <li>Not restored: {m.service} {m.type} {m.target} — {m.reason}</li>
            {/each}
          </ul>
        {/if}
        {#each restored.warnings ?? [] as w}
          <p>{w}.</p>
        {/each}
        {#if keptNow.length}
          <p>The data that was replaced is kept on the server until you delete it:</p>
          <ul class="refused">
            {#each keptNow as k}
              <li>{k.volume ? `volume ${k.volume}` : k.path}</li>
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
        {:else if record}
          <span class="stat-value" title={exact(record.at)}>
            {ago(record.at)}
            {#if failedApps.length === 0}
              <span class="pill ok">Passed</span>
            {:else}
              <span class="pill bad">Failed</span>
            {/if}
          </span>
          <span class="stat-meta">
            {#if drillApps.length > 1}
              {plural(drillApps.length, 'app')} ·
              {#if failedApps.length}{failedApps.length} failed: {failedApps.map((a) => a.app).join(', ')}{:else}all came back{/if}
            {:else}
              {record.app} from {drilledFrom}
            {/if}{#if staleDrill}, older than the newest archive{/if}
          </span>
        {:else}
          <span class="stat-value muted-value">Never</span>
          <span class="stat-meta">
            {#if canAct && archives.length}Run one to see whether the newest archive restores.{:else}No archive has been drilled yet.{/if}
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
          <span class="stat-meta">Nothing is pruned.</span>
        {:else}
          <span class="stat-value num">{retention.value}</span>
          <div class="bar" role="presentation"><i style="width: {Math.round(retention.fill * 100)}%"></i></div>
          <span class="stat-meta">{retention.policy}</span>
        {/if}
        {#if settings}
          <!-- Where the folder and the retention are changed. -->
          <a class="stat-link" href="#settings/backup">Change the folder or retention in Settings</a>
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
            {drill.passed} of {plural(drill.results.length, 'app')} came back from {archiveLabel(drill.results[0]?.archive)}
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
                {#each result.warnings ?? [] as w}<span class="note">{w}.</span>{/each}
              </span>
            </li>
          {/each}
        </ul>
        {#if drill.notDrilled.length}
          <p class="hint">Not drilled: {drill.notDrilled.map((n) => `${n.service} (${n.reason})`).join(', ')}.</p>
        {/if}
        <p class="hint">
          A pass means the archive is not corrupt, the app starts on it, and any SQLite database in it is
          sound unless a note says it was not checked. It does not mean that every row is there.
          The copy that ran is removed either way.
        </p>
      </section>
    {/if}

    {#if archives.length === 0}
      <div class="empty-state">
        <p class="empty-title">No archives yet</p>
        <p class="empty-body">
          A backup reads the volumes and bind mounts of every Docker compose project into one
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
                <span class="when">
                  {stamp(archive.created_at)}
                  {#if created?.archive === archive.path}<span class="pill info">New</span>{/if}
                  {#if archive.incomplete}<span class="pill bad" title="Cut short. It cannot be restored.">Incomplete</span>{/if}
                </span>
                <span class="fname" title={archive.name}>
                  <span class="fhead">{headOf(archive.name)}</span><span class="ftail">{tailOf(archive.name)}</span>
                </span>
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
                      job.error = null;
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
    what="The volumes in the archive from {stamp(restoring.created_at)} replace the data the apps are running on now. Containers that use it are stopped for the swap and started again. Bind mounts it declares are refused from here, except the data folders of apps homebutler installed."
    final="Whatever the apps saved since that archive is gone from them. The replaced data stays on the server, and the result says where."
    confirmLabel="Replace data"
    busyLabel="Restoring…"
    keepLabel="Keep current data"
    busy={busy === 'restore'}
    error={actionError ? [actionError.message, actionError.next].filter(Boolean).join(' ') : ''}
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
    flex: 1 1 auto;
    min-width: 0;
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

  .stat-link {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    min-height: 44px;
    color: var(--accent-text);
    text-decoration: none;
    font-size: 14px;
    font-weight: 600;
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

  .note {
    flex-basis: 100%;
    font-size: 13px;
    color: var(--text-secondary);
    overflow-wrap: anywhere;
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

  .when {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 15px;
    font-weight: 600;
    color: var(--text);
  }

  /* One line, the middle elided: the end carries the time and .tar.gz. */
  .fname {
    display: flex;
    min-width: 0;
    margin-top: 2px;
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text-3);
    white-space: nowrap;
  }

  .fhead {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .ftail {
    flex: none;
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
    /* Each tile as tall as what it says: two side by side are rarely the
       same length, and a stretched one is mostly empty. */
    .stats {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      align-items: start;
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


    /* The header is hidden, so the fixed layout takes its widths from the
       first row: the button its own width, the name the rest. */
    table.archives td:last-child {
      width: 6rem;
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
