# Configuration

## Interactive Setup

The easiest way to get started:

```bash
homebutler init
```

The setup wizard will:
- Auto-detect your local machine (hostname, IP)
- Walk you through adding remote servers (SSH user, port, auth)
- Sign in to each server to test it
- Show a summary before saving

If you already have a config, `homebutler init` lets you **add servers** to your existing config or start fresh.

## Config File Location

homebutler searches for a config file in the following order:

1. `--config <path>` — Explicit flag (highest priority)
2. `$HOMEBUTLER_CONFIG` — Environment variable
3. `~/.config/homebutler/config.yaml` — XDG standard location
4. `./homebutler.yaml` — Current directory

If no config file is found, sensible defaults are used (CPU 90%, memory 85%, disk 90%).

On Windows `~` is your profile folder, so step 3 is
`C:\Users\<you>\.config\homebutler\config.yaml`; `%APPDATA%` is not searched.
SSH keys and `known_hosts` are read from `C:\Users\<you>\.ssh`, where Windows'
own `ssh-keygen` puts them. A server's `key:` may be written `~/.ssh/id_ed25519`,
`~\.ssh\id_ed25519` or as a full path; in YAML, quote a Windows path with
single quotes or none, since double quotes treat `\U` as an escape.

`~/.homebutler/alerts.yaml` is not in that list. It is read as a fallback for
notify and webhook settings so an older setup keeps working, and homebutler
says so when it uses one:

```
warning: ~/.homebutler/alerts.yaml is deprecated, move rules/notify into config.yaml
```

Move those settings into the `notify:` and `alerts:` sections below, and the
warning stops.

```bash
# Recommended: use XDG location
mkdir -p ~/.config/homebutler
cp homebutler.example.yaml ~/.config/homebutler/config.yaml

# Or use environment variable
export HOMEBUTLER_CONFIG=/path/to/config.yaml

# Or just put it in the current directory
cp homebutler.example.yaml homebutler.yaml
```

See [homebutler.example.yaml](../homebutler.example.yaml) for all options.

## Validating Your Config

```bash
homebutler config validate
homebutler config validate --config ./homebutler.yaml
homebutler config validate --strict   # exit non-zero on warnings too
homebutler config validate --json
```

`config validate` is read-only: it starts no server, watcher, or install, and
never connects to a remote host. It reports three things.

**Which file was used, and which rule selected it.** With four resolution rules,
editing the wrong file is an easy mistake to make.

**What homebutler read from each section.** A section the file never set is
listed as `not set`, which is usually the answer to "why is my notify config
being ignored?".

**What is wrong or silently ignored.** Errors mean something will not work;
warnings mean the config parses but probably does not do what you intended:

```text
Findings
   ⚠️ Line 5: field notifiy not found in the homebutler config
      → Did you mean "notify"? Unrecognised keys are ignored silently, so this
        line currently has no effect.
   ❌ servers[0].host: Host is required for remote servers.
      → Set host, or set local: true if this entry is the machine homebutler runs on.
```

Two cases are worth calling out because nothing else surfaces them:

- **A key homebutler does not recognise is dropped without a word.** A typo
  such as `notifiy:` leaves notifications switched off with no error anywhere.
- **A `--config` path that does not exist falls back to built-in defaults**
  rather than failing, so commands run and succeed against a config that was
  never read. `config validate` reports this as an error.

## Notifications

Off by default. A channel is used only when its block has everything it needs,
so an incomplete block disables that channel and leaves the others alone —
`homebutler config validate` says which, and `homebutler notify test` sends one
message through each and reports them separately.

```yaml
notify:
  telegram:
    bot_token: "123456:AA..."
    chat_id: "987654321"
  slack:
    webhook_url: "https://hooks.slack.com/services/..."
  discord:
    webhook_url: "https://discord.com/api/webhooks/..."
  webhook:
    url: "https://example.com/hook"     # receives homebutler's own JSON payload
  ntfy:
    url: https://ntfy.sh                # or your own server
    topic: homelab
    token: "tk_..."                     # optional, for a protected topic
  gotify:
    url: https://gotify.example.com
    token: "AxxxxAppToken"              # application token, required
```

