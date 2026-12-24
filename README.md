<p align="center">
  <img src="assets/logo.png" alt="HomeButler logo" width="140">
</p>

<h1 align="center">HomeButler</h1>

<p align="center">
  <strong>Only the changes worth mentioning.</strong><br>
  A single Go binary that remembers what your server looked like last time,
  and tells you — or an agent — what moved.
</p>

<p align="center">
  <a href="https://homebutler.dev">Website</a> ·
  <a href="https://docs.homebutler.dev">Docs</a> ·
  <a href="https://github.com/Higangssh/homebutler/discussions">Discussions</a> ·
  <a href="https://github.com/Higangssh/homebutler/releases">Releases</a>
</p>

<p align="center">
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-yellow.svg" alt="License: MIT"></a>
  <a href="https://github.com/Higangssh/homebutler/releases"><img src="https://img.shields.io/github/v/release/Higangssh/homebutler" alt="Release"></a>
  <a href="https://glama.ai/mcp/servers/Higangssh/homebutler"><img src="https://glama.ai/mcp/servers/Higangssh/homebutler/badges/score.svg" alt="homebutler MCP server"></a>
  <a href="https://coveralls.io/github/Higangssh/homebutler?branch=main"><img src="https://coveralls.io/repos/github/Higangssh/homebutler/badge.svg?branch=main" alt="Coverage Status"></a>
  <a href="https://pkg.go.dev/github.com/Higangssh/homebutler"><img src="https://pkg.go.dev/badge/github.com/Higangssh/homebutler.svg" alt="Go Reference"></a>
</p>

<p align="center">
  <img src="assets/mascot.png" alt="HomeButler mascot holding a tiny server" width="220">
</p>

<p align="center">
  <img src="assets/report-card.svg" alt="homebutler report output: a port answered by a different service flagged under Needs Attention, then what changed since the last report — a container gone, one new, one recreated behind the same name, a process running a different invocation, a port that changed owner — then current status and the command to verify the port" width="680">
</p>

That is the whole idea. Most homelab tools show you a graph of right now, and leave
"does this matter?" to you. HomeButler remembers what your server looked like last
time, decides what is worth saying, and says it — six containers before and six after
is not "no change" when one of them is a different container.

<p align="center">
  <img src="assets/demo.gif" alt="a run through homebutler: report naming what moved since the last snapshot — a container gone, a port answered by something new, one recreated behind the same name — then the same answer as JSON with the kind as a field, then doctor listing what is exposed and what has never been backed up with the command for each, then a backup drill booting the archive in its own container and requiring an HTTP health check, then the same report on a phone, then the settings screen editing notification channels" width="820" />
</p>
<p align="center">
  <em>The whole thing in half a minute · <a href="https://www.youtube.com/watch?v=jwRuFoxNWOY">watch it full size</a></em>
</p>

## Why homebutler?

HomeButler helps you answer the boring but painful questions every homelab eventually creates:

- What is running on my server right now?
- Which container owns this port?
- Why did this service restart at 3 AM?
- Is my backup actually restorable?
- Can I install this self-hosted app without hand-writing another compose file?
- Can I let an AI assistant inspect my server without handing it a full SSH shell?

Self-hosting is not hard because one `docker compose up` is hard. It is hard because the maintenance never ends: ports collide, containers restart silently, backups look fine until restore day, and every server becomes a slightly different snowflake.

HomeButler is a small operations toolkit for that messy middle.

### Alongside what you already run

Keep Uptime Kuma for *is it up*, Beszel or Netdata for *the graph*, Dozzle for *the logs*.
HomeButler answers the question none of them ask: **what is different from last time, and does it matter?**

If Watchtower updates your containers, the next report shows the ones it recreated as `replaced`. More than five become one line
that names three and counts the rest. With `--json`, the report lists every one.
Containers from Portainer stacks show up like any other. Go on updating them in Portainer, whose
Compose files homebutler cannot read. `homebutler update` updates only the apps homebutler installed.

