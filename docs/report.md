# report

`homebutler report` compares the server against the last time it looked and
says what moved. It writes a snapshot on every run, keeps the last few, and
diffs the current one against the previous.

```bash
homebutler report            # human-readable
homebutler report --json     # complete, ungrouped
homebutler report --no-save  # look without writing a snapshot
```

## The three columns

A change is a kind, a subject and a detail, and they have different jobs.

- **Kind** names what sort of change it is. It is one of eight fixed words and it
  reaches `--json` unchanged, so anything reading the output branches on it. Adding
  or renaming one is a breaking change after 1.0.
- **Subject** names what the change happened to — a container name, a listener, a
  mount, an executable.
- **Detail** says what exactly happened, in prose meant for a person. It is free to
  change between releases, and nothing should ever have to parse it.

When nothing changed, `--json` carries no line at all: `notable_changes` is `[]`,
and the terminal prints *No significant changes since last report.* in its place.
A `skipped` line is the other case — a comparison that could not be made, on a
first run or when a collector did not answer — and is never an all-clear.

That split is why `replaced` reads `recreated, 7d4a91f0aa11 → 91be0322bb22` rather
than the two identifiers alone: the identifiers are the evidence, the sentence is
what a reader needs.

## What earns a line

Changes are compared by identity, not by count. Six containers before and six
after is not "no change" when one of them is a different container.

| Kind | Means |
| --- | --- |
| `gone` | a container or listener that was there and is not |
| `new` | one that is there and was not |
| `replaced` | the same name, a different container underneath; when it came back on a new image under the same tag, the detail gives both image IDs |
| `image` | the same container, a different image — in practice a pull that moved the tag off a running container, so Docker names its image by ID |
| `state` | the same container, running where it was stopped or the reverse; or a process restarting, started again since a report at which it had just restarted |
| `port` | the same port, a different process answering on it |
| `disk` | a mount whose usage moved by more than half a gigabyte |

Processes are compared the same way. A process is identified by its executable
name and a hash of its full invocation, so `python3 /opt/old.py` becoming
`python3 /opt/new.py` is a `replaced`, not silence.

`replaced` is reserved for the case where it is true: one invocation under a
name before, one after, and they differ. Names like `python3`, `bash` and `ssh`
routinely run several at once, and one of them exiting is reported as a
departure under a name that is still running — nothing was replaced.

`replaced` is the one worth knowing about. A container recreated under the same
name leaves every count identical, so a report that compares counts says
nothing at all — which is what this one did before 0.26.0.

## What is deliberately left out

A report nobody reads is worse than no report. These are excluded on purpose:

- **Uptime and status strings.** `Up 4 hours` becomes `Up 9 hours` between any
  two runs. Comparing it would put a line in every report forever.
- **CPU and memory.** They move on every sample. A single-sample delta is
  noise, not a change; a real signal needs a threshold and a duration behind
  it, which is a separate feature rather than a diff.
- **Restart counters that moved without a state change.** A container that
  restarted and came back is in the same state it was in.
- **Processes that have not been running for a minute.** Measured rather than
  guessed: two runs thirty seconds apart on an idle machine reported `new head`
  and `new sed` — the shell pipeline that was reading the report. Cron jobs and
  package managers arrive the same way. A process held back is not lost; it is
  reported on the next run, by which time it has earned the word "new". The
  rule decides what a comparison says, not what a baseline remembers: the
  first report keeps its young processes as `unconfirmed`, so something that
  started half a minute before it — a container just recreated, the tmux
  session the report was run from — is not called new the next day. A process
  counts once a snapshot has seen it running for a minute. Until then it is
  neither new nor gone, so the report's own ssh session, shell and `| jq` get
  no line as long as they are under a minute old at each report, and nor does
  a job that runs for a few seconds every so often. A shell that has been open
  longer is the operator's, and is `gone` once it is closed. The
  cost is that something never seen running for a minute that then stops is
  not reported either. A daemon that restarted with the same command line just
  before a report is the same daemon, and is neither gone nor new. One that
  had restarted just before the last report and has started again since is
  `state: restarting`, which is what a crash loop looks like from the process
  table. A daemon reloaded on a schedule shortly before every report, as
  logrotate does, gets the same line, and it is true of it. A crash loop that
  changes its command line each time is a different invocation each time,
  and shows as `gone` once rather than `restarting`.
- **Daemons systemd starts on demand, appearing or leaving.** Some services
  are started over D-Bus when something asks them a question and exit once
  idle: `fwupd` and `packagekit` on Ubuntu are two. Whether one is running
  when a report is taken is chance, so it gets no `new` or `gone` line. On
  Linux, a process's service is read from `/proc/<pid>/cgroup`, and every
  service found is asked about in one `systemctl show` call. A service is on
  demand when its unit file is `static`, nothing wants or requires it, and a
  D-Bus name or a socket starts it. `udisks2` has a bus name too, but it is
  enabled and wanted by `graphical.target`, so it is still reported. A service
  a timer or a path unit starts is not on demand: `apt-daily` and `fstrim`
  run jobs, and one still there a minute later has hung, which is `new`. A
  different command line under the same name is still `replaced`, on the
  report that first sees it. An on-demand daemon young at two reports in a
  row is not `restarting`, since being started again is what it does.
  Whenever the service cannot be determined — macOS, no systemd, a process in
  a user's session or a container, a cgroup that cannot be read, a
  `systemctl` that fails or has not answered within two seconds — the process
  is compared as before. The snapshot records it as `on_demand: true` on the
  process, because a `gone` is judged from the older snapshot: the process
  is not running at the newer one to be asked about.

  The cost is a daemon started the same way that stays up once started.
  systemd records how a service is started, not whether it exits by itself,
  and nothing in the unit says which. `polkit` is the usual one: static and
  started over D-Bus like `fwupd`, so on a host where nothing requires it,
  `polkitd` stopping is not reported either. Where something does require
  it, as `ModemManager` does on Ubuntu, it is compared as before.
