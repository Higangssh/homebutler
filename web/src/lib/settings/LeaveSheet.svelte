<script>
  import Sheet from '../Sheet.svelte';
  import { leaveAnyway, nav, stay, unsaved } from '../nav.svelte.js';

  // Asked when somebody goes somewhere else — the back link, another section,
  // another tab, the browser's Back — while a section has unsaved changes.
  // Staying is the default and has the focus.
  const what = $derived(
    unsaved.count > 0
      ? `Your ${unsaved.count} ${unsaved.count === 1 ? 'change' : 'changes'} to ${unsaved.title} will be lost.`
      : `What you changed in ${unsaved.title} and did not save will be lost.`
  );
</script>

{#if nav.asking !== null}
  <Sheet label="Leave {unsaved.title} without saving?" oncancel={stay}>
    <h3 class="dialog-title">Leave {unsaved.title} without saving?</h3>
    <p class="dialog-body">{what}</p>
    <div class="dialog-actions">
      <!-- svelte-ignore a11y_autofocus -->
      <button type="button" class="btn" autofocus onclick={stay}>Keep editing</button>
      <button type="button" class="btn danger solid" onclick={leaveAnyway}>Discard changes</button>
    </div>
  </Sheet>
{/if}
