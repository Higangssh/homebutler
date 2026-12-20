<script>
  import { saveDoctorSettings } from '../../api.js';
  import DurationInput from '../DurationInput.svelte';
  import { words } from '../duration.js';
  import Field from '../Field.svelte';
  import ResultBanner from '../ResultBanner.svelte';
  import SaveDock from '../SaveDock.svelte';
  import SectionConfirm from '../SectionConfirm.svelte';
  import Switch from '../Switch.svelte';
  import { SectionForm } from '../form.svelte.js';

  let { section, ctx } = $props();

  const ON = 'doctor.image_updates.enabled';
  const TTL = 'doctor.image_updates.cache_ttl';
  // What doctor uses when cache_ttl is not set (config.DefaultImageUpdatesTTL).
  const DEFAULT_TTL = '6h';
  const UNITS = ['m', 'h', 'd'];

  // svelte-ignore state_referenced_locally
  const form = new SectionForm({
    id: section.id,
    ctx,
    values: (config) => ({
      [ON]: Boolean(config.doctor?.image_updates?.enabled),
      [TTL]: config.doctor?.image_updates?.cache_ttl ?? '',
    }),
    send: (changes, { revision }) => {
      const image_updates = {};
      if (ON in changes) image_updates.enabled = changes[ON];
      if (TTL in changes) image_updates.cache_ttl = changes[TTL];
      return saveDoctorSettings(revision, { image_updates });
    },
  });

  const img = $derived(ctx.config.doctor?.image_updates ?? {});
  const ttlWords = (v) => (v ? words(v, UNITS) : `the default, ${words(DEFAULT_TTL, UNITS)}`);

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
      name={ON}
      label="Ask registries for newer images"
      readonly={!ctx.editable}
      display={img.enabled ? 'On' : 'Off'}
      show={(v) => (v ? 'on' : 'off')}
    >
      {#snippet children()}
        <Switch
          checked={Boolean(form.draft[ON])}
          label="Check running images"
          description="doctor asks each running image's registry, anonymously, whether a newer one was published. It never pulls or restarts anything."
          onchange={(v) => form.set(ON, v)}
        />
      {/snippet}
    </Field>
  </div>

  <div class="settings-block">
    <Field
      {form}
      name={TTL}
      label="Reuse a registry's answer for"
      readonly={!ctx.editable}
      display={ttlWords(img.cache_ttl)}
      show={ttlWords}
      hint="From 5 minutes to 7 days. A shorter time asks the registries more often, and some of them limit how often an address may ask."
    >
      {#snippet children(id)}
        <div class="ttl">
          <DurationInput
            {id}
            value={form.draft[TTL] ?? ''}
            fallback={DEFAULT_TTL}
            units={UNITS}
            min={300}
            max={7 * 86400}
            label="Reuse a registry's answer for"
            onchange={(v) => form.set(TTL, v)}
          />
          {#if form.draft[TTL]}
            <button type="button" class="btn text" onclick={() => form.set(TTL, '')}>Use the default ({words(DEFAULT_TTL, UNITS)})</button>
          {:else}
            <span class="default">The default</span>
          {/if}
        </div>
      {/snippet}
    </Field>
    {#if !form.draft[ON]}
      <p class="block-lede">Kept for when the check is on again. While it is off, doctor asks no registry.</p>
    {/if}
  </div>
{/snippet}

{#if ctx.editable}
  <form class="checks" onsubmit={submit}>
    {@render fields()}
    <SaveDock {form} section={section.id} title={section.title} note="Used by the next doctor run." />
  </form>
{:else}
  <div class="checks">{@render fields()}</div>
{/if}

<SectionConfirm {form} />

<style>
  .checks {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .ttl {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px 12px;
  }

  .ttl .btn {
    min-height: 44px;
  }

  .default {
    font-size: 14px;
    color: var(--text-3);
  }

  .block-lede {
    font-size: 14px;
    line-height: 1.5;
    color: var(--text-2);
  }
</style>
