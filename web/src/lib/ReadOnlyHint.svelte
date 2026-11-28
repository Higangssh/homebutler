<script>
  // One wording for every card the dashboard cannot edit without a token.
  // It names each place a token can come from and never says which one this
  // server used: the API does not tell the browser, on purpose.
  //
  // `what` is a thing to edit; `action` is something to do, for the cards
  // whose buttons are hidden rather than read-only.
  let { what = '', action = '' } = $props();
</script>

<p class="read-only">
  Read-only: to {action || `edit ${what}`} here, set <code>web.token</code> in the config and restart
  <code>homebutler serve</code>, or recreate the container with <code>HOMEBUTLER_TOKEN</code> set.
</p>

<style>
  .read-only {
    margin-top: 14px;
    padding: 12px 14px;
    border-radius: var(--radius-s);
    background: var(--bg);
    font-size: 14px;
    line-height: 1.55;
    color: var(--text-2);
  }

  .read-only code {
    background: var(--card);
  }
</style>
