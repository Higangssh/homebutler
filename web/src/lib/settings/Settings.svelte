<script>
  import { onMount, tick } from 'svelte';
  import { getConfig } from '../api.js';
  import { go, nav, replaceHash, unsaved } from '../nav.svelte.js';
  import { hashFor } from '../route.js';
  import ReadOnlyHint from '../ReadOnlyHint.svelte';
  import SettingsIcon from './SettingsIcon.svelte';
  import Switch from './Switch.svelte';
  import { attentionItems } from './attention.js';
  import { prefs, setShowKeys } from './prefs.svelte.js';
  import { GROUPS, SECTIONS, sectionById, sectionFor } from './registry.js';
  import { anyPending, fromConfig, isPending, markSaved, refreshWatch, savedHere } from './restart.svelte.js';

  // The Settings tab. On a wide screen, two panes: the list of sections on
  // the left, each with its current value in words, and the open section on
  // the right. On a phone, the list, with a section pushed over it on tap.
  // The open section is in the URL (#settings/<id>), so reload and Back work.
  //
  // The shell owns GET /api/config and hands it to the sections through
  // `ctx`; what each section shows and saves is in registry.js.
  let { section: routeSection = '' } = $props();

  let config = $state(null);
  let loadError = $state('');
  let wide = $state(true);
  let expanded = $state(false);
  let paneHeading = $state();

  async function load() {
    try {
      config = await getConfig();
      loadError = '';
      fromConfig(config);
      return true;
    } catch (err) {
      if (!config) loadError = err.message;
      return false;
    }
  }

  const ctx = {
    get config() {
      return config;
    },
    // Editable needs a token and a revision to save against. With a token
    // and no revision the file is not one a save can be made over (it does
    // not load, or there is none), and the screen is read-only, saying why.
    get editable() {
      return Boolean(config?.editable && config?.revision);
    },
    reload: load,
    // A section calls this after a save went through: the new revision is
    // used at once, the restart it needs is remembered, and the config is
    // read again so every row's summary says what the file now holds. It
    // answers whether that read worked.
    async saved(id, result) {
      if (result?.revision && config) config.revision = result.revision;
      if (result?.restart_needed?.length) markSaved(id, result.restart_needed);
      const ok = await load();
      if (result?.restart_needed?.length) await refreshWatch();
      return ok;
    },
  };

  const known = $derived(sectionById(routeSection));
  // A wide screen always has a section open; with none in the URL it is the
  // first one. A phone with none open shows the list.
  const open = $derived(known ?? (wide ? SECTIONS[0] : null));
  const Pane = $derived(open?.component);

  // What a bare #settings opens, for the leave guard: going from the first
  // section to #settings on a wide screen is not leaving it.
  $effect(() => {
    nav.defaultSection = wide ? SECTIONS[0].id : '';
    nav.sections = SECTIONS.map((s) => s.id);
  });

  // A section that does not exist is corrected to the list rather than left
  // in the address bar to be bookmarked.
  $effect(() => {
    if (routeSection && !known) replaceHash('#settings');
  });

  const groups = $derived(
    GROUPS.map((g) => ({ ...g, sections: SECTIONS.filter((s) => s.group === g.id) })).filter((g) => g.sections.length)
  );

  const items = $derived(attentionItems(config, (key) => sectionFor(key)));
  // While a section is open, the card is one line, and an item about the
  // open section is left to the section itself.
  const others = $derived(open ? items.filter((i) => i.section !== open.id) : items);

  function openSection(event, id) {
    event.preventDefault();
    go(hashFor('settings', id));
  }

  onMount(() => {
    load();
    refreshWatch();

    const mq = typeof window.matchMedia === 'function' ? window.matchMedia('(min-width: 900px)') : null;
    wide = mq ? mq.matches : true;
    const fit = () => {
      const next = mq ? mq.matches : true;
      // Narrowing a wide #settings would swap the open section for the list
      // and drop whatever was typed in it. Name the section in the address
      // instead, so the same one stays open.
      if (wide && !next && !known) replaceHash(hashFor('settings', SECTIONS[0].id));
      wide = next;
    };
    mq?.addEventListener?.('change', fit);

    // Under systemd the server says when watch has restarted, so a pending
    // pill is checked again rather than left until the page is reloaded. The
    // config is only read again while nothing is being edited: a card
    // re-reads its items when the config changes under it.
    const timer = setInterval(() => {
      if (anyPending() && !unsaved.any) load();
    }, 20000);

    return () => {
      mq?.removeEventListener?.('change', fit);
      clearInterval(timer);
    };
  });

  // On a phone, a section that opens is a new screen: start at its top and
  // put focus on its heading, as a page load would. Coming back to the list,
  // focus goes to the row that was open, so a keyboard or screen reader is
  // where it left off.
  let lastOpen = '';
  $effect(() => {
    const id = known?.id ?? '';
    if (id === lastOpen) return;
    const left = lastOpen;
    const first = left === '' && id === '';
    lastOpen = id;
    expanded = false;
    if (first || wide) return;
    tick().then(() => {
      if (id) {
        window.scrollTo?.(0, 0);
        paneHeading?.focus({ preventScroll: true });
      } else if (left) {
        document.querySelector(`a.srow[href="${hashFor('settings', left)}"]`)?.focus();
      }
    });
  });
