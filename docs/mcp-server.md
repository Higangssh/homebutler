# MCP Server

homebutler includes a built-in [MCP (Model Context Protocol)](https://modelcontextprotocol.io/) server, so any AI tool can manage your homelab — with natural language.

> *"Check all my servers and list docker containers"*
>
> One prompt. Multiple servers. Full visibility.

<p align="center">
  <img src="../assets/mcp-tool-calls.jpg" alt="Claude Code calling homebutler MCP tools" width="800" />
</p>

<p align="center">
  <em>Claude Code calls homebutler tools in parallel across servers</em>
</p>

<p align="center">
  <img src="../assets/mcp-results.jpg" alt="homebutler MCP formatted results" width="800" />
</p>

<p align="center">
  <em>Formatted results: server status, Docker containers, and disk alerts — from one prompt</em>
</p>

## Try Without Real Servers

```bash
# Demo mode — realistic data, no real system calls
homebutler mcp --demo
```

Add `"args": ["mcp", "--demo"]` to your MCP config to try it instantly.

## Supported Clients

- **Claude Code** — Anthropic's CLI for Claude
- **Claude Desktop** — Anthropic's desktop app
- **ChatGPT Desktop** — OpenAI's desktop app
- **Cursor** — AI code editor
- **Windsurf** — AI code editor
- **Any MCP-compatible client**

## Claude Desktop extension

Each release carries a Claude Desktop extension for each platform, with the
homebutler binary inside, so it needs neither Node nor an installed
homebutler:

| Machine | Asset |
| --- | --- |
| Mac, Apple silicon | `homebutler_<version>_darwin_arm64.mcpb` |
| Mac, Intel | `homebutler_<version>_darwin_amd64.mcpb` |
| Windows, x64 | `homebutler_<version>_windows_amd64.mcpb` |
| Windows on Arm | `homebutler_<version>_windows_arm64.mcpb` |
| Linux, for other clients that install `.mcpb` bundles | `homebutler_<version>_linux_arm64.mcpb`, `homebutler_<version>_linux_amd64.mcpb` |

Download the one for your machine from the
[latest release](https://github.com/Higangssh/homebutler/releases/latest) and
double-click it, or drag it onto Settings → Extensions in Claude Desktop, then
choose Install.

The extension runs `homebutler mcp --max-risk read`: Claude can look, and
homebutler changes nothing ([read-only mode](#read-only-mode) below says what
that does and does not cover). To offer more, open the extension's settings in
Claude Desktop and set **Highest tool risk** to `write` or `destructive`. Any
other value, an empty one included, stops the server from starting, with
`--max-risk must be read, write or destructive` on its stderr, rather than
falling back to some other ceiling.

On its own, the extension in read mode never reports a change. `report`
compares against the last saved snapshot, and read mode never saves one, so
with nothing saved every report is a first look and says so. To get changes
reported, do one of these:

- Save snapshots outside Claude, by running `homebutler report` from an
  installed homebutler by hand or from cron. The extension reads the same
  `~/.homebutler/reports/snapshots/` and compares against the newest.
- Set **Highest tool risk** to `write`, so a report Claude runs saves a
  snapshot for the next one to compare against.

The extension reads the same config as the CLI,
`~/.config/homebutler/config.yaml`, so servers configured there are reachable
over SSH. It starts with `PATH` set to
`/usr/local/bin:/usr/local/sbin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin:/snap/bin`,
the list `watch install` and `serve install` give a supervised homebutler, so
it finds `docker` from Homebrew or Docker Desktop. A `docker` anywhere else is
not found. On Windows it sets no `PATH` and runs with the one Claude Desktop
has, so `ssh.exe` and `docker` are found where Windows finds them.

## Setup

Add to your MCP client config:

**Quick setup (no install needed):**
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

This one can only look. Change `read` to `write` or `destructive` to allow
more, or leave `--max-risk` out, which offers every tool.

In read mode `report` saves no snapshot, so on its own the agent never sees a
change. `npx` does not give you the `homebutler` command:
[install it](https://docs.homebutler.dev/installation) and run
`homebutler report` yourself or from cron, or change `read` to `write`.

Add this to `.mcp.json` (Claude Code / Cursor) or your MCP client config (Claude Desktop / ChatGPT Desktop).

**If homebutler is already installed:**
```json
{
  "mcpServers": {
    "homebutler": {
      "command": "homebutler",
      "args": ["mcp", "--max-risk", "read"]
    }
  }
}
```

Restart your AI client — homebutler tools will appear automatically.

## Read-only mode

To let an agent look at your servers without being able to change anything
through homebutler, start the server with `--max-risk read`:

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

With an installed binary, use `"args": ["mcp", "--max-risk", "read"]`.

Every tool is classed `read`, `write` or `destructive`, and the table below
shows which. `--max-risk` sets the highest class this server offers: `read`,
`write`, or `destructive` (the default, which offers everything). A tool above
the ceiling is left out of `tools/list`, and calling it by name is refused
with an error that names the ceiling and the tool's class. Both are needed,
because a client that knows a tool's name can call it without listing it.

`report` is classed `write` because it saves a snapshot. In read mode it is
still offered, and it always runs as `no_save`: it compares against the last
snapshot that was saved, by cron or by hand, and writes nothing. Whatever
`no_save` or `keep` the agent sends is overridden. With no saved snapshot yet,
it says so rather than creating one.

`install_update` is classed `destructive`. A server with a lower ceiling, `read`
or `write`, still offers it, and it always runs as `dry_run`: it says whether
the registry has another image for an app, and pulls and changes nothing.

What read mode does and does not mean:

- **It stops changes, not reading.** A read tool can still show you, and the
  agent, whatever it reads. `docker_logs`, and `watch_history` with
  `include_logs`, return log lines, which hold whatever the app printed,
  credentials included. `docker_top` names each process by ps's `comm`, the
  name `processes` reports, and nothing from its command line. Unlike
  `processes`, it does not leave out kernel threads. `docker_inspect` leaves
  out environment values but returns host mount paths and container addresses.
  `system_status` returns the hostname, OS, uptime and disk mounts;
  `open_ports` what is listening and on which address; `inventory_scan` all of
  that with the server's configured host. `docker_top` and the Proxmox task
  reads name users (`root@pam`), and `backup_list` and `doctor` name host
  paths. `config_validate` returns the config path, the server and Proxmox
  endpoint names and the backup directory, and quotes a key or token file
  path, a MAC address or a notify URL when it finds one wrong. A notify URL is
  quoted only as far as its host, with any scheme written at the start kept
  (`discord.com/…`, `htps://discord.com/…`). A `user:password@` before the
  host shows as `…@`, the path and query after it, where webhook tokens live,
  are left out, and a URL whose host cannot be picked out is quoted as `…`. A
  token written as the host itself, such as `<token>.ntfy.sh`, still shows,
  because nothing tells it apart from a hostname. Read mode decides what the
  agent can do, not what it can see, or what ends up in the conversation it is
  answering.
- **"Read" means no state changes on this machine or a remote one. It includes
  asking things outside them.** `network_scan` pings every address on the
  local subnet to fill the ARP table before reading it. The Proxmox reads and
  `doctor`'s endpoint check make HTTP requests to the Proxmox API you
  configured. `proxmox_script_command` returns a `curl … | bash` line for a
  community script and never runs it. None of these changes anything, but they
  are not silent.
- **It covers this MCP server, nothing else.** The same machine still has the
  CLI, `homebutler serve` and anything else installed. Read mode limits what
  an agent can do through this process.

### Tool annotations

Each tool in `tools/list` carries MCP `annotations`, so a client can use them
in its own approval prompt, for example asking before a destructive call. Both
`readOnlyHint` and `destructiveHint` are sent on every tool. They are a claim
about what one call to that tool can do, and they are never less cautious than
its class:

- A `read` tool is `{"readOnlyHint": true, "destructiveHint": false}`. Like
  the class, that says what a call does to the machine, not what it returns:
  the list above still applies.
- A `destructive` tool is `{"readOnlyHint": false, "destructiveHint": true}`.
- A `write` tool is `"readOnlyHint": false`, and `destructiveHint` is true when
  one call can delete or overwrite something that was already there.

`destructiveHint: false` on a write means a call only adds something, or
changes something that comes back without anyone acting: `docker_restart`,
`proxmox_guest_start`, `proxmox_guest_reboot`, `wake`, `watch_add` and
`notify_test`. It does not mean the call is harmless or invisible. A restart
still interrupts whoever is using the container, and `notify_test` sends a real
message to every channel.

Three writes are annotated destructive although their class is not, because of
something a call can take with it:

- `install_uninstall` runs `compose down`, which removes the app's containers.
  The app directory stays, and so does every catalogue app's data in it, but
  anything an app wrote inside its container rather than to that directory
  goes with the container.
- `report` prunes saved snapshots down to `keep`, which the caller sets. `keep:
  1` leaves one, and the history every later comparison is measured against is
  gone.
- `backup_create` prunes older archives when `backup.retention` is configured.

`watch_check` (which prunes incidents past the retention cap), `watch_remove`
(which deletes a watch-list entry), `backup_drill` (which prunes drill records
past the newest 50) and `install_app` (which rewrites an existing
`docker-compose.yml`, edits and all) are annotated destructive for the same
reason.

In read mode `report` is annotated as a read, and its description says it
never saves a snapshot, because it runs as `no_save` there. `install_update` is
annotated as a read under both `read` and `write`, where it is always a dry run.

`idempotentHint` and `openWorldHint` are not sent, so a client reads the spec's
defaults: not idempotent, and may reach things outside the machine. Neither is
true of a whole class. `docker_stop` twice does nothing more and
`docker_restart` twice restarts twice; `network_scan` pings the subnet and
`notify_test` posts to a chat service while `docker_list` asks only Docker.

Annotations are hints. A client may ignore them, and a server's hints are only
as trustworthy as the server. They do not replace `--max-risk`: a tool above
the ceiling is refused by this server whatever the client does with its hints.

## Phone approval

With an `mcp.approval` block in the config, the server asks the owner on
Telegram before it runs a `write` or `destructive` tool, and runs it only when
they press Approve. With `min_risk: destructive` it asks before the
`destructive` ones only. The steps, and what each answer means, are at
[docs.homebutler.dev/agents/phone-approval](https://docs.homebutler.dev/agents/phone-approval).
1.16.0 and earlier ignore the block and ask nobody.

- **It limits what goes through `homebutler mcp`.** An agent with a shell as
  you, or one that can edit your files, goes around it. The dashboard, the
  command line and alert rules do not ask.
- **It fails closed.** With a mistake in the block, reads work and everything
  else is refused with the reason. `--require-approval` does the same when no
  block was loaded at all, such as from a config file that was not found. When
  Telegram cannot be reached, every call it would have asked about is refused.
- **`report` never saves a snapshot** on a server that asks about writes,
  because asking for every report would teach you to press Approve unread.
- **The question outlives one call.** Clients give up on a call after about a
  minute, so after 45 seconds the agent is told `waiting` and makes the same
  call again, which does not ask twice. When the client closes, the question is
  withdrawn.
- Every answer to a call that needs approval has its status in `_meta`, under
  `dev.homebutler/approval`, but for one that is refused for its arguments,
  which is a plain error. In `tools/list` the descriptions of the tools that
  ask say so, and `cacheScope` is `private`.

## Available Tools

| Tool                     | Description                                                                                                            |
|--------------------------|------------------------------------------------------------------------------------------------------------------------|
| `system_status`          | CPU, memory, disk, uptime                                                                                              |
| `report`                 | Butler-style health report with snapshot comparison and suggested actions                                              |
| `doctor`                 | Read-only diagnosis of resource pressure, stopped containers, public ports, backup hygiene, notification readiness including whether watch will actually send anything, whether a watch service is installed, config file permissions, containers mounting the Docker socket, containers with data outside a named volume, Proxmox endpoints accepting any certificate, incident history nearing its limit, and configured Proxmox endpoint reachability |
| `watch_check`            | One-shot restart check on watched targets; reports systemd and pm2 targets as skipped rather than healthy              |
| `watch_history`          | Recorded restart incidents, newest first. Captured logs are excluded unless `include_logs` is set                      |
| `incident_context`       | One incident, by `id` or the latest for a `container`, with the report changes between the snapshot before it and the first one after it (or the current state, flagged `after_is_current`), split into `about_target` and `other_changes` by container identity. The window is placed at the restart (`anchored_on`), and `note` says any change in it may have come after the incident, or why nothing was compared |
| `watch_list`             | Targets being watched, with their kind and what the last check recorded                                                |
| `inventory_scan`         | Server inventory/topology: system, containers, app ports, system ports                                                 |
| `inventory_export`       | Export inventory as Mermaid (local) or JSON                                                                            |
| `docker_list`            | List containers                                                                                                        |
| `docker_restart`         | Restart a container                                                                                                    |
| `docker_stop`            | Stop a container                                                                                                       |
| `docker_logs`            | Container log output                                                                                                   |
| `docker_stats`           | Running container resource usage                                                                                       |
| `docker_top`             | Processes inside a container, read from the host — no exec, no TTY. Each command is ps's `comm`, nothing from the command line |
| `docker_inspect`         | Image, state, restart policy, ports, mounts, networks, health, and data a new container would start without. Env values are never included |
| `update_check`           | What is in the way of taking back an update of a Compose project: data outside volumes, images no registry has, unapplied edits. With `since_backup`, whether a project still has its data after an update. Pulls and changes nothing |
| `wake`                   | Wake-on-LAN magic packet                                                                                               |
| `open_ports`             | Open ports with process info                                                                                           |
| `network_scan`           | Discover LAN devices                                                                                                   |
| `alerts`                 | Resource threshold alerts                                                                                              |
| `actions_history`        | What homebutler itself did, newest first: tool, target, which way it was asked for, and how it ended. An MCP client's name is what it called itself |
| `backup_create`          | Create Docker compose backup archive                                                                                   |
| `backup_list`            | List backup archives                                                                                                   |
| `backup_drill`           | Boot a backup in isolation and verify app health                                                                       |
| `backup_restore`         | Restore volumes from a backup archive                                                                                  |
| `install_list`           | List installable self-hosted apps                                                                                      |
| `install_app`            | Install an app via generated docker-compose.yml, and wait a few seconds to see that it stays up. Says in `warning` when an earlier install's state could not be carried over |
| `install_status`         | Check installed app status                                                                                             |
| `install_uninstall`      | Stop an app while preserving data. Says in `warning` when part of that data is in Docker volumes outside the app directory |
| `install_update`         | Update an app homebutler installed, and put the old image and its data back when the new version does not work. `dry_run` only looks. Read `status` before reporting success |
| `install_purge`          | Stop an app and delete all data. Names any volume left behind in `kept_volumes` or `unchecked_volumes`                  |
| `processes`              | Top processes by CPU or memory, with zombies broken out separately                                                     |
| `config_validate`        | Check the config file this server is running on                                                                        |
| `proxmox_status`         | Proxmox VE version, cluster status, and resources                                                                      |
| `proxmox_guests`         | Unified QEMU/LXC guest list; optional `node`, `status`, `type` filters                                                 |
| `proxmox_node`           | Node detail; requires `node`                                                                                           |
| `proxmox_tasks`          | Recent tasks for a node; requires `node`                                                                               |
| `proxmox_guest_start`    | Start a guest; requires `node`, `type`, `vmid`, and literal `confirm: true`                                            |
| `proxmox_guest_reboot`   | Reboot a guest; requires `node`, `type`, `vmid`, and literal `confirm: true`                                           |
| `proxmox_guest_shutdown` | Gracefully shut down a guest; requires `node`, `type`, `vmid`, and literal `confirm: true`                             |
| `proxmox_task_status`    | Status of one task; requires `node` and the opaque `upid`                                                              |
| `proxmox_script_list`    | List the curated Proxmox VE Community Scripts catalog                                                                  |
| `proxmox_script_command` | Render the pinned install command for one Community Script; never fetches or runs it                                   |

Most read/check tools support an optional `server` parameter — manage every server from a single prompt. Destructive tools such as `backup_restore`, `install_purge`, `install_update`, and container stop/restart should only be called after the user clearly confirms intent.

`config_validate` is the exception: it has no `server` parameter. It answers whether the config this MCP server is running on is valid, which is a question about this machine, and pointing it at a remote would answer about a different file.

### What is deliberately not exposed

Omissions worth stating, so they read as decisions rather than gaps.

**`trust`** accepts SSH host keys on first use. An agent auto-accepting TOFU is exactly the boundary this project promises not to cross, so there is no tool for it and there will not be one.

**`upgrade`** replaces the running binary. **`serve`**, **`init`**, **`watch start`** and **`watch tui`** are daemons or interactive; neither shape fits a stdio request and response.

**`deploy`** is not part of the 1.0 surface. Remote install is the highest-risk surface here, and it was kept out of the tool set that 1.0 froze. If it comes, it comes as a new tool, which [compatibility.md](compatibility.md) allows without a major release.

## How It Works

```
You: "Check my servers and find any disk warnings"
AI → calls report or system_status + alerts on each server (in parallel)
homebutler → reads CPU/RAM/disk on local + remote servers via SSH
AI: "homelab-server /mnt/data is at 87% — consider cleaning up. Everything else healthy."
```

No network ports opened. MCP uses stdio (stdin/stdout) — only the parent AI process can communicate with homebutler.

### Protocol versions

homebutler implements the MCP revisions `2026-07-28`, `2025-11-25`,
`2025-06-18`, `2025-03-26` and `2024-11-05`. Modern clients send the protocol
version and client capabilities in each request's `_meta`; they can start with
`server/discover` without an `initialize` handshake. Legacy clients continue to
use `initialize` unchanged. An `initialize` request that carries modern `_meta`
is rejected because the two opening modes contradict each other.

For a tools-only stdio server these revisions describe the same tool surface.
Modern `tools/list` responses include `resultType`, a five-minute `ttlMs` hint,
`cacheScope: "public"` for the full list of a server that asks for no approval,
and a deterministic tool order. Every tool carries the `annotations` described
under [Tool annotations](#tool-annotations), on every revision. `2024-11-05`
predates them, so to a client of that revision they are an unknown field, as
`ttlMs` already is. What the later
revisions added is either out of scope here — resources, prompts, sampling,
roots, elicitation, tasks, and everything about Streamable HTTP — or already
how homebutler behaves.

### Two lists, two questions

`server/discover` advertises every revision this server can be reached by, both
eras, because a dual-era server genuinely answers an `initialize` handshake as
well as modern per-request metadata.

`UnsupportedProtocolVersionError` (`-32022`) lists only the revisions that may
appear in a request's `_meta`. A legacy revision arriving there is a
contradiction rather than a version the server declined, and offering it back
would tell a client to retry with the version it was just refused — the spec
asks the client to pick from that list and try again.

## Agent Skill

homebutler ships with an [Agent Skill](https://agentskills.io) that works across AI tools:

**Claude Code / Cursor / Gemini CLI** — copy the skill to your personal skills directory:

```bash
mkdir -p ~/.claude/skills/homebutler
cp skills/SKILL.md ~/.claude/skills/homebutler/
```

Then ask Claude Code: *"Check my server status"* — or invoke directly with `/homebutler`.

**OpenClaw** — install from [ClawHub](https://clawhub.ai/higangssh/skills/homebutler):

```bash
openclaw skills install @higangssh/homebutler
```

Manage your homelab from Telegram, Discord, or any chat platform — in any language.
