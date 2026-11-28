<script>
  import { getReport, saveSnapshot, getDoctor } from './api.js';
  import Icon from './Icon.svelte';
  import ReadOnlyHint from './ReadOnlyHint.svelte';

  // The server picked in the header, as the dashboard's cards take it. Empty
  // means this machine.
  // canAct is whether this dashboard has a token. Without one the snapshot
  // route is not registered, so the button answered 404; it is shown only
  // when pressing it can work.
  let { server = '', canAct = false } = $props();

  let report = $state(null);
  let doctor = $state(null);
  let error = $state('');
  let doctorError = $state('');
  let saving = $state(false);
  let saved = $state('');

  // Loading this tab does not save a snapshot. Looking is looking: a save
  // moves the window every later comparison is measured from, so it is a
  // button somebody presses.
  //
  // Each answer is kept only if it is for the server still selected: a slow
  // SSH server answering after the picker moved on would otherwise show its
  // report under the next one's name.
  let generation = 0;

  async function load(gen, target) {
    try {
      const r = await getReport(target);
      if (gen !== generation) return;
      report = r;
      error = '';
    } catch (err) {
      if (gen !== generation) return;
      report = null;
      error = err.message;
    }
  }

  async function loadDoctor(gen, target) {
    try {
      const d = await getDoctor(target);
      if (gen !== generation) return;
      doctor = d;
      doctorError = '';
    } catch (err) {
      if (gen !== generation) return;
      doctor = null;
      doctorError = err.message;
    }
  }

  $effect(() => {
    const target = server;
    const gen = ++generation;
    report = null;
    doctor = null;
    error = '';
    doctorError = '';
    saved = '';
    load(gen, target);
    loadDoctor(gen, target);
  });

  async function snapshot() {
    if (saving) return;
    saving = true;
    saved = '';
    const gen = generation;
    try {
      const r = await saveSnapshot(server);
      if (gen !== generation) return;
      report = r;
      error = '';
      saved = 'Saved. The next comparison starts from now.';
    } catch (err) {
      if (gen !== generation) return;
      error = err.message;
    } finally {
      saving = false;
    }
  }

  // "3 hours ago" rather than a timestamp: the question the line answers is
  // how much of the past the comparison covers.
  function age(stamp) {
    if (!stamp) return '';
    const seconds = Math.max(0, (Date.now() - new Date(stamp).getTime()) / 1000);
    if (seconds < 90) return 'just now';
    if (seconds < 5400) return `${Math.round(seconds / 60)} minutes ago`;
    if (seconds < 172800) return `${Math.round(seconds / 3600)} hours ago`;
    return `${Math.round(seconds / 86400)} days ago`;
  }

  // Colour follows meaning. A change kind is not a verdict — a container that
  // is gone may have been removed on purpose — so the kinds are neutral, with
  // the two that change what is running (replaced, new) in the accent's weak
  // tint to be findable. The one kind that is a state is skipped: a
  // comparison that could not be made is a reason to look.
  function kindTone(kind) {
    if (kind === 'skipped') return 'warn';
    if (kind === 'replaced' || kind === 'new') return 'info';
    return '';
  }

  function severityTone(severity) {
    return { fail: 'bad', warn: 'warn', info: 'info', pass: 'ok' }[severity] ?? '';
  }

  function statusTone(status) {
    return { fail: 'bad', warn: 'warn', pass: 'ok' }[status] ?? '';
  }

  const severityOrder = { fail: 0, warn: 1, info: 2, pass: 3 };
  const findings = $derived(
    [...(doctor?.findings ?? [])].sort(
      (a, b) => (severityOrder[a.severity] ?? 4) - (severityOrder[b.severity] ?? 4)
    )
  );
</script>