</script>

{#if loadError}
  <div class="card">
    <p class="error">{loadError}</p>
    <button type="button" class="btn" onclick={load}>Try again</button>
  </div>
{:else if !config}
  <div class="card">
    <p class="loading">Loading settings…</p>
  </div>
{:else}
  <div class="settings" class:wide class:open={open !== null}>
    {#if wide || !open}
      <div class="list-side">
        <h2 class="title">Settings</h2>

        {#if !config.editable}
          <div class="ro">
            <SettingsIcon name="lock" size={18} />
            <ReadOnlyHint what="settings" />
          </div>
        {:else if !config.revision}
          <div class="ro bad" role="alert">
            <SettingsIcon name="warn" size={18} />
            {#if config.load_error}
              <div>
                <p><strong>config.yaml doesn't load as it stands:</strong></p>
                <p class="load-error">{config.load_error}</p>
                <p>These are the settings homebutler last loaded. Fix the file and reload this page to change them here.</p>
              </div>
            {:else}
              <p>
                <strong>There is no config file to save to.</strong> Run <code>homebutler init</code>, then reload this
                page to change settings here.
              </p>
            {/if}
          </div>
        {/if}

        {#if others.length}
          {#if open && !expanded}
            {@const first = others[0]}
            <div class="attn line">
              <SettingsIcon name="warn" size={18} />
              <span class="attn-line">
                <strong>{first.title}</strong> · {first.message}
                {#if others.length > 1}<span class="more"> and {others.length - 1} more</span>{/if}
              </span>
              {#if others.length === 1 && first.section}
                <a class="btn text attn-open" href={hashFor('settings', first.section)} onclick={(e) => openSection(e, first.section)}>Fix</a>
              {:else}
                <button type="button" class="btn text attn-open" onclick={() => (expanded = true)}>Show</button>
              {/if}
            </div>
          {:else}
            <div class="attn" role="region" aria-label="Needs attention">
              {#if open && expanded}
                <button type="button" class="btn text attn-open attn-hide" onclick={() => (expanded = false)}>Hide</button>
              {/if}
              {#each others as item (item.key)}
                <div class="attn-item">
                  <p class="attn-head">
                    <SettingsIcon name="warn" size={18} /><strong>{item.title}</strong>
                  </p>
                  <p class="attn-msg">{item.message}</p>
                  {#if item.hint}<p class="attn-hint">{item.hint}</p>{/if}
                  {#if item.section}
                    <a class="btn attn-btn" href={hashFor('settings', item.section)} onclick={(e) => openSection(e, item.section)}>
                      Open {sectionById(item.section).title}
                    </a>
                  {/if}
                </div>
              {/each}
            </div>
          {/if}
        {/if}

        <nav aria-label="Settings sections">
          {#each groups as group (group.id)}
            <p class="group">{group.title}</p>
            <div class="list-card">
              {#each group.sections as s (s.id)}
                {@const badge = s.badge?.(config)}
                <a
                  class="srow"
                  class:selected={open?.id === s.id}
                  href={hashFor('settings', s.id)}
                  aria-current={open?.id === s.id ? 'page' : undefined}
                  onclick={(e) => openSection(e, s.id)}
                >
                  <span class="ic"><SettingsIcon name={s.icon} size={18} /></span>
                  <span class="grow">
                    <span class="t">{s.title}</span>
                    <span class="s">{s.summary(config)}</span>
                    {#if isPending(s)}
                      <span class="pill info">{savedHere(s.id) ? 'Saved · not running yet' : 'Not running yet'}</span>
                    {:else if badge}
                      <span class="pill {badge.tone}">{badge.text}</span>
                    {/if}
                  </span>
                  {#if !wide}<span class="chev"><SettingsIcon name="chevron" size={18} /></span>{/if}
                </a>
              {/each}
            </div>
          {/each}
        </nav>

        <div class="keys">
          <Switch
            checked={prefs.showKeys}
            label="Show config keys"
            description="The name each setting has in config.yaml"
            onchange={setShowKeys}
          />
        </div>

        <p class="file">Config file <code>{config.path}</code></p>
      </div>
    {/if}

    {#if open}
      <section class="pane" aria-labelledby="settings-pane-title">
        {#if !wide}
          <a class="back" href="#settings" onclick={(e) => { e.preventDefault(); go('#settings'); }}>
            <SettingsIcon name="back" size={18} />Settings
          </a>
        {/if}
        <h2 class="pane-title" id="settings-pane-title" tabindex="-1" bind:this={paneHeading}>{open.title}</h2>
        <p class="lede">{open.lede}</p>
        {#key open.id}
          <div class="pane-body">
            <Pane section={open} {ctx} />
          </div>
        {/key}
      </section>
    {/if}
  </div>
{/if}

<style>
  .settings {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 20px;
    align-items: start;
  }

  .settings.wide {
    grid-template-columns: 360px minmax(0, 1fr);
    gap: 24px;
  }

  .title {
    font-size: 26px;
    font-weight: 800;
    letter-spacing: -0.03em;
    margin: 4px 0 14px;
  }

  .ro {
    display: flex;
    gap: 10px;
    align-items: flex-start;
    margin-bottom: 12px;
    padding: 14px 16px;
    border-radius: var(--radius);
    background: var(--card);
    color: var(--text-2);
  }

  .ro.bad {
    background: var(--bad-weak);
    color: var(--text);
    font-size: 14px;
    line-height: 1.55;
    overflow-wrap: anywhere;
  }

  .load-error {
    white-space: pre-line;
    margin: 2px 0;
    font-family: var(--mono);
    font-size: 13px;
  }

  .ro.bad :global(svg) {
    color: var(--bad-text);
  }

  .ro :global(svg) {
    margin-top: 2px;
  }

  .ro :global(.read-only) {
    margin: 0;
    padding: 0;
    background: none;
  }

  /* Attention */
  .attn {
    display: flex;
    flex-direction: column;
    gap: 14px;
    padding: 16px 18px;
    border-radius: var(--radius);
    background: var(--warn-weak);
  }

  .attn-item {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .attn-item + .attn-item {
    padding-top: 14px;
    border-top: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
  }

  .attn-head {
    display: flex;
    align-items: center;
    gap: 8px;
    color: var(--warn-text);
    font-size: 15px;
  }

  .attn-msg {
    font-size: 15px;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .attn-hint {
    font-size: 14px;
    color: var(--text-2);
  }

  .attn-btn {
    align-self: flex-start;
    margin-top: 6px;
    min-height: 44px;
    background: var(--card);
    color: var(--text);
    text-decoration: none;
  }

  .attn.line {
    flex-direction: row;
    align-items: center;
    gap: 8px;
    padding: 8px 8px 8px 14px;
    color: var(--warn-text);
    font-size: 14px;
  }

  .attn-line {
    flex: 1;
    min-width: 0;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .attn-line strong {
    color: var(--warn-text);
  }

  .more {
    color: var(--text-2);
  }

  .attn-hide {
    align-self: flex-end;
    margin: -8px -8px -8px 0;
  }

  .attn-open {
    min-height: 44px;
    color: var(--text);
    font-weight: 700;
    text-decoration: none;
  }

  /* The list */
  .group {
    margin: 20px 6px 8px;
    font-size: 13px;
    font-weight: 700;
    color: var(--text-2);
  }

  .list-card {
    padding: 4px;
    border-radius: var(--radius);
    background: var(--card);
  }

  .srow {
    display: flex;
    align-items: center;
    gap: 12px;
    min-height: 60px;
    padding: 10px 12px;
    border-radius: 14px;
    color: inherit;
    text-decoration: none;
  }

  .srow:hover {
    background: var(--row-hover);
  }

  .srow.selected {
    background: var(--accent-weak);
  }

  .srow:focus-visible {
    outline-offset: -2px;
  }

  .ic {
    display: grid;
    place-items: center;
    flex: none;
    width: 38px;
    height: 38px;
    border-radius: 12px;
    background: var(--bg);
    color: var(--text-2);
  }

  .srow.selected .ic {
    background: var(--card);
    color: var(--accent-text);
  }

  .grow {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 2px;
    min-width: 0;
  }

  .t {
    font-size: 16px;
    font-weight: 700;
    color: var(--text);
  }

  .srow.selected .t {
    color: var(--accent-text);
  }

  .s {
    font-size: 14px;
    color: var(--text-3);
    overflow-wrap: anywhere;
  }

  .srow.selected .s {
    color: var(--text-2);
  }

  .grow .pill {
    margin-top: 4px;
  }

  .srow.selected .pill {
    background: var(--card);
  }

  .chev {
    display: flex;
    color: var(--text-3);
  }

  .keys {
    margin-top: 16px;
    padding: 4px 16px;
    border-radius: var(--radius);
    background: var(--card);
  }

  .file {
    margin-top: 16px;
    text-align: center;
    font-size: 13px;
    color: var(--text-3);
  }

  .file code {
    background: none;
  }

  /* The open section */
  .pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    max-width: 720px;
  }

  .back {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    align-self: flex-start;
    min-height: 44px;
    margin: -6px 0 0 -6px;
    padding: 0 8px 0 2px;
    color: var(--accent-text);
    font-size: 15px;
    font-weight: 600;
    text-decoration: none;
  }

  .pane-title {
    margin-top: 4px;
    font-size: 30px;
    font-weight: 800;
    letter-spacing: -0.03em;
    line-height: 1.2;
  }

  .pane-title:focus {
    outline: none;
  }

  .lede {
    margin: 4px 0 16px;
    font-size: 15px;
    color: var(--text-2);
  }

  .pane-body {
    display: flex;
    flex-direction: column;
    gap: 12px;
    min-width: 0;
  }

  @media (max-width: 600px) {
    .title,
    .pane-title {
      font-size: 26px;
    }
  }
</style>
