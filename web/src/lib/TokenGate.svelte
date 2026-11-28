<script>
  let { rejected = false, onsubmit } = $props();

  let token = $state('');
  let busy = $state(false);

  async function submit(event) {
    event.preventDefault();
    const value = token.trim();
    if (!value || busy) return;
    busy = true;
    try {
      await onsubmit(value);
    } finally {
      busy = false;
    }
  }
</script>

<div class="gate">
  <form class="card" onsubmit={submit}>
    <img src="/mascot.png" alt="" class="mascot" width="56" height="56" />
    <h1>This dashboard needs a token</h1>
    <p class="lead">
      A token is configured, so every request has to carry it. Paste the one in
      <code>web.token</code> in your config file, the one you passed to
      <code>homebutler serve --token</code>, or, in a container,
      <code>HOMEBUTLER_TOKEN</code>
      (<code>docker exec &lt;name&gt; printenv HOMEBUTLER_TOKEN</code> prints it).
    </p>

    <label class="label" for="token">Token</label>
    <!-- svelte-ignore a11y_autofocus -->
    <input
      id="token"
      type="password"
      autocomplete="off"
      autofocus
      bind:value={token}
      placeholder="paste the token"
      aria-invalid={rejected}
      aria-describedby={rejected ? 'token-error' : undefined}
    />

    {#if rejected}
      <p class="error" id="token-error">That token was not accepted. Check it against the one the server was started with.</p>
    {/if}

    <button class="btn primary unlock" type="submit" disabled={busy || !token.trim()}>
      {busy ? 'Checking…' : 'Unlock'}
    </button>

    <p class="note">Kept in this browser only. It is never sent anywhere except this dashboard.</p>
  </form>
</div>

<style>
  .gate {
    min-height: 100vh;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px 16px;
  }

  .card {
    width: 100%;
    max-width: 28rem;
    padding: 32px 28px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .mascot {
    width: 56px;
    height: 56px;
    object-fit: contain;
    margin-bottom: 4px;
  }

  h1 {
    font-size: 24px;
    font-weight: 800;
    line-height: 1.3;
    letter-spacing: -0.02em;
  }

  .lead {
    font-size: 15px;
    line-height: 1.6;
    color: var(--text-2);
    margin-bottom: 8px;
  }

  .label {
    margin-top: 4px;
  }

  input[aria-invalid='true'] {
    border-color: var(--bad);
  }

  .unlock {
    margin-top: 8px;
    min-height: 48px;
    font-size: 16px;
  }

  .note {
    font-size: 13px;
    color: var(--text-3);
    margin-top: 4px;
  }
</style>
