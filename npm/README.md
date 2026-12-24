# homebutler

An MCP server that tells your AI agent what changed on your home server since it last looked, as typed JSON. It also reads status, Docker, ports and backups, and every tool is classed read, write or destructive.

This package downloads the [homebutler](https://github.com/Higangssh/homebutler) binary for your system and starts its MCP server. It needs Node.js 16 or later.

## Set it up

Add this to your MCP client's config (Claude Desktop, Claude Code, Cursor and others). It can only look:

```json
{
  "mcpServers": {
    "homebutler": {
      "command": "npx",
      "args": ["-y", "homebutler@latest", "--max-risk", "read"]
    }
  }
}
```

Change `read` to `write` or `destructive` to allow more. Without `--max-risk`, the agent gets every tool, restoring backups and deleting apps included. [What read mode covers](https://docs.homebutler.dev/agents/read-only-mode)

In read mode `report` saves no snapshot, so the agent has nothing to compare with until something else saves one. This package does not install the `homebutler` command. To run `homebutler report` yourself or from cron, [install it](https://docs.homebutler.dev/installation).

## Try it without a server

```json
{
  "mcpServers": {
    "homebutler": {
      "command": "npx",
      "args": ["-y", "homebutler@latest", "--demo"]
    }
  }
}
```

The demo answers with made-up data.

## Links

- [Setup for each client](https://docs.homebutler.dev/agents/mcp-server)
- [Every tool](https://docs.homebutler.dev/mcp)
- [Source](https://github.com/Higangssh/homebutler), [questions](https://github.com/Higangssh/homebutler/discussions) and [bugs](https://github.com/Higangssh/homebutler/issues)

The package used to be called `homebutler-mcp`. That name stopped at 0.7.3: if your config has it, change it to `homebutler@latest`.

## License

MIT