- **No agent on the other machines.** It needs an SSH login on each server and one copy of the binary there, put in place with `homebutler deploy`. That copy runs only when asked and listens on no port.
- **The judgement is a written rule, not a model.** What earns a line, and what is left out on purpose, is [on one page](https://docs.homebutler.dev/changes/report#what-is-left-out), and the same input gives the same report — no AI required, no account, no paid tier.
- **It checks that a backup comes back.** A backup you have never restored is a folder. [`backup drill`](https://docs.homebutler.dev/backups/drill) boots the archive as a second copy of the app and requires it to answer before calling the archive good.

## Quick Start

```bash
brew install Higangssh/homebutler/homebutler

# or, without Homebrew, on Linux and macOS
curl -fsSL https://raw.githubusercontent.com/Higangssh/homebutler/main/install.sh | sh
```

For Windows, a container, Go or a source build, see [Installation](#installation). Then, with nothing to set up:

```bash
homebutler report    # the first run saves a baseline
homebutler doctor    # what needs a look now, each with the command to run next
```

Change something, or come back tomorrow, and run `homebutler report` again. That is the one worth reading.
To get it without asking, let cron run it [every morning](https://docs.homebutler.dev/changes/report#every-morning),
with a line to copy that also sends it to your phone.

```bash
homebutler watch tui     # a live view in the terminal
homebutler serve         # the dashboard, at http://localhost:8080
homebutler init          # when you want to add more servers
homebutler --help        # the rest; most commands take --json for a script
```

## What it needs, and what it touches

- **It needs** Linux, macOS or Windows. Container features need the `docker` CLI and a user that is allowed to use Docker. No config file, no database, no account.
- **It sends no telemetry.** It goes online for what you ask for or set up: an upgrade, an app, a notification, the chat. `doctor` also asks each running image's registry, anonymously, which image its tag names now. `doctor.image_updates.enabled: false` in the config turns that off. [What leaves the machine →](https://docs.homebutler.dev/how-it-works#what-leaves-the-machine)
- **It opens no port by default.** `homebutler serve` answers on `127.0.0.1` unless you pass `--host`. The [container](#installation) is the exception: it publishes port 8080 on every interface, behind a token.
- **Nothing stays running unless you start it:** crash watching (`homebutler watch start` or `watch install`), the dashboard (`serve`) or the Telegram chat. Nothing stays running on the servers it reaches over SSH.
- **It keeps its files** in `~/.homebutler/`: snapshots, crash records, backups, and the data of the apps you install with it. The config, once you have one, is `~/.config/homebutler/config.yaml`. [Every path →](https://docs.homebutler.dev/how-it-works#where-files-live)
- **It comes off** with a few commands: [Uninstall](#uninstall).

## Reading a report

Look at the card at the top. Each change is three columns: **what kind of change**, **what it happened to**, and
**what exactly happened**. The kind is one of eight words, and it is the same word in
`--json`, so an agent branches on it without reading prose:

| Kind | Means | You would see it after |
| --- | --- | --- |
| `gone` | it was there last time and is not now | `docker rm`, a service stopping, a port closing |
| `new` | it was not there last time and is now | starting anything |
| `replaced` | same name, different thing underneath | `docker compose up -d`, which recreates the container and leaves the name and the count as they were |
| `image` | same container, different image | a pull that moves the tag off a running container |
| `state` | same container, running where it was stopped, or the reverse; or a process that keeps restarting | a crash, a crash loop, or bringing something back up |
| `port` | same port, a different process answering on it | one service taking over another's port |
| `disk` | a mount moved by more than half a gigabyte | anything that writes |
| `skipped` | the comparison could not be made | Docker was down when either snapshot was taken |

`replaced` is the one the rest of this exists for. A report that only compares counts answers
"no significant changes" while the thing you were running has been swapped out underneath you.
`skipped` is the second: an all-clear homebutler cannot stand behind is worse than no answer.

Each run saves a snapshot, and the next one compares with it. To look without moving that line, use
`homebutler report --no-save`. [More about reports →](https://docs.homebutler.dev/changes/report)

## What else it does

### Doctor

<p align="center">
  <img src="assets/doctor-card.svg" alt="homebutler doctor reporting a full disk, a stopped container, and a missing report baseline, each with the command to run next" width="700">
</p>

`homebutler doctor` finds the problems people usually discover too late: a full disk, stopped containers, ports open to
everyone, backups that are missing or were never tried, certificates about to expire, security updates that wait. It changes
nothing on the server. `--strict` exits non-zero, for cron and CI. [Everything it checks →](https://docs.homebutler.dev/changes/doctor)

### Crash watching

```bash
homebutler watch add --kind docker nginx
homebutler watch install    # hand it to systemd or launchd
homebutler watch history
```

Your container crashed at 3 AM — but **why?** While it runs, `watch` saves the dying logs of Docker containers, systemd units and
PM2 apps, names the likely cause, and says when something is stuck in a restart loop. It also checks CPU, memory and disk, and can
restart what is down. On Linux it stops when you log out, and stays off after a reboot, until you run `loginctl enable-linger $USER`
once. On macOS it runs while you are signed in. [Watch →](https://docs.homebutler.dev/monitoring/watch)

To hear about it, [get one message on your phone](https://docs.homebutler.dev/monitoring/notifications#get-one-message-on-your-phone)
with ntfy or Telegram. Slack, Discord, Gotify and webhooks work too. Alerts are per machine: `watch` sees the one it runs on.

### Backups that are tried out

```bash
homebutler backup                      # volumes, folders, compose files, .env
homebutler backup drill uptime-kuma    # does it come back?
homebutler restore ./backup.tar.gz     # add --allow-bind <folder> for a folder of the host
```

```
  🚀 Boot: ✅ container started in 0s
  🌐 Health: ✅ HTTP 200 on port 58574
  ✅ DRILL PASSED
```

**"Having a backup" and "being able to restore" are different things.** A drill boots the archive on a network and port of its own, asks
the app whether it works, and removes everything it made. Your running services are not touched. A restore keeps the data it replaced until you delete it.
Apps stand still while they are copied, for a minute at most. [Backup and restore →](https://docs.homebutler.dev/backups/backup-and-restore)

### Install apps, and update them with a way back

```bash
homebutler install list
homebutler install uptime-kuma
homebutler update uptime-kuma             # copies the data first, and goes back by itself when the new version does not work
homebutler update uptime-kuma --revert    # or later, when you say so
```

Jellyfin, Vaultwarden, Pi-hole, Gitea, Portainer and more, each with a `docker-compose.yml` you can read and edit.
[The apps, their ports and notes →](https://docs.homebutler.dev/apps/install-apps#available-apps)

For an app you installed yourself, `homebutler update <project> --check` says before you pull what is in the way of going back, and
`--check --since-backup` says afterwards whether it still has its data. [How to go there and back →](https://docs.homebutler.dev/apps/compose-updates)

### A map of the server

```text
$ homebutler inventory scan --filter exposed
🌐 Exposed Ports
   ├─ :8080/tcp · api-server
   └─ :8443/tcp · dashboard
```

What is reachable from outside this machine, and which container answers. Without the filter it is the whole tree, and
`inventory export` draws it as a Mermaid diagram. [Inventory and ports →](https://docs.homebutler.dev/changes/inventory)

### More than one server

```bash
homebutler init                    # asks for your servers and writes the config
homebutler deploy --server rpi     # put the binary there, once
homebutler report --server rpi
homebutler status --all
```

All of it goes over SSH, so no other port has to be opened. [Multi-server →](https://docs.homebutler.dev/running/multi-server)
A Proxmox VE cluster is read through its API, and a guest starts or stops only when you name it and pass `--confirm`.
[Proxmox VE →](https://docs.homebutler.dev/apps/proxmox)

### Dashboards

<p align="center">
  <img src="assets/web-dashboard.png" alt="homebutler web dashboard" width="900">
</p>

`homebutler serve` is a web dashboard inside the same binary. Without a token it only shows. With one it also restarts, backs up, installs and edits the settings.
`homebutler serve --demo` shows it with made-up data. [Web dashboard →](https://docs.homebutler.dev/running/web-dashboard)

<p align="center">
  <img src="assets/report-tab.png" alt="the Report tab on a phone: what needs attention first — a container recreated and not running, a port answered by something new — then the changes with their kind word, including a container replaced behind the same name and a comparison that could not be made, then doctor's findings ordered by severity with the command to run for each" width="380">
</p>

The Report tab is the screen somebody opens after a notification: what needs attention first, then what moved.
Already run [Homepage](https://gethomepage.dev)? [One snippet](https://docs.homebutler.dev/running/web-dashboard#add-a-homepage-card) puts a homebutler card on it.

<p align="center">
  <img src="demo/demo-tui.gif" alt="homebutler TUI dashboard" width="800">
</p>

`homebutler watch tui` is the same in a terminal, for every server in your config. [TUI →](https://docs.homebutler.dev/running/tui)

### Ask from Telegram

Send `/report` or `/doctor` to your own bot, or ask in plain words with a model you choose, a local one included. Only the people you list
get an answer, and anything that changes something waits for your Approve. [Telegram chat →](https://docs.homebutler.dev/monitoring/chat)

## MCP Server

An agent gets the same report as a person, as typed JSON, and no shell. This config can only look:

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

The trade-off: in read mode `report` saves no snapshot, so on its own the agent never sees a change. `npx` does not give you the `homebutler`
command, so [install it](#installation) and run `homebutler report` yourself or from cron, or change `read` to `write`. `destructive` allows the rest.
Without `--max-risk`, the agent gets every tool, restoring backups and deleting apps included.

It works with Claude Desktop, Claude Code, ChatGPT, Cursor, Windsurf and any other MCP client. For Claude Desktop there is also
[an extension](https://docs.homebutler.dev/agents/mcp-server#install-the-claude-desktop-extension) that needs no config and starts read-only.
[Setup for each client →](https://docs.homebutler.dev/agents/mcp-server)

**Your agent is on a laptop and the server is somewhere else?** Let the client start homebutler
[over SSH](https://docs.homebutler.dev/agents/mcp-server#your-agent-is-on-another-machine). Nothing has to listen on the network.

### Handing work to an agent

- **Limit it.** `--max-risk` sets the highest class of tool an agent is offered: `read`, `write` or `destructive`. It stops changes, not reading: logs and container details are still visible. [What read mode covers →](https://docs.homebutler.dev/agents/read-only-mode)
- **Approve it.** With an `mcp.approval` block in the config, homebutler asks you on Telegram before it runs a tool that changes something, and refuses when it cannot ask. [Phone approval →](https://docs.homebutler.dev/agents/phone-approval)
- **Check it.** `homebutler actions` lists what homebutler did, and whether it came from an agent, the chat, the dashboard, a rule or you. [Actions →](https://docs.homebutler.dev/cli/actions)
- **Know where it ends.** This covers what goes through `homebutler mcp`. An agent with a shell as you can go around it and run `docker` itself, and that is in no list.

## Installation

| | |
| --- | --- |
| **Homebrew**, macOS and Linux | `brew install Higangssh/homebutler/homebutler` |
| **Script**, macOS and Linux | `curl -fsSL https://raw.githubusercontent.com/Higangssh/homebutler/main/install.sh \| sh` |
| **Go** | `go install github.com/Higangssh/homebutler@latest`, without the web dashboard |
| **npm** | `npx -y homebutler@latest` starts the MCP server. It is not the command line. |
| **Release files** | [the latest release](https://github.com/Higangssh/homebutler/releases/latest), for a version or folder of your choice |

[Installation](https://docs.homebutler.dev/installation) has the details of each, and the build from source. As a container, homebutler is the hub that reaches your other machines over SSH. It cannot see the machine it runs on:

```bash
docker run -d --name homebutler -p 8080:8080 -v ~/.config/homebutler:/config \
  -v homebutler-state:/root/.homebutler -v ~/.ssh:/root/.ssh:ro \
  -e HOMEBUTLER_TOKEN="$(openssl rand -hex 16)" ghcr.io/higangssh/homebutler
docker exec homebutler printenv HOMEBUTLER_TOKEN   # the token, to sign in to the dashboard
```

Your `~/.ssh` is mounted read-only, so that it can use your key. Port 8080 answers on every interface, over plain HTTP. With
`-p 127.0.0.1:8080:8080` it stays on that machine. [Run in a container →](https://docs.homebutler.dev/running/container)

### Windows

Download the `windows_amd64` or `windows_arm64` zip from the [latest release](https://github.com/Higangssh/homebutler/releases/latest),
extract `homebutler.exe`, and put it in a folder on your `PATH`. On Windows, `ports` and `processes` are not supported.
Servers in your config are reached over SSH as from anywhere else.

### Update

```bash
homebutler upgrade    # this machine, and every server in your config
```

With Homebrew, use `brew upgrade homebutler` for this machine. Within 1.x, an update does not break what
[docs/compatibility.md](docs/compatibility.md) lists. [Upgrading →](https://docs.homebutler.dev/running/upgrading)

### Uninstall

```bash
homebutler watch uninstall    # only if you ran watch install
homebutler serve uninstall    # only if you ran serve install
brew uninstall homebutler     # or: rm "$(command -v homebutler)"
```

That leaves your config in `~/.config/homebutler` and everything else in `~/.homebutler`: snapshots, **backups**, and the data of the
apps you installed with it, which go on running in Docker. [Uninstall](https://docs.homebutler.dev/installation#uninstall) says
what to do with those before you delete the folder, and what is left on other servers.

## Questions and ideas

Ask in [Discussions](https://github.com/Higangssh/homebutler/discussions), and tell us there what you run and what you miss. If
homebutler did something wrong, [open an issue](https://github.com/Higangssh/homebutler/issues), and look at
[Troubleshooting](https://docs.homebutler.dev/troubleshooting) first: many errors are there word for word.

Everything else is at [docs.homebutler.dev](https://docs.homebutler.dev): [every command](https://docs.homebutler.dev/cli),
[every config key](https://docs.homebutler.dev/reference/configuration), [every MCP tool](https://docs.homebutler.dev/mcp).

## Contributing

Contributions welcome! Please open an issue first to discuss what you'd like to change.
[CONTRIBUTING.md](CONTRIBUTING.md) covers what homebutler accepts and what a new
target has to prove.

## Security

Found a vulnerability? Report it privately through
[the Security tab](https://github.com/Higangssh/homebutler/security/advisories/new)
rather than a public issue. [SECURITY.md](SECURITY.md) covers what is in scope
and what to expect.

## License

[MIT](LICENSE)
