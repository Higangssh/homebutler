---
name: homebutler
description: Tells an agent what changed on a server since it last looked - plus status, Docker, backups, Proxmox. Every tool is classed read, write or destructive, so an agent can tell a look from a change before it makes the call.
metadata:
  {
    "openclaw": {
      "emoji": "🏠",
      "requires": { "anyBins": ["homebutler"] },
      "configPaths": ["homebutler.yaml", "~/.config/homebutler/config.yaml"]
    }
  }
---

# Homebutler

[homebutler](https://github.com/Higangssh/homebutler) remembers what a server
looked like last time and reports only the changes worth mentioning. One Go
binary: no database, and no agent on the machines it watches — the binary is
deployed there once and runs only when asked, over SSH.

> This file is published to ClawHub as `@higangssh/homebutler`. The copy that
> matters lives in the repository at `skills/SKILL.md`, and a test in `cmd/`
> fails the build when a command or a tool named here stops existing.

## Use the MCP server, not the shell

Start `homebutler mcp` and call tools. Every tool is classed **read**, **write**
or **destructive**, and that classification is what lets an agent decide what it
may do without asking. It says what a call does to the machine, not what the
answer contains; what a read returns is under the classes, below. Shell
commands are for the handful of things no tool exposes, and for anything the
operator has to run themselves.

```bash
homebutler mcp
```

### The tools

**Read (30)** — nothing changes; see what a read still exposes, below.

- `system_status`, `processes`, `open_ports`, `alerts`, `alerts_history`
- `doctor` — health, exposure, backup age and readiness, as findings
- `inventory_scan`, `inventory_export`, `network_scan`, `config_validate`
- `docker_list`, `docker_logs`, `docker_stats`, `docker_top`, `docker_inspect`
- `update_check` — what is in the way of taking back an update of a Compose
  project, and what the images it runs now are called; with `since_backup`,
  whether it still has its data after an update
- `backup_list`, `install_list`, `install_status`
- `watch_list`, `watch_history`
- `actions_history` — what homebutler itself did, which way it was asked, and
  how it ended; `claimed_client` is a client's own name for itself. A missing
  entry proves nothing: another user's homebutler, such as a root watch
  service, keeps its own list, old entries are dropped, and an action whose
  record could not be written still ran. `unfinished` is still running, killed,
  or ended without its end being written, so check before repeating it
- `incident_context` — one incident with the changes between the last report
  before it and the first after, split into changes to that container and
  everything else; any of them may have come after the incident
- `proxmox_status`, `proxmox_guests`, `proxmox_node`, `proxmox_tasks`,
  `proxmox_task_status`, `proxmox_script_list`, `proxmox_script_command`

**Write (13)** — something changes, or something leaves the machine.

- `report` — the comparison, and it saves a snapshot
- `docker_restart` — also starts a container that is stopped, so leave one the
  operator stopped on purpose alone
- `wake`, `notify_test`
- `backup_create`, `backup_drill`
- `install_app`, `install_uninstall`
- `watch_add`, `watch_check`, `watch_remove`
- `proxmox_guest_start`, `proxmox_guest_reboot`

**Destructive (5)** — ask first.

- `backup_restore` — overwrites volumes with an archive
- `docker_stop` — stops a service. `docker_restart` starts it again
- `install_purge` — removes an app and deletes its data
- `install_update` — stops an app, updates it, and undoes that when the new
  version does not work. `dry_run: true` only looks, and needs no permission
  - The operator may have gone back from the newest version. The tool then says
    so and leaves the app alone. Do not run `--retry` or `--revert` for them:
    going back takes out of the app what was written since
- `proxmox_guest_shutdown`

### What the classes mean for you

- **read** — changes nothing on the machine, so running one needs no
  confirmation. What comes back is another matter: hostnames, internal
  addresses, what is listening, what is running, usernames, host paths, log
  contents. `docker_top` names each process inside a container by the kernel's
  name for it, with nothing from its command line; ask the operator to run
  `homebutler docker top` themselves when the arguments matter.
  `config_validate` names the config file, the servers, the Proxmox endpoints
  and the backup directory, and quotes a key or token file path, MAC address or
  the host of a notify URL it finds wrong. `network_scan` lists every device on
  the subnet, not only the configured servers. So read the machine the operator
  is asking about rather than every machine in the config; `--all` and
  `inventory_scan` are answers to a question somebody asked, not a way to begin.
  Summarise what matters instead of returning raw logs, port tables or JSON into
  a conversation other people can read.
- **write** — something changes on the machine, or a message leaves it. Do it when
  it follows from what was asked, and say afterwards what changed.
- **destructive** — **never on your own initiative.** Only when the operator asked
  for that specific action on that specific target, in the turn you are answering.
  Do not infer one from a goal: "free up space" is not permission to run
  `install_purge`, and "make it match production" is not permission to run
  `backup_restore`.

Only the three `proxmox_guest_*` power tools take a `confirm` argument and fail
without it. `backup_restore`, `docker_stop`, `install_purge` and
`install_update` have none: the call itself is what does it. So the rule is not
the argument — the rule is that the operator asked.

When an action is refused for lack of confirmation, say what would be destroyed
and let the operator decide. Do not re-send the same call with the confirmation
set.

Two things about reads that are easy to miss:

- **A remote read is not free.** It is an SSH round trip to somebody's server,
  every time. Polling in a loop is a cost they pay.
- **"What changed?" does not need a sweep.** `report` already answers it by
  comparing against the last snapshot, which is why it is the first thing to
  reach for rather than a tour of every tool.

### When the owner has to approve

A server can be set up to ask its owner on their phone before it changes
anything. Its tool descriptions then say "Asks the owner on their phone first".
Make the call as usual and do what the answer says:

- **waiting** — not run yet. Make the same call again, with exactly the same
  arguments, and keep doing that until the answer changes. It does not ask
  twice. Do not end the turn on it: if the session ends, the question is
  withdrawn.
- **running** — approved, and not finished. The same call again gets the result
  and does not run it twice.
- **declined** — the owner said no. Do not call it again, and do not do the
  same thing with another tool or in a shell. Ask what they want instead.
- **expired**, **busy**, **unavailable** — nothing ran. Say why, and leave it to
  the owner. None of them is a reason to go around homebutler.

## Start here: what changed?

`report` is the answer to "how is my server doing?" — it compares the machine
against the last snapshot rather than describing the present.

Each change carries a **kind**, and `--json` carries the same word, so branch on
it rather than reading the sentence:

| Kind | Means |
| --- | --- |
| `gone` | it was there last time and is not now |
| `new` | it was not there last time and is now |
| `replaced` | same name, different thing underneath — a recreated container |
| `image` | same container, different image — a pull moved its tag off it; a container recreated onto a new image is `replaced` |
| `state` | running where it was stopped, or the reverse — or a process that keeps restarting |
| `port` | same port, a different process answering on it |
| `disk` | a mount moved by more than half a gigabyte |
| `skipped` | the comparison could not be made — not an all-clear |

A comparison that found nothing leaves `notable_changes` as `[]`, and
`needs_attention` and `suggested_actions` are `[]` when there is nothing in them —
never `null`. An empty list is the all-clear; a `skipped` line is not.

```json
{"kind": "replaced", "target": "vaultwarden",
 "detail": "recreated, 4f2a1c → 9b7e03, vaultwarden:1.32 → vaultwarden:1.33",
 "text": "replaced: vaultwarden — recreated, …"}
```

`needs_attention` and `suggested_actions` have the same shape. An action may
carry a `command`, and when it does it also carries `runner` and `tool`:

- `runner: mcp` — call `tool` and carry it out
- `runner: cli` — homebutler can do it, no tool exposes it; the operator runs it
- `runner: shell` — not a homebutler command at all

An action with nothing to run — "address the items above" — has no `command`,
and then no `runner` either. All three are omitted rather than sent empty, so
absence means there is nothing to offer rather than something unclassified.

`doctor` findings carry the same three fields. **Check `runner` before offering
to fix something.**

## What needs a shell

```bash
homebutler init
homebutler trust <server>
homebutler watch install
homebutler watch tui
homebutler serve --token <token>
homebutler serve install
homebutler deploy --server <name>
homebutler upgrade
```

No tool exposes any of these, and a test checks that against the registry
rather than trusting this list.

### Updating a Compose app by hand

`install_update` is for apps homebutler installed. For any other Compose project,
call `update_check` with its name before you or the operator pull or recreate
anything, and tell the operator what it says. When `way_back` is `gaps` or
`unknown`, stop and settle those findings first. It does not see plain files
outside a volume, or data in a database of another project or machine: ask the
operator about those. When the operator then asks for the update:

1. Write down `old_image` of every service, `compose` if it is there, and every
   `bind` in `data`.
2. `backup_create` with `project`, and keep `archive` from the answer. Without
   `project` it holds every app, and a restore takes them all back. Stop and ask
   when `warnings` is not empty or `left_out` names data of this app.
3. In its folder: `docker compose pull`, then `docker compose up -d`. When
   `compose` was there, use it in place of `docker compose`, here and below.
4. `update_check` with `project` and `since_backup: true`. Tell the operator every
   finding with `look: true`, and ask whether they wanted it. On `too_early`, ask
   again in five minutes. `nothing_found` is no proof.
5. Ask the operator to open the app and look for something they added lately.
   Running is not working, and an app that lost its data opens too.

Somebody else may have updated it, by hand or with a tool that does it by itself.
Step 4 works then too, if there is a backup from before. Until the operator has
seen their data, delete no volume and no image.

Going back loses what was written since, so ask first. The order matters:

1. `docker compose down`, never with `-v`.
2. Put `old_image` into the compose file, for every service that was updated.
3. `homebutler restore <archive>`, with `--allow-bind <folder>` for each `bind`.
   Go on when it says `Restore complete`, or when all it names as not restored
   is data this app only reads. Otherwise the old version starts on data the new
   one has changed.
4. `docker compose up -d`.

### Replacing a container by hand

A container made anew, to update it or to change a setting, has only what is in
a named volume or a host folder. Before you or the operator remove or replace
one, call `docker_inspect` and read `data_at_risk`. If it names something, copy
that data out, give the new container a volume for it, and check that the data
is there before you say it is done. An empty list is no promise, since plain files
are not found, and no list at all means nothing was looked for. Never call the old container safe to remove until the new one has
its data.

### `restore` has a tool, and you should still run it yourself

`restore` writes over the data an app is running on, and the path it writes to
comes from the archive rather than from you — which is why the CLI refuses a
bind mount unless you name the path with `--allow-bind`. There is a
`backup_restore` tool, and over MCP it refuses the archive's bind mounts, for the
same reason: an agent has no way to name a host path it is allowed to write to.
The one exception is the data folder of an app `homebutler install` put on that
machine.

It stops the containers that use the data and starts them again, so the app is
down for a moment. Read `status` before saying it worked: `partial` and `none`
mean mounts are listed in `refused`. Most home Compose files keep data in
folders, so this is common, and the app is not back yet. `finish_command`, from
1.20.0, restores those folders too. Show it to the user and ask whether the paths
in it are their apps' folders: the archive chose them. If you sent the restore to
another server, say that the command is to be run on that server, since it does
not name it. A refused mount without
`needs_allow_bind` is not in that command, and its `reason` says why; never add an
`--allow-bind` for one yourself. `kept` says where the replaced data is;
leave deleting it to the user, and do not add `--no-keep`, which deletes it,
unless they ask for that.

```bash
homebutler restore <archive>
```

### `trust`, and when it is required

```bash
homebutler trust <server>
homebutler trust <server> --reset
```

Since **0.34.0**, a server that signs in with a **password** must be trusted
before the first connection: homebutler will not send a password to a host it
has not been told to trust, because whatever answers at that address would
receive it. **Key authentication still trusts on first use** — the private key
never leaves the machine.

### `watch` supervises, `watch tui` displays

```bash
homebutler watch add <container>
homebutler watch install
homebutler watch tui
```

`watch` is a restart tracker: it records incidents, captures the logs from the
moment a container went down, and notifies. `watch install` hands that loop to
the machine's own supervisor — a systemd user unit or a launchd agent — so it
needs no terminal. On Linux it still stops at logout until
`loginctl enable-linger $USER` was run once. That is the one part of homebutler that stays
running, and it runs where the operator installed it, not on the machines it
watches. It is not a live dashboard — that is
`watch tui`, and it is for a person rather than an agent.

### `serve` edits, with a token

```bash
homebutler serve
homebutler serve --token <token>
homebutler serve --host 0.0.0.0 --token <token>
homebutler serve install
```

Since **0.33.0** the dashboard edits the config file: alert thresholds,
notification channels, Wake-on-LAN devices, servers and Proxmox endpoints.
Without a token it is read-only and the write routes do not exist at all. The
token can also live in the config file as `web.token`, which is where `serve
install` reads it: a unit file is not homebutler's to protect, and `--token`
is visible in `ps` to every user on the machine. Since **1.5.0** `serve` also
takes it from `HOMEBUTLER_TOKEN`, which is how the container image is meant to
get one. It is the last place `serve` looks, after `--token` and `web.token`,
and `serve` removes it from its environment once read, so the commands it runs
do not inherit it. `serve install` still reads only `web.token`. The Report
tab shows what `report` reports. There is a container image,
`ghcr.io/higangssh/homebutler`, which reaches the machines in `servers:` over
SSH — a container cannot see the host it runs on, and says so rather than
answering with its own numbers.

## Notifications

Channels: **telegram**, **slack**, **discord**, **webhook**, **ntfy**, **gotify**.
ntfy and Gotify are the two self-hosted push servers, and each takes its own
shape rather than a webhook payload. Tokens travel in a header, never in a URL,
so a failed request cannot put one in a log.

```bash
homebutler notify test
```

`notify_test` reports each channel separately, so a failure names the channel
that failed rather than all of them.

Since **1.21.0** an alert that could not be sent is kept, and a running `watch`
sends it later with `Late:` in its title. It tells when something happened, not
that it is still so: look at the present state before acting on one. `doctor`
warns about a channel with alerts that wait.

## Proxmox

Configured under `proxmox:` with an API token. The read credential and the one
that performs guest actions are separate: without an action token, start, reboot
and shutdown are unavailable rather than falling back to the read credential.

```bash
homebutler proxmox status
```

## Backups, and proving one comes back

```bash
homebutler backup
homebutler backup list
homebutler backup drill <app>
homebutler backup drill --all
homebutler restore <archive>
```

`backup drill` is the one to reach for when somebody asks whether backups are
trustworthy: it unpacks the archive into a container with a network and port of
its own, starts the app on that data, and requires an HTTP health check to
answer.

A backup says what it does not hold: read `left_out` in `backup --json`, where
each entry has a reason, before telling somebody everything is backed up. An
entry with `"incomplete": true` in `backup list --json` cannot be restored. Repeat what `warnings` says: the archive may hold half replaced
data that a killed restore left.

Nobody is told when a scheduled backup fails or no longer runs, unless
`backup.alert_after` is in the config (since **1.21.0**, such as `26h` for a
nightly one) and `watch` runs. Suggest the key when `doctor` says so; it is the
operator's to set.

## Installing apps

```bash
homebutler install list
homebutler install <app>
homebutler install status <app>
homebutler install uninstall <app>
homebutler install purge <app>
homebutler update <app> --dry-run    # is there another image, and could it be updated?
homebutler update <app>
```

`update` takes a minute or more, and the app is down for part of it. Run the dry
run first and show the operator the answer. An `available` update is not a
request to install it. Afterwards read `status`, not only whether the call came
back: `refused`, `not_updated`, `rolled_back` and `rollback_failed` all mean the
app was not updated. Then:

- `updated` means the new version answers its health check. Say that, not that
  everything works, and ask the operator to look at the app.
- `rolled_back` means what was written while the new version ran is no longer in
  the app. Say so, with the two times and the folder in `kept`.
- `rollback_failed` means the app needs a person now. Pass on `reason` and `next`
  and do not try to repair its data yourself.
- Do not run the same update again after `rolled_back`: it pulls the same image.
- `recovered` means the call saw to an earlier update that had been cut off, and
  began no new one. If it is `refused` then, the operator decides: do not run
  `homebutler update <app> --undo` unasked, since it takes what was written since
  out of the app.

Never do it by hand with `docker compose pull` and `up` instead: there is no way
back from that when the new version has changed the data.

## Output and config

Every command takes `--json`. Commands that can reach another machine take
`--server <name>` and `--all`.

Config is found in this order: `--config <path>`, `$HOMEBUTLER_CONFIG`,
`~/.config/homebutler/config.yaml`, `./homebutler.yaml`. Sections: `servers`,
`wake`, `alerts`, `notify`, `proxmox`, `watch`, `backup`.

```bash
homebutler config validate
```

## Prerequisites

Install a version, not whatever is newest at the moment the command runs. An
agent that installs an unpinned executable cannot say what it ran.

```bash
brew install Higangssh/homebutler/homebutler       # pinned formula, our own tap
go install github.com/Higangssh/homebutler@v1.21.0
```

Taking a release archive instead means checking it against the checksums the
release publishes:

```bash
V=1.21.0
BASE=https://github.com/Higangssh/homebutler/releases/download/v$V
curl -fsSLO $BASE/homebutler_${V}_linux_amd64.tar.gz
curl -fsSLO $BASE/checksums.txt
sha256sum --check --ignore-missing checksums.txt   # macOS: shasum -a 256 --check …
# must print: homebutler_1.21.0_linux_amd64.tar.gz: OK
tar xzf homebutler_${V}_linux_amd64.tar.gz
```

On Windows the archive is `homebutler_${V}_windows_amd64.zip` (or
`_windows_arm64.zip`), with `homebutler.exe` inside, checked against the same
`checksums.txt`.

There is a container image, `ghcr.io/higangssh/homebutler:1.21.0`, pinned the
same way.