<div class="report-view">
  <!-- The two sections fail on their own. A server whose report cannot be
       read still gets its doctor findings, and the other way round, rather
       than one error standing in for the whole tab. -->
  <div class="card section changed">
    <div class="card-header">
      <h2>What changed</h2>
      <!-- The window the comparison covers, stated rather than implied:
           "no changes" means nothing without it. -->
      {#if report?.is_baseline}
        <span class="sub window">first look — nothing to compare against yet</span>
      {:else if report?.compared_to}
        <span class="sub window">compared with the snapshot from {age(report.compared_to)}</span>
      {/if}
      {#if canAct}
        <button type="button" class="btn primary end snapshot" onclick={snapshot} disabled={saving}>
          {saving ? 'Saving…' : 'Save a snapshot'}
        </button>
      {/if}
    </div>

    {#if saved}
      <p class="saved note">{saved}</p>
    {/if}
    {#if !canAct}
      <div class="note"><ReadOnlyHint action="save a snapshot" /></div>
    {/if}

    {#if error}
      <p class="error">{error}</p>
    {:else if !report}
      <p class="loading">Reading the machine…</p>
    {:else}
      {#if report.needs_attention?.length}
        <h3 class="subhead first">Needs attention</h3>
        <ul class="findings attention">
          {#each report.needs_attention as item}
            <li>
              <span class="icon-tile warn"><Icon /></span>
              <span class="finding-text">{item.text}</span>
            </li>
          {/each}
        </ul>
      {/if}

      <h3 class="subhead" class:first={!report.needs_attention?.length}>Notable changes</h3>
      <ul class="changes">
        {#each report.notable_changes ?? [] as change}
          <li class:skipped={change.kind === 'skipped'}>
            <!-- The kind is the word the README documents and --json carries.
                 It is shown as itself rather than translated, so what is on
                 screen is what an agent branches on. -->
            <span class="pill kind kind-{change.kind} {kindTone(change.kind)}">{change.kind}</span>
            <div class="change-body">
              <span class="target">{change.target}</span>
              {#if change.detail}
                <span class="detail">{change.detail}</span>
              {/if}
            </div>
          </li>
        {:else}
          <!-- An empty list is a comparison that found nothing; a comparison
               that could not be made arrives as a skipped line instead. -->
          <li class="quiet">No significant changes since last report.</li>
        {/each}
      </ul>

      {#if report.suggested_actions?.length}
        <h3 class="subhead">Suggested actions</h3>
        <ul class="suggested">
          {#each report.suggested_actions as action}
            <li>
              <span class="action-text">{action.command ? action.text.split(': ' + action.command)[0] : action.text}</span>
              {#if action.command}
                <code class="command">{action.command}</code>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
  </div>

  <div class="card section doctor">
    <div class="card-header">
      <h2>Doctor</h2>
      {#if doctor}
        <span class="pill badge-status {statusTone(doctor.status)}">{doctor.status.toUpperCase()}</span>
        <span class="sub window">{doctor.summary.fail} failing · {doctor.summary.warn} to look at{#if doctor.summary.info} · {doctor.summary.info} to know about{/if} · {doctor.summary.pass} fine</span>
      {/if}
    </div>

    {#if doctorError}
      <p class="error">{doctorError}</p>
    {:else if !doctor}
      <p class="loading">Checking…</p>
    {:else}
      <ul class="findings">
        {#each findings as finding}
          <li>
            <span class="pill severity severity-{finding.severity} {severityTone(finding.severity)}">{finding.severity}</span>
            <div class="finding-body">
              <span class="finding-text">{finding.title}</span>
              {#if finding.detail}
                <span class="detail">{finding.detail}</span>
              {/if}
              {#if finding.command}
                <!-- A command to copy, not a button. Whether homebutler can
                     carry it out is what runner says, and a button that ran
                     a shell command from a browser is a different product. -->
                <code class="command">{finding.command}</code>
                <span class="runner">
                  {#if finding.runner === 'mcp'}
                    an agent can run this ({finding.tool})
                  {:else if finding.runner === 'cli'}
                    run this where homebutler is installed
                  {:else}
                    run this on the machine
                  {/if}
                </span>
              {/if}
            </div>
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</div>

<style>
  .report-view {
    display: grid;
    grid-template-columns: repeat(12, minmax(0, 1fr));
    gap: 16px;
    align-items: start;
  }

  .changed {
    grid-column: span 7;
  }

  .doctor {
    grid-column: span 5;
  }

  .card-header {
    align-items: center;
  }

  .note {
    margin-bottom: 12px;
  }

  .subhead.first {
    margin-top: 4px;
  }

  ul {
    list-style: none;
  }

  .findings li,
  .changes li,
  .suggested li {
    padding: 12px 0;
    font-size: 15px;
    line-height: 1.5;
  }

  .findings li + li,
  .changes li + li,
  .suggested li + li {
    border-top: 1px solid var(--line);
  }

  .findings li {
    display: flex;
    align-items: flex-start;
    gap: 12px;
  }

  .attention li {
    align-items: center;
  }

  .attention .finding-text {
    font-weight: 600;
  }

  /* The kind column is a fixed width so the words line up the way they do in
     a terminal: the shape is what makes a list of changes scannable. */
  .changes li {
    display: flex;
    align-items: baseline;
    gap: 12px;
  }

  .kind {
    flex: none;
    min-width: 5.25rem;
    justify-content: center;
  }

  .change-body {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 2px 10px;
    min-width: 0;
  }

  .target {
    font-weight: 600;
    overflow-wrap: anywhere;
  }

  .detail,
  .runner {
    font-size: 14px;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .runner {
    font-size: 13px;
    color: var(--text-3);
  }

  .quiet {
    color: var(--text-3);
  }

  .suggested li {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 6px;
  }

  .severity {
    flex: none;
    min-width: 3.5rem;
    justify-content: center;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    margin-top: 1px;
  }

  .finding-body {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
    min-width: 0;
  }

  .finding-text {
    overflow-wrap: anywhere;
  }

  .finding-body .finding-text {
    font-weight: 600;
  }

  @media (max-width: 960px) {
    .changed,
    .doctor {
      grid-column: span 12;
    }

    .report-view {
      gap: 12px;
    }
  }

  @media (max-width: 480px) {
    .snapshot {
      margin-left: 0;
    }
  }
</style>