- **Processes that belong to a container, or to `watch`.** Anything running
  inside a container, Docker's per-container `containerd-shim` and
  `docker-proxy`, and the helpers `homebutler watch start` runs are left out of
  the process comparison; a process is placed by walking its parents. The
  container line already says when one is recreated or changes image, and
  saying it again through the process table turned one recreated container
  into seven lines. What this gives up is a command line changing inside a
  container that kept running, which `report` no longer sees. A process
  restarting with the same command line was never a change here, since a
  process is its name and invocation, and a container that stops or is killed
  is what `watch` is for. The `watch` process itself is still compared:
  it stopping is news.
- **The command line itself.** A snapshot keeps the executable name and a
  twelve-character hash of the invocation, never the arguments. Command lines
  carry secrets in flags, and `~/.homebutler/reports/snapshots/` has never had
  to be handled as a credential store.
- **Anything from a collector that did not answer.** If Docker was down when
  either snapshot was taken, container changes are not compared at all and the
  report says so. Reporting every container as gone because the daemon was
  restarting would be worse than reporting nothing.

## Grouping and truncation are human-only

More than five changes of one kind collapse into a single line that names three
and counts the rest:

```
state     7 containers  postgres, redis, grafana, +4
```

Changes that render identically are dropped, in both outputs. Docker publishes
a port on both address families, so one container starting produces two
listeners by identity and one sentence by display — one port opening is one
event. That is not the grouping rule: grouping collapses *different* changes
into a summary and is human-only, while an exact duplicate carries nothing for
anything reading the output.

`--json` never groups and never truncates. A person needs the section to stay
readable; anything reading the output needs all of it, and quietly handing a
shortened list to an agent is how an agent becomes confidently wrong.

## Snapshot size

Tracking processes made snapshots larger, and the number is worth knowing
before turning `--keep` up: on a desktop macOS with 639 distinct process
identities a snapshot is about 50 KB, against 2 KB before. A Linux server
running a handful of services is well under that. At the default `--keep 30`
that is roughly 1.5 MB of history in the worst case measured.

## What to do about it

`Suggested Actions` names the thing and the command, and is built from the same
changes rather than from counts:

```
→ Verify :8080/tcp should be answering from gitea.
→ Check why postgres is not running: homebutler docker logs postgres
```

A count could not say which port or which container, and a port that changed
hands without changing the count produced no action at all.

## Changes homebutler made itself

A container change that an action in `homebutler actions` made carries it, as
`(by homebutler: docker_restart via cli)` in the terminal and as `origin` in
`--json`. The name matching is not enough: the action has to have succeeded
between the two snapshots, be one that causes that kind of change, and have been
running at the time docker says the container started, stopped or was created.
A restart also has to have found it not running, or something else had already
brought it back, and an uninstall or purge has to have found that very
container there. When two could have done it, neither is named.

No origin means no recorded action is known to have made the change. It does
not mean a person did.

## The window

The header names the snapshot being compared against:

```
🏠 Homebutler Report — homelab
   2026-09-03T11:52:20Z  ·  compared with 2026-09-02T09:14:03Z
```

"What changed" means since that snapshot, not since any fixed interval. Running
`report` hourly and running it once a month produce the same kinds of line about
very different spans, and the header is what tells them apart.

## When a collector does not answer

Docker being down does not make every container disappear, and it does not
make the machine empty. A section whose collector did not answer is reported
as `skipped` rather than compared, and the status lines say so too instead of
printing the count that was never taken:

```
── Notable Changes ───────────────────────────────────────────
   skipped  containers  not compared — Docker did not answer

── Current Status ────────────────────────────────────────────
   Containers    not collected — Docker did not answer
```

`--json` carries the same thing as a typed field. **Check
`failed_collectors` before trusting a count**, because `running_count` is
`0` when nothing was counted just as it is when nothing is running:

```json
{
  "failed_collectors": ["docker"],
  "running_count": 0,
  "stopped_count": 0,
  "warnings": ["docker: docker daemon is not running: Cannot connect to the Docker daemon at unix:///nonexistent. Is the docker daemon running?"]
}
```

The collector names are `docker`, `ports` and `processes`. `warnings` says the
same thing as a sentence for a person to read; `failed_collectors` is the field
to branch on.

## What needs attention

`Needs Attention` answers a different question from `Notable Changes`: not what
moved, but what is worth doing something about. Two kinds of entry land there.

**Thresholds on the current reading** — memory or a disk above 85%, containers
stopped right now. These fire whether or not anything changed.

**Consequences of what changed**, which no threshold can see:

- a port that is reachable from every interface now and was not before. The
  move from `127.0.0.1:8080` to `0.0.0.0:8080` is a departure and an arrival in
  the section below, with nothing correlating them
- a container that was recreated or took a new image and is not running — a
  deploy that did not come back
- a container that was running at the last report and is not now, by name

A public port whose answering process changed lands here too — the same number
of public ports, a different service behind one of them.

When more containers stopped than a person will read one at a time, the entry
collapses: `12 containers stopped since the last report: api, redis, web, +9`.
A reboot stops everything at once, and the section someone reads first must not
become the longest one on the page.

These are computed from the snapshots, never from the rendered change lines.
The detail column is prose that is free to change between releases, so nothing
that decides what matters may depend on its wording.

## Order

`Needs Attention`, then `Notable Changes`, then `Current Status`, then
`Suggested Actions`. Current status is context for the changes above it rather
than the headline — it is the reading every other tool already shows.