| Channel | Needs | Notes |
| --- | --- | --- |
| `telegram` | `bot_token`, `chat_id` | |
| `slack` | `webhook_url` | |
| `discord` | `webhook_url` | |
| `webhook` | `url` | Receives homebutler's JSON, not a provider's format |
| `ntfy` | `url`, `topic` | `token` only for a protected topic. On a public server the topic is the only thing keeping strangers out, so homebutler treats it as a credential |
| `gotify` | `url`, `token` | Gotify has no unauthenticated publish |

### ntfy and Gotify

Both are push servers people self-host to receive exactly this kind of message,
and both take their own shape rather than homebutler's webhook payload — which
is why pointing `notify.webhook` at one does not work without something in
between.

Messages arrive with a priority derived from the event rather than configured:
an alert that has **triggered** arrives high (ntfy `4`, Gotify `8`), and so,
from 1.20.0, does a **critical** threshold and a **flapping** target. A
recovery arrives at the default. That is so the one that should get through a
phone's quiet hours does, and the rest does not.

A test sends the event a triggered alert sends, so it arrives high as well.
Checking a channel is checking the path a real alert takes, and getting through
quiet hours is part of that path — a test that arrived quietly would have told
you nothing about the message you actually care about.

From 1.20.0 every message names the machine it is about: the `local: true` entry
in `servers`, or the hostname when there is none.

Tokens travel in a header, never in the URL, so a failed request cannot put one
into an error message or a log.

On a public ntfy server the topic is the access control — anyone who knows it
can subscribe and read everything homebutler sends — so pick a name nobody can
guess, and expect homebutler to hold the config file to `chmod 600` once a
topic is in it, the same as it does for a token.

```bash
homebutler notify test        # one message per configured channel, reported per channel
```

## Telegram Chat

The Telegram bot can also answer `/status`, `/report`, `/changes` and
`/doctor` in a private chat, and propose a container restart for you to
approve. It reuses `notify.telegram.bot_token`; who may use it is a separate
list. Groups and channels are not answered.

```yaml
chat:
  enabled: true                 # run inside watch start; homebutler chat runs it alone
  allowed_users: [123456789]    # Telegram user IDs; required, no default lets anyone in
  max_risk: read                # read, write or destructive; above read asks first
  audit_log: ~/.homebutler/chat/audit.jsonl   # the default; append-only, 0600, rotated at 10 MB
  model:                        # optional; without it the chat answers commands only
    provider: anthropic         # anthropic, openai, or openai-compatible (Ollama, llama.cpp, vLLM)
    model: claude-opus-5-5
    api_key: "<api-key>"        # kept like bot_token; the config must be 0600
    base_url: ""                # required for openai-compatible, e.g. http://127.0.0.1:11434/v1
    local: false                # unset: openai-compatible at localhost or a private IP is local
  digest:                       # optional; without it no digest is sent
    at: "08:00"                 # HH:MM, 24-hour, this machine's local time
```

`homebutler chat` refuses to start, and `config validate` reports an error,
when the chat is enabled with no `allowed_users` or without a bot token, or
when `model` names no provider or model, lacks the key `anthropic` and
`openai` need, or would send a key over plain http to an address that is not
local.

