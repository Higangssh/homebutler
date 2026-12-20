<script>
  // A list of names: the ones chosen, each with a remove button, names to
  // pick from (the watch list, say), and a box to add one that is not there.
  // Enter in the box adds the name rather than submitting the section.
  //
  // `missing` is what the browser says, on Save, while the list is empty and
  // has to have something in it; it is set on the box with
  // setCustomValidity, so the section's own form check stops the save.
  let {
    id = '',
    label,
    names = [],
    suggestions = [],
    suggestLabel = 'From the watch list',
    placeholder = 'Name',
    check = () => '',
    missing = '',
    onchange,
  } = $props();

  let text = $state('');
  let problem = $state('');
  let box = $state();

  const offered = $derived(suggestions.filter((s) => !names.includes(s)));

  $effect(() => {
    box?.setCustomValidity(missing && !names.length ? missing : '');
  });

  function add(name) {
    const n = name.trim();
    if (!n) return;
    if (names.includes(n)) {
      problem = `${n} is already on the list.`;
      return;
    }
    const why = check(n);
    if (why) {
      problem = why;
      return;
    }
    problem = '';
    text = '';
    onchange?.([...names, n]);
  }

  function remove(name) {
    onchange?.(names.filter((n) => n !== name));
  }

  function key(event) {
    if (event.key === 'Enter') {
      event.preventDefault();
      add(text);
    }
  }
</script>

<div class="names" role="group" aria-label={label}>
  {#if names.length}
    <ul class="chosen">
      {#each names as name (name)}
        <li class="chip">
          <span class="n">{name}</span>
          <button type="button" class="x" aria-label={`Remove ${name}`} onclick={() => remove(name)}>×</button>
        </li>
      {/each}
    </ul>
  {/if}

  {#if offered.length}
    <p class="sub">{suggestLabel}</p>
    <div class="offered">
      {#each offered as name (name)}
        <button type="button" class="pick" aria-label={`Add ${name}`} onclick={() => add(name)}>+ {name}</button>
      {/each}
    </div>
  {/if}

  <div class="add">
    <input
      {id}
      bind:this={box}
      bind:value={text}
      {placeholder}
      autocomplete="off"
      autocapitalize="off"
      spellcheck="false"
      aria-label={`Add to ${label}`}
      onkeydown={key}
      oninput={() => (problem = '')}
    />
    <button type="button" class="btn" onclick={() => add(text)} disabled={!text.trim()}>Add</button>
  </div>
  {#if problem}<p class="problem" role="alert">{problem}</p>{/if}
</div>

<style>
  .names {
    display: flex;
    flex-direction: column;
    gap: 8px;
    min-width: 0;
  }

  .chosen,
  .offered {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    list-style: none;
    padding: 0;
  }

  .chip {
    display: inline-flex;
    align-items: center;
    max-width: 100%;
    padding-left: 12px;
    border-radius: 999px;
    background: var(--accent-weak);
    color: var(--accent-text);
    font-size: 15px;
    font-weight: 600;
  }

  .n {
    overflow-wrap: anywhere;
  }

  .x {
    min-width: 44px;
    min-height: 40px;
    border: 0;
    background: none;
    color: inherit;
    font: inherit;
    font-size: 20px;
    line-height: 1;
    cursor: pointer;
  }

  .sub {
    font-size: 13px;
    font-weight: 700;
    color: var(--text-2);
  }

  .pick {
    min-height: 40px;
    padding: 0 14px;
    border: 1px dashed var(--field-line);
    border-radius: 999px;
    background: none;
    color: var(--text);
    font: inherit;
    font-size: 15px;
    cursor: pointer;
  }

  .add {
    display: flex;
    gap: 8px;
  }

  .add input {
    flex: 1;
    min-width: 0;
    max-width: 18rem;
    min-height: 44px;
  }

  .add .btn {
    min-height: 44px;
  }

  .problem {
    font-size: 14px;
    color: var(--bad-text);
  }

  @media (pointer: coarse) {
    .x,
    .pick {
      min-height: 44px;
    }
  }
</style>
