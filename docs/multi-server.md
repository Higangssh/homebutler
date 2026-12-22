# Multi-server Management

Manage multiple servers from a single machine. homebutler connects via SSH and runs the remote homebutler binary to collect data.

## Setup

### 1. Install homebutler on remote servers

```bash
# From a machine with internet access:
homebutler deploy --server rpi

# Air-gapped / offline environments:
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o homebutler-linux-arm64
homebutler deploy --server rpi --local ./homebutler-linux-arm64
```

### 2. Configure servers

```yaml
servers:
  - name: main-server
    host: 192.168.1.10
    local: true              # This machine

  - name: rpi
    host: 192.168.1.20
    user: pi
    auth: key                # Recommended (default)
    key: ~/.ssh/id_ed25519   # Optional, auto-detects id_ed25519 / id_rsa

  - name: vps
    host: my-vps.example.com
    user: deploy
    port: 2222
    auth: password           # Also supported
    password: "your-password"
```

## SSH Authentication

Both key-based and password-based authentication are supported:

- **Key-based (recommended)** — Set `auth: key` (or omit, it's the default). If `key` is not specified, homebutler tries `~/.ssh/id_ed25519` then `~/.ssh/id_rsa` automatically.
- **Password-based** — Set `auth: password` and provide `password`. Not recommended for production.

To set up key-based auth:

```bash
ssh-keygen -t ed25519 -C "homebutler"
ssh-copy-id user@remote-host
```

## Usage

`--server` and `--all` reach another machine from `status`, `alerts`,
`ports`, `processes`, `report`, `actions`, `doctor`, `wake`, `network scan`,
the `docker` commands, `backup`, `backup list`, `backup drill`, `restore` and `deploy`.
`upgrade` takes `--all`, which is what it does anyway. Every other command
runs on this machine only and refuses both flags rather than ignoring them:

```
$ homebutler install jellyfin --server rpi5
error: install runs on this machine only; --server is not supported
```

```bash
# Query a specific server
homebutler status --server rpi
homebutler alerts --server rpi
homebutler docker list --server rpi

# Query all servers in parallel
homebutler status --all
homebutler alerts --all

# Deploy homebutler to remote servers (first install)
homebutler deploy --server rpi
homebutler deploy --all

# Upgrade local + all remote servers to latest
homebutler upgrade

# Upgrade only the local binary
homebutler upgrade --local
```

## What `--all` runs

`--all` asks every server in `servers:` at once and prints one line each:

```
$ homebutler alerts --all
📡 mac-mini     OK       | CPU    6% | Mem   36% | Disk    6% /
📡 rpi5         OK       | CPU    0% | Mem    5% | Disk   18% /
```

It runs `status`, `alerts`, `doctor`, `report`, `actions`, `processes`, `ports`,
`docker list`, `docker stats`, `backup list` and `network scan`. Each server is
asked for JSON, whether or not you passed `--json`, and the line is read from
that answer. A reading the answer did not carry is shown as `-`, not `0%`, and
a server that answered with something this version cannot read says so. With
`--json`, the output is a list of `{"server", "data"}` or `{"server", "error"}`,
one per server, with each server's own `--json` answer as `data`.

When a server could not be asked, or its command failed there, it gets a `❌`
line (or an `"error"` entry) and the run exits 1 after printing every server,
naming the ones that failed on stderr: `status failed on 1 of 2 servers: rpi5`.
`doctor --strict --all` exits 1 when any server did not pass, unreachable ones
included.

Everything else is refused with `--all`. `docker restart`, `docker stop`,
`backup`, `restore` and `wake` change the machine, and `docker logs`, `top` and
`inspect` read one container on one server; name the server with `--server`.
`report --all` saves a snapshot on every server, as `report` does on one; add
`--no-save` to compare without saving. `backup drill --all` is not the
multi-server flag: it drills every app in one archive.

An action sent with `--server`, or with a tool's `server` argument, is recorded
on the server that ran it and not here, with the origin it had here:
`homebutler actions --server rpi` shows it as `mcp, sent from another server`.
A server on a release from before the record runs the action and records
nothing. The other way round, an action sent from such a release is recorded on
the server as plain `cli`, even when an MCP client asked for it: the release
that sent it did not say.

## Upgrade

Upgrade checks GitHub Releases for the latest version, compares with each target, and updates only what's outdated:

```
$ homebutler upgrade
checking latest version... v0.8.0

upgrading local... ✓ v0.7.1 → v0.8.0
upgrading rpi5...  ✓ v0.7.1 → v0.8.0 (linux/arm64)
upgrading nas...   ─ already v0.8.0

2 upgraded, 1 already up-to-date
```

A binary built with `go install` or `go build` reports its version as `dev`.
When the one running `upgrade` is such a build, upgrade leaves it alone rather
than replace it with a release: the local line is `─ dev build, left as it is`,
it counts as skipped, not failed, and the remote servers are still upgraded.
Update it with `go install github.com/Higangssh/homebutler@latest`. A remote
server running a `dev` build is not skipped: upgrade replaces it with the
release, as it always has.