With `model`, a message that is not a command is answered by that model
through homebutler's tools. It runs reads itself and can only propose
anything above `read`, through the same approval a `/restart` gets. A model
that is not local is never sent raw container logs: `docker_logs` is not
offered to it, `watch_history` and `incident_context` lose `include_logs`,
and log fields are taken out of any result it is sent. See the
[chat docs](https://docs.homebutler.dev/monitoring/chat#questions-in-plain-words)
for which tools that leaves, and why a frontier model is recommended.

Inside `watch start`, an incident `watch.notify` sends is also sent to each
allowed user as a chat message carrying what `incident_context` found around
it, with **Restart**, **Logs** and **Dismiss** buttons. **Restart** opens a
fresh proposal, so it runs only on Approve and only within `max_risk`. When
`notify.telegram.chat_id` is one of `allowed_users`, that chat gets the chat
message instead of the plain line, so an incident arrives once; a `chat_id`
that is a group or someone else keeps the plain line, and so does an incident
the chat took and could not deliver there. With chat off, alerts are sent
exactly as before.

With `digest.at`, every allowed user gets a digest once a day at that time:
what `report`, `doctor` and the watch history say. It is sent at most once a
day, recorded in `digest.json` next to the audit log, so a restart does not
send it again, and one more than an hour late is skipped rather than sent.
`config validate` reports an `at` that is not a time of day.

## Phone Approval

`homebutler mcp` can ask one person on Telegram before an agent changes
something, and run it only when they press Approve. Reads are not asked about.
See [the docs](https://docs.homebutler.dev/agents/phone-approval) for how to set
it up, and for what it does not stop: it covers `homebutler mcp` only, and an
agent with a shell as you goes around it. 1.16.0 and earlier ignore this block
and ask nobody.

```yaml
mcp:
  approval:
    bot_token: "<bot-token>"    # a bot of its own, one per machine; the config must be 0600
    approver: 123456789         # the Telegram user ID of the one person who is asked, not the bot's
    min_risk: write             # write (default) or destructive: the lowest class asked about
```

The `mcp` key turns it on. Anything wrong in the block is an error in `config
validate` and never means off: `homebutler mcp` then answers reads and refuses
the rest, with the reason. That includes an `mcp:` with nothing under it, a
misspelt key, the bot of `notify.telegram`, a block after a `---` line, and a
block in `./homebutler.yaml`, which is the file of whatever folder a client
starts in. A file that is not valid YAML, or that others can read, stops the
server from starting, as it does most commands. A config file that is not found,
a misspelt `mcp`, and an `mcp` indented under another key still mean that nobody
is asked, unless the server was started with `homebutler mcp --require-approval`.

## Alert Thresholds

**Default thresholds** (no config needed):
- **CPU** — 90%
- **Memory** — 85%
- **Disk** — 90%

**Custom thresholds** via YAML config:

```yaml
alerts:
  cpu: 80
  memory: 70
  disk: 85
  sustain: 1m       # how long a level has to hold before it is reported; 0s reports every change
```

A threshold is reported once CPU, memory or a disk has stayed at the new
level for `sustain`, one minute by default, judged over every sample in that
time, and so is its recovery. Readings that stay at or above warning for the
whole minute are reported at the lowest level they all reached, even when they
flip between warning and critical. One sample over the threshold from a build,
or one under it, sends nothing, and neither does a sawtooth that drops back
under warning within every minute. With an `--interval` longer than `sustain`,
it takes two samples. `0s` reports every change at once.

### Containers stopping and starting

`watch start` and `alerts --watch` also tell you when a container stops and when it comes back. They report the change, not the state. A container that stays stopped is reported once, when it stops, and once more if it is already stopped when the watcher starts. It is not reported again on every check. Each later stop and start is a new change, and each is reported. What homebutler
itself did is not: a restart or stop from the chat, MCP, the dashboard,
`homebutler docker restart` or an alert rule, an install, an uninstall or a
purge, and a restore or a backup. The death of the run that was going when it
began, and the start it set, are not an incident, an alert or a flapping
restart. The death of the run a restart started, however soon, a death after
restarting a container that was already down, and one during a restart that
failed, are.

A check that looks in the middle of such an action leaves that container to the
next check, and so does an alert rule. A container that is then still down,
because the action failed or was killed and nothing started it again, is
reported. `watch check` knows every action since the check before it, several in
a row included, for eight days and up to the last 100 for each container; they
are in `~/.homebutler/watch/deliberate`.

A container you stop on purpose, such as one a cron job stops every night, therefore notifies you every time it does. List it under `ignore`, and neither its stopping nor its recovery is reported:

```yaml
alerts:
  ignore:
    - nightly-backup
    - scheduled-report
```

Names are container names exactly as `docker ps` shows them. Every container not listed is still watched. Rules under `alerts.rules` are separate and are not affected by `ignore`. `homebutler config validate` lists the ignored names under `alerts`.

## Backup Directory

```yaml
backup_dir: /mnt/nas/backups/homebutler
```

Default: `~/.homebutler/backups/`

Run `homebutler config validate` after changing this — a mistyped key here is
dropped silently, and backups keep going to the default location.

`backup.pause: false` copies the data while the apps go on writing to it, instead
of pausing them for the copy. `backup.max_pause` is how long an app is paused at most,
one minute (`1m`) by default: what would take longer to copy is copied while the app
runs. `0` means no limit. See [docs/backup.md](backup.md#apps-stand-still-while-they-are-copied).

`backup.alert_after` is how old the newest backup may get before a running
`homebutler watch start` tells the `notify` channels: `26h` for a nightly backup, `8d`
for a weekly one. A backup or a drill that failed is told too. Without the key nobody is
told about backups.

```yaml
backup:
  dir: /srv/backups
  alert_after: 26h
```

## Certificates

```yaml
certificates:
  - home.example.com:443
  - nas.lan:5001
```

`homebutler doctor` connects to each `host:port` (a bare host means 443),
fails a certificate that has expired or does not name the host, and warns
inside 14 days. Proxmox endpoints are checked without being listed. With no
list and no Proxmox endpoint, doctor reports nothing about certificates.

## Doctor

```yaml
doctor:
  image_updates:
    enabled: true     # default; false stops doctor asking registries
    cache_ttl: 6h     # how long a registry's answer is reused, 5m to 7 days
  accepted_ports:     # from 1.20.0: meant to listen on all interfaces
    - 8080/tcp        # a bare 8080 means the same
```

`accepted_ports` lists TCP ports that are meant to be open, one per entry
(`accepted_ports: 8080/tcp` does for a single one), and
`doctor` warns only about the others. It still says how many were accepted and
what answers on each. An entry it cannot read accepts nothing, and
`config validate` names it.

`doctor` asks the registry of each running container which digest its tag
names now, and reports a container whose tag names a different image as
`<name>: <tag> now names a different image in the registry`. That is one
anonymous `HEAD` request per tag for the manifest, plus the anonymous token
request Docker Hub and ghcr.io ask for first. When a running image is behind a
multi-arch tag, it may also send one anonymous `GET` of that tag's index, to
see whether the image is one of the platforms in it; it skips that when Docker
says the image was pulled as an index, which only its containerd store says.
Docker Hub counts that `GET` as a pull, and it is cached like the `HEAD`. No
credential is read or sent, nothing is pulled into Docker, and nothing
restarts.

Answers are kept in `~/.homebutler/registry/digests.json` for `cache_ttl`, so a
`doctor` or dashboard polling every few minutes asks each registry about a tag
about once in six hours. A cached answer that disagrees with what runs is asked
again before it is reported, once: after a fresh answer has disagreed with the
image a container runs, later runs report it from the cache until it expires,
and ask again only if the container is running a different image by then.
`doctor --no-save` and read-only MCP cannot record that, so with no cache left
by a saving run they ask about a behind container on every run. A `429` and a registry that wants credentials are
kept for the TTL, so a rate limit is waited out rather than spent. A registry
that did not answer is asked again on the next run. The whole check gives up
after ten seconds.

These findings are `info`: a tag that moved is not a fault, and an offline
machine should not turn `doctor --strict` red. `info` never sets the status.
A reference pinned by digest, an image built on this machine, and a registry
that wants credentials, rate limits or does not answer are listed under `N
running container(s) not checked against their registry` with the reason for each.

**Under `--server` the server's own config governs.** The check runs on the
server, so `enabled: false` here does not stop it there; set it in that
server's config. `doctor --no-save` reads the cache without writing it, and
read-only MCP sends it to a server for you; a server older than the flag is
asked again without it, since it has no image check and writes no cache.

Both keys are optional. A `cache_ttl` that is not a Go duration, or is outside
5 minutes to 7 days, is reported by `config validate`; the default is used for
the first, and the nearest end of the range for the second.

## Output Format

Default output is human-readable:

```
$ homebutler status
🖥  homelab-server (linux/arm64)
   Uptime:  42d 7h
   CPU:     23.5% (4 cores)
   Memory:  3.2 / 8.0 GB (40.0%)
   Disk /:  47 / 128 GB (37%)

$ homebutler status --all
📡 homelab      CPU   24% | Mem   40% | Disk   37% | Up 42d 7h
📡 nas          CPU    8% | Mem   40% | Disk   62% | Up 128d 3h
```

Use `--json` for machine-readable output (ideal for AI agents and scripts):

```bash
homebutler status --json
homebutler alerts --json
```

## Security

- **No network listener by default** — CLI and MCP modes never open ports. `homebutler serve` starts a local-only dashboard (127.0.0.1) on demand
- **Read-only by default** — Status commands don't modify anything. What they print is still about your machines — hostnames, addresses, open ports, usernames, host paths, and log lines from `docker logs` — so mind where the output is pasted
- **Explicit actions only** — Destructive commands require exact container/service names
- **SSH for remote** — Multi-server uses standard SSH (key-based auth recommended)
- **No telemetry** — Zero data collection, zero phone-home. `doctor` makes requests nobody named: it reads the certificate of each configured endpoint, and asks each running image's registry, anonymously, which image its tag names; see [Doctor](#doctor) to turn the second off
