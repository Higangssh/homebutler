# Backup & Restore

Back up all your Docker service volumes, compose files, and environment
variables in one command — and then prove the result comes back.

## Quick Start

```bash
homebutler backup                          # backup everything
homebutler backup --service jellyfin       # backup a specific service
homebutler backup --to /mnt/nas/backups/   # custom destination
homebutler backup list                     # list existing backups
homebutler backup drill uptime-kuma        # boot the backup and check it answers
```

**Restore from a backup:**

```bash
homebutler restore ./backup_2026-03-11_1830.tar.gz                    # restore all
homebutler restore ./backup_2026-03-11_1830.tar.gz --service postgres  # restore one service
```

## How It Works

When you run `homebutler backup`, here's what happens step by step:

### Step 1: Discover Docker services

```
docker compose ls --all
```

homebutler finds all Docker Compose projects, stopped ones included, and their compose file locations. A stopped service has data like any other, so it is in the archive too. Containers left by `docker compose run` are not: they are copies of a service made for one command.

### Step 2: Inspect container mounts

```
docker inspect <container> --format '{{json .Mounts}}'
```

For each container, homebutler identifies all attached volumes — both **named volumes** (managed by Docker) and **bind mounts** (host directories).

### Step 3: Back up volumes

**Named volumes** can't be accessed directly from the host. homebutler uses the [official Docker pattern](https://docs.docker.com/engine/storage/volumes/#back-up-restore-or-migrate-data-volumes) — spinning up a temporary Alpine container that mounts the volume read-only and creates a tar archive:

```
docker run --rm \
  -v my_volume:/source:ro \
  -v /backup/path:/backup \
  alpine tar czf /backup/my_volume.tar.gz -C /source .
```

While an app is paused for the copy, it is `tar cf`, and homebutler compresses the
result once the app goes on.

The temporary container is removed immediately after (`--rm`), and ends by itself when homebutler is killed. The volume is mounted read-only (`:ro`), so **your data is never modified**.

**Bind mounts** are backed up directly from the host filesystem using `tar`. A bind mount of a single file, such as `./config.yml:/config.yml`, is archived as that file and restored as that file.

Some apps keep files in there that only a user of their own can read: `gitea`,
`pi-hole`, `portainer` and `nginx-proxy-manager` do. When homebutler does not run
as root and cannot read all of a bind mount, a temporary Alpine container reads it,
read-only, as it does a volume, and the files keep their owners and modes in the
archive. That takes no right you did not have: who may use Docker can mount any
folder of the machine into a container. The archive is yours and has mode `0600`, so
you can then read in it what you cannot read on disk. `sudo homebutler backup --to
<folder>` reads the files itself, and is what the error says to run when a container
cannot read them, as with a Docker on another machine or in a virtual one. A folder
that holds the backup folder or all of Docker's own data, such as `/` in a monitoring
container, is not read this way; leave it out with `--exclude`.

A mount that several containers share is copied once.

The containers that can write to the data are paused meanwhile; see
[Apps stand still while they are copied](#apps-stand-still-while-they-are-copied).

#### What is left out, and said

Some mounts cannot be in an archive. They are printed under `Not in the archive`,
listed under `left_out` in `--json` and in the manifest, each with a reason, and
the rest of the backup goes on:

- **Sockets, named pipes and devices**, such as `/var/run/docker.sock`. They hold no data.
- **A folder a stopped service no longer has**, or that you may not read, or a
  volume Docker can no longer mount. Projects whose folders were deleted long ago
  are still in `docker compose ls --all`, and one of them must not cost every
  other app its backup. `docker compose -p <project> down` removes the old
  containers, and with them the line. For a *running* service the same thing is
  an error and stops the backup.
- **A compose file that is not on this host.** Portainer keeps the files of its
  stacks inside its own container, for example. The data is still archived.
- **What an earlier restore put at the top of a mount**: the data it replaced, in
  `.homebutler-before-restore-<time>`, or its unfinished work, in
  `.homebutler-restore-<id>`. The rest of the mount is archived.

Inside a folder or a volume that is archived:

- **Sockets** are left out, and nothing says so. An app makes its socket again when
  it starts.
- **Named pipes** are archived, and `restore` and `backup drill` make them again. On a
  disk that cannot hold one, such as FAT, `restore` leaves it out and a warning
  names it. A pipe in a bind mount that has two names (a hard link) comes back as
  two pipes where the backup was made with GNU tar, as on most Linux systems: that
  is how it stores one.
- **Devices** are archived too, but `restore` refuses a bind mount with one in it,
  before it changes anything. Remove the device, or leave the folder out with
  `--exclude`, and back up again. In a volume `restore` makes the device again, and
  only a drill refuses it. The backup names both in a warning.

#### Leaving a bind mount out

A bind mount can be the wrong size to archive. A media server mounts a library
directory, and that directory is terabytes of files that are not what a backup
of the service is for:

```bash
homebutler backup --service jellyfin --exclude /mnt/media
homebutler backup --exclude /mnt/media --exclude /srv/downloads
```

An exclusion covers the path and anything mounted under it, on path boundaries
— `/mnt/media` covers `/mnt/media/movies` and does not cover `/mnt/media-backup`.
It applies to bind mounts only: a named volume is Docker's own directory and
has no host path to match.

**What was excluded is written into the archive**, not only printed at the
time. The manifest carries the paths, and the mount stays in its service's
entry marked `"excluded": true` — because somebody restoring months later has
to be able to tell *this service had a media directory and it is not in here*
from *this service had no media directory*, and a mount simply left out of the
manifest says the second.

A path that matched nothing is reported. A misspelled `--exclude` archives the
terabytes it was meant to avoid, and without the warning the archive's size is
the only place that shows.

### Step 4: Copy compose files

The `docker-compose.yml` and `.env` files are copied into the archive, in a folder per project. You need them to set a service up on a new host; `restore` does not put them back. Archives from 1.14.1 and earlier have one `compose/` folder for every project, so of two files with the same name only the last is in there.

### Step 5: Generate manifest

A `manifest.json` is created with full metadata:

```json
{
  "version": "1",
  "created_at": "2026-03-11T18:30:00+09:00",
  "services": [
    {
      "name": "postgres",
      "container": "a1b2c3d4...",
      "image": "postgres:16",
      "image_digest": "postgres@sha256:...",
      "image_id": "sha256:...",
      "mounts": [
        {
          "type": "volume",
          "name": "postgres_data",
          "source": "/var/lib/docker/volumes/postgres_data/_data",
          "destination": "/var/lib/postgresql/data"
        }
      ]
    }
  ]
}
```

`type` is `volume`, `bind`, or `file` for a bind mount of a single file. A
service that was stopped has `"stopped": true`, a mount that was copied while
containers could write to it, or something else did, has `"live": true`, a mount that was left out has the
reason under `left_out`, and a mount whose file under `volumes/` is not the one
its name gives, because two mounts came down to the same file name, has it under
`payload`. `image_digest` and `image_id` say which build of the image wrote the data,
and `backup drill` runs that one. An image built on this machine has no digest.

### Step 6: Create archive

Everything is bundled into a single `.tar.gz`:

```
backup_2026-03-11_1830.tar.gz
├── manifest.json
├── compose/
│   ├── jellyfin/
│   │   ├── docker-compose.yml
│   │   └── .env
│   └── postgres/
│       └── docker-compose.yml
└── volumes/
    ├── postgres_data.tar.gz
    └── jellyfin_config.tar.gz
```

### An archive is whole, or it is not there

While a backup runs, its files are called
`backup_<stamp>.homebutler-work/` and
`backup_<stamp>.tar.gz.homebutler-partial`. The archive is renamed to its
`.tar.gz` name only when it is finished and on the disk, so anything that looks
for `*.tar.gz` never sees half of one.

A backup that fails, that runs out of disk or that is stopped, with Ctrl-C or by
its terminal or SSH session closing, removes both. One that is killed cannot, so
the next backup into the same folder does. Nothing else in the folder is touched.
To have a backup carry on after you log out, start it with `nohup`.

**Archives from 1.14.1 and earlier** were written straight to their final name,
so an interrupted backup may have left a broken one that looks like the newest.
Each archive's first and last bytes tell: `backup list` marks it `incomplete`,
`doctor` names it, `backup drill` uses the newest whole archive instead, and
retention does not count it, so a good archive is not deleted for a broken one.

That check is not certain. About one cut archive in 512 happens to end like a
whole one, and is then listed, drilled and counted as one. Before retention
deletes anything it reads an archive to its end if the interrupted backup's work
folder is still beside it, which settles it; without that folder it has nothing to
go by. `gzip -t <archive>` tells you for certain. New archives record their own
length and are not in doubt, unless the backup folder is a mount that can only
write a file from front to back, such as `rclone mount` without a write cache.
Those are judged like the older ones.

That work folder is `backup_<stamp>/`. An archive you unpacked yourself looks the
same, so homebutler only tells you about it. It is safe to delete if you did not
put it there.

Older versions cannot restore everything a new archive holds: they refuse a
single-file mount as `unknown mount type "file"`, fail a drill of a service that
has one, and find no data for a mount that has a `payload`.

## Drill: proving the backup comes back

A backup you have never restored is a folder. `backup drill` is the command
that turns it into a backup: it takes an archive and boots the app from it, on
a network and a port of its own, and requires the app to answer over HTTP
before it will say the archive is good.

```bash
homebutler backup drill uptime-kuma        # the latest archive
homebutler backup drill --all              # every app the archive holds
homebutler backup drill --archive ./old.tar.gz uptime-kuma
homebutler backup drill uptime-kuma --json
```

```
🔍 Backup Drill — uptime-kuma

  📦 Backup: /Users/you/.homebutler/backups/backup_2026-04-04_1711.tar.gz
  📏 Size: 18.6 MB
  🐳 Image: louislam/uptime-kuma@sha256:...
  🔐 Integrity: ✅ tar valid (8 files)

  🚀 Boot: ✅ container started in 0s
  🌐 Health: ✅ HTTP 200 on port 60405
  ⏱️  Total: 2s

  ✅ DRILL PASSED
```

### What it actually does

1. Picks the latest archive in the backup directory, or the one `--archive` names
2. Checks the archive is readable as a `tar` and counts what is inside
3. Creates a Docker network and picks a free port, both used by this drill only
4. Unpacks the app's volumes into a temporary folder
5. Has SQLite check every SQLite database in there. A damaged one fails the drill
6. Starts the app on that data, from the image the backup was taken from. The
   port is published on `127.0.0.1` only, since this is your data without the
   proxy or firewall that may be in front of the real app
7. Waits for an HTTP health check to answer
8. Removes the container, the network and the temporary folder

Step 8 runs whether the drill passed, failed or was interrupted with Ctrl-C,
`SIGTERM` or a closed terminal. What a drill leaves in Docker when it is killed
with `kill -9`, the next one on the same backup folder removes, and any drill
removes the copies of the data that earlier ones left in the temporary folder.
1.15.0 and earlier left one per drill of some apps when they ran without root;
those go once they are a day old and no container uses them.

A drill never touches the running copy of the app: it boots a second copy beside
it, on its own port, from the archive's data.

### Which image it runs

The archive records the image each service ran on, with its digest. The drill
uses exactly that one, and pulls it by the digest when it is not here any more.
Where it cannot, because the registry has dropped it or it was built on another
machine, the drill runs what the image's name means today and prints a warning.
It does the same for an archive made by 1.15.0 or earlier, which does not say
which build it was.

### Which apps can be drilled

Every app `homebutler install` offers. `--all` drills those the archive holds
and lists the rest under `Not drilled`, `not_drilled` in `--json`. An app is found by the name of its
service in the compose file, so one you set up yourself counts too when the
service has the same name. What each is asked, and on which port, is in
[the table on the docs site](docs/backups/drill.mdx#apps-with-a-health-check).

An app gets 30 seconds to answer, and three minutes when it sets up or migrates
a database first. A container that exits ends the drill at once.

The drill starts the app's image on the restored data and leaves out the rest
of its compose file, with these exceptions. The first three apps do not work
without theirs:

- `speedtest-tracker` gets the `APP_KEY` from the compose file or the `.env` in
  the archive. When neither has it the drill fails and says so.
- `filebrowser` runs as the `user:` in its compose file, which owns its database.
- `pi-hole` gets `NET_ADMIN`, which its DHCP server needs.
- `mealie`, `speedtest-tracker` and `stirling-pdf` get `PUID` and `PGID`, when the
  compose file has them, so that the unpacked data stays that user's.

`jellyfin` does not start with less than 2 GiB free, and the drill unpacks into
the temporary folder. Where `/tmp` is held in memory and smaller than that, name
another one: `TMPDIR=/var/tmp homebutler backup drill jellyfin`.

### A failed drill exits non-zero

The verdict leaves through the exit code as well as the screen, so the command
is usable from cron or CI without parsing anything:

```
🚀 Boot: ❌ container failed to start
⏱️  Total: 0s

❌ DRILL FAILED
boot failed: docker run failed: exit status 125
💡 Run: homebutler backup --service vaultwarden
error: vaultwarden did not come back from the backup
```

```bash
homebutler backup drill --all || notify-send "a backup did not come back"
```

With `--all`, any single app failing makes the run fail — `--all` is not a
vote. `--json` still prints the full result to stdout, so the exit code and the
report are both available:

```json
{
  "app": "uptime-kuma",
  "archive": "/Users/you/.homebutler/backups/backup_2026-04-04_1711.tar.gz",
  "size": "18.6 MB",
  "file_count": 8,
  "integrity": true,
  "booted": true,
  "boot_seconds": 0,
  "health_status": 200,
  "health_port": "60405",
  "passed": true,
  "image": "louislam/uptime-kuma@sha256:...",
  "total_seconds": 2
}
```

### What a drill does not prove

It proves the archive unpacks, its SQLite databases are sound, and the app starts
on that data and answers a health check. It does not read your data back: an app
that boots with an empty database answers its health check too.

The SQLite check is `PRAGMA integrity_check`, run in a helper container without a
network, on every file that begins as an SQLite database does. The program for it
is Alpine's, and is fetched once per drill, by a container that does not see the
data. Offline, the drill goes on without the check and prints a warning. So it
does for a database with functions only its app has, as Plex's, and for a damaged
file that is not named as one in use, such as `db.sqlite3.old`. Databases of
other kinds, PostgreSQL and MariaDB among them, are not checked.

Treat a passing drill as "this archive
is not corrupt and this app runs on it", which is the part that silently stops
being true, and not as "every row is there".

### The drill leaves a record, and `doctor` reads it

Each drill writes a small record — the app, the archive, the verdict, and when
— into `.drills/` beside the backups, one per app for `--all`, capped at the most recent 50 the way
`watch` caps incidents. `backup drill --json` carries the same timestamp as
`drilled_at`.

`doctor` asks two questions of it, both as warnings rather than failures,
because never having drilled is where every install starts:

- **No backup has ever been drilled.** Archives exist and none has been
  restored to see whether it comes back.
- **The newest backup has never been drilled.** There is a drill, and it is
  older than the newest archive — so what passed is not what you would restore
  from. This is the sharper of the two.

A failed drill is recorded too, and `doctor` says so: the archive you would
have restored from is the one that did not come back.

## Restore

When you run `homebutler restore ./backup.tar.gz`:

1. Extracts the archive to a temp directory and reads `manifest.json`
2. Unpacks every selected mount next to the data it will replace, and reads each
   one to its checksum. The apps keep running, and nothing they use has changed
3. Stops the running containers that use that data, whichever Compose project
   they belong to, and the ones attached to them with `network_mode: service:`
4. Swaps every mount, setting the old data aside
5. Starts the containers it stopped, and prints where the old data is

A mount that was restored holds what the archive holds and nothing else: a
`-wal` file or a table written after the backup does not stay beside the restored
database. The one thing left out is what an earlier restore had put in the folder,
when a version before this one backed it up with that still there; a warning names
it. The folder itself gets the owner and mode it had when it was backed up.
Without root, the files get back a group you are in and folders their setgid and
sticky bits; for the rest, a warning says to restore again with `sudo`. There is no
warning for files that were root's: without root they become yours, which an app
that runs as root in its container can still read. To give them back to root, as with
an archive that a container had to read for you, run `sudo homebutler restore`. A
mount of a single file is replaced the same way, under stopped containers.

A mount the archive does not hold is left as it is, and is not counted under
`Volumes`. A warning names it when the archive says why it is missing, unless it is
a socket, a pipe or a device. Archives from 1.14.1 and earlier do not say.

The compose files are in the archive under `compose/<project>/` and `restore`
leaves them there. Take one out by hand when it holds something the data is no
use without: on a new machine, put `speedtest-tracker`'s in
`~/.homebutler/apps/speedtest-tracker/` before `homebutler install
speedtest-tracker`, which then keeps the `APP_KEY` in it. Without it `install`
makes a new key, and what was encrypted with the old one cannot be read.

Use `--service <name>` to restore only a specific service.

### If it fails or is interrupted

A damaged archive or a full disk is found in step 2, so everything stays as it
was. A mount that fails in step 4 takes the others back with it. Ctrl-C,
`SIGTERM` and a closed terminal undo the step, start the containers again and
exit non-zero.

The same happens when something else starts one of the containers during step 4:
cron, a systemd unit, a person. It would go on writing to the old folder, so the
swap is taken back and the error names the container. homebutler's own alert rules
wait for a restore, whichever user it runs as. Those of 1.16.0 and earlier wait only
for one that runs as the same user: a `watch` service running as root next to a
restore run as you does not know of the restore, and a rule of its with
`action: restart` is a usual cause. Upgrade it, or stop it for the restore. A container started with `--rm` that is gone again
by the end of the swap is not seen.

`kill -9` or a power cut from step 3 on leaves the containers stopped, and some
mounts may be swapped and others not. Run the same restore again: it cleans up,
restores every mount and starts the containers the first run had stopped. The
data from before the first run is still there, listed under **Kept by earlier
restores**. An alert rule with `action: restart` does not start those containers
before that; it says to run the restore again. So does `doctor`, with the
containers, the archive and the whole command, until that restore has run. It
reads this from `.homebutler-restore.json` in the backup folder, so it does not
know of a restore from an archive kept elsewhere. If you put things right by hand,
delete that file. A backup into that folder warns that the data may be half
replaced, and so does one into any other folder when it finds a volume, or a
folder that is replaced from the inside, that the restore had begun to swap.

A backup and a restore of the same volume do not mix, whatever folders the
archives are in. A backup that meets a restore at work fails and says so, and a
restore does not start on a volume that a backup is reading, or on a volume,
folder or file that another restore is replacing, until that one has finished.
The same goes for a folder around the one being replaced. homebutler knows a running
restore by a lock file in `/tmp`, `homebutler-restore-<id>.lock`. One that has
another `/tmp`, in a container or a systemd unit with `PrivateTmp=yes`, is not
seen that way. Two that overlap then can fail with an error from `tar` or `rm`
instead, so run one at a time there.

### What was replaced is kept

| Mount | Where the old data goes |
| --- | --- |
| Named volume | A new volume, `<volume>.before-restore-<time>-<id>` |
| Bind mount, of a folder or a single file | Beside it, `<path>.before-restore-<time>` |
| Bind mount that cannot be renamed, such as a mount point | A folder inside it, `.homebutler-before-restore-<time>` |

homebutler never deletes these; the output has the command for each. The app sees
the third kind until you delete it. A backup leaves it out.

This takes room. Step 2 needs space for the restored data beside the live data,
and a named volume needs it once more for the copy of its old data. That copy is
made while the containers are stopped, so a big volume means a longer stop. It is
an ordinary volume, so it lands on the disk with Docker's data folder, even when
the volume itself is on another disk or on NFS, and a sparse file takes its full
size there.

When there is no room for it, or no need, `--no-keep` skips the copy and deletes
the old data once every mount is in place:

```bash
homebutler restore ./backup.tar.gz --no-keep
```

A restore that fails still puts the old data back. When a container that may be
using the old data could not be stopped, or Docker could not be asked, nothing is
deleted: the data is kept, a volume's in `.homebutler-before-restore-<time>`
inside it, and named. After a
`kill -9` in the middle of the swap, though, running it again may delete old data
that is nowhere else.

### When it refuses to start

Restore stops before anything changes when it could not make the swap or put the
containers back afterwards: a container using the data is paused, was started
with `--rm` or belongs to a swarm service, or one attached to it is; another
filesystem is mounted inside the target; the archive lies inside the target; a
single file is a mount point itself, as inside a container, or something else has
its name now; or the target has files of another user and homebutler is not
running as root. The last one prints the `sudo` command to run.

Containers that only read a folder above the target, as monitoring agents that
mount `/` do, are left running.

### Bind mounts are refused unless you name the path

`manifest.json` lives inside the archive, so every path it declares is chosen
by whoever built that archive. For a backup you created yourself that is the
path you expect; for a backup someone sent you it is whatever they decided.

Restore therefore treats manifest paths as a request, not an instruction. Named
volumes must look like volume names, and a bind mount is only restored to a
path you passed on the command line:

```bash
homebutler restore ./backup.tar.gz                       # bind mounts refused, and listed
homebutler restore ./backup.tar.gz --allow-bind /srv/app # restores under /srv/app only
```

Member names inside the archive get the same treatment. A member that is an
absolute path, that climbs out with `..`, or that is written through a symlink
an earlier member of the same archive planted, fails the restore rather than
being skipped. `tar` declines most of those on its own; homebutler no longer
depends on it doing so.

The bind target is checked after symlinks are resolved, and checked again just
before the swap. An archive can also declare one bind mount inside another, and
plant a symlink in the outer one where the inner one should go. homebutler looks
for that in the unpacked copy and refuses the inner mount.

One kind of path needs no flag: the data folder of an app `homebutler install`
put on this machine, such as `~/.homebutler/apps/vaultwarden/data`. homebutler
chose that path itself, and reads it from its own record and the app's
`docker-compose.yml`, never from the archive. Only that exact folder is
permitted: not the app's folder above it, which holds `docker-compose.yml`, and
not another app's. Under `sudo` the record is root's, so name the path there.

Refusals are printed, and appear in `--json` under `refused`. The first line and
the `status` field say how much came back: `complete`, `partial` or `none`. A
restore that was refused everything exits non-zero.

From 1.20.0 the output ends with one command that restores the refused folders as
well, `finish_command` in `--json` and over MCP. A path that is no app's folder is
named apart and is not in it: the system's own folders, a whole home folder, a
hidden one such as `~/.ssh`, or the `Library` of a Mac's home. Where a link is on
the way, the output shows where it leads, and the command allows that place.

Over MCP and in the dashboard there is no way to name an allowed path, so only
the data folders of installed apps are restored there. Other bind mounts are
refused.

## Configuration

Set a custom backup directory in your `homebutler.yml`:

```yaml
backup:
  dir: /mnt/nas/backups/homebutler
  retention:
    max_archives: 7      # keep the 7 newest
    max_bytes: 20GB      # and no more than 20GB in total
  pause: true            # false copies the data while the apps write to it
```

Default location: `~/.homebutler/backups/`

`backup_dir:` at the top level is the older spelling and still works. A file
carrying both gets `backup.dir`.

### Nothing is deleted unless you ask

Both retention limits are off by default, which is the opposite of every other
store homebutler keeps. Incidents and snapshots are bounded out of the box
because a pruned incident costs some history. A pruned backup can be the only
remaining copy of data that no longer exists anywhere else, and that is not a
default anyone chose.

So retention is opt-in, and two things follow from that:

- Pruning runs after a backup is written, never before and never after a failed
  one, and it names each archive it removed. Deleting a backup is not a detail.
- The newest archive is never removed, whatever the limits say — including when
  it exceeds `max_bytes` on its own. A limit that empties the directory has
  misunderstood what it was asked to bound.
- The limits count archives that are whole. One that was cut short is reported and
  left in place until a whole archive newer than it is removed, so the folder can
  hold more than the limits say by the size of it.

Because the default never deletes, `homebutler doctor` says when the directory
has grown large and has no limit on it. That warning is how the safe default
stays safe.

## Scheduled Backups

Combine with cron for automated backups:

```bash
# Every day at 3 AM
0 3 * * * /usr/local/bin/homebutler backup
```

Use the path `command -v homebutler` prints: cron starts commands with a short
`PATH`.

A backup on a schedule and nothing checking it is the arrangement that fails
quietly, so drill on a schedule too. A failed drill exits non-zero, which is
what makes the `||` below fire:

```bash
# Back up at 3, then prove it comes back
0 3 * * * /usr/local/bin/homebutler backup && /usr/local/bin/homebutler backup drill --all || echo "homebutler: backup or drill failed"
```

Replace the `echo` with a command that reaches you, such as `mail` or a `curl`
to a webhook. Not `homebutler notify test`: it sends a fixed test message that
says nothing about a backup.

That line says nothing when cron itself did not run. With `backup.alert_after: 26h` in
the config, a running `homebutler watch` tells your notification channels when the
newest backup is older than that, and when a backup or a drill failed. See
[Scheduled backups](docs/backups/scheduled.mdx#what-you-are-told).

To back up to another disk, set `backup.dir` in the config rather than passing
`--to`. The drill reads the newest archive in the configured folder, so one
written with `--to` is never drilled.

## JSON Output

```bash
homebutler backup --json
```

```json
{
  "archive": "/home/user/.homebutler/backups/backup_2026-03-11_1830.tar.gz",
  "services": ["postgres", "jellyfin", "pihole"],
  "volumes": 5,
  "size": "2.5 GB",
  "paused": [{"container": "postgres", "seconds": 4.1}]
}
```

`paused` lists the containers that stood still while their data was copied, and
for how long.

`left_out` is there when something is not in the archive that `--exclude` did not
ask for: a list of `project`, `service`, `type`, `target` and `reason`.
`leftover_folders` names work folders an interrupted backup of 1.14.1 or earlier
left. `warnings` is there when the data itself may not be sound: a restore was cut
off and left one of these services stopped, or a mount half replaced, or a
container could not be paused while its data was copied, or something that was not
paused changed files meanwhile.

## ⚠️ Important Notes

### Apps stand still while they are copied

A database that is written to while its files are copied is archived damaged:
some of its files, or some parts of one file, are older than others. That is
PostgreSQL, MySQL and MongoDB, and also the SQLite file inside many apps, such as
Vaultwarden, Uptime Kuma and Gitea. So `backup` pauses the containers that can
write to a project's data (`docker pause`), copies it, and resumes them. All of a
project's writers stand still until the last of these mounts is copied, because the
rows of a database and the uploaded files they name belong together. A container
that writes to the same data from another project, or from none, is paused with
them, and two projects that write to each other's data are copied as one.
Containers that keep no data, or only read it, run on.

A paused copy is what a power cut would leave: a database recovers from that. A
dump made with the database's own tool stays the most reliable:

```bash
docker exec postgres pg_dump -U myuser mydb > dump.sql
```

**A paused app does not answer**, and requests wait until it goes on. So nothing
but copying is done in the pause: the data goes uncompressed into the backup's work
folder, the app goes on, and then it is compressed. That took about one second for
each GB on the two-core arm64 virtual machine with an SSD this was measured on, and
takes as long as the disk needs on a slower one. The output says how long each
container stood still.

**An app is paused for a minute at most, and what would take longer is copied while
it runs.** Before it pauses anything, `backup` measures the data and, when there is
enough of it to matter, copies a little of it to see how fast that goes. Then, for
each project:

1. The mounts that fit into the minute are copied in the pause, those with a
   database in them first (by the names of the files, such as `PG_VERSION`,
   `ibdata1`, `*.db` and `*.sqlite3`), then the smallest.
2. The app goes on, and the mounts that did not fit are copied. The files that a
   database's rows name are then there, since they are copied after it.

A mount copied while the app runs is not of one moment: a file that was written to
meanwhile, a database above all, may be damaged in the archive. `backup` names every
such mount in a warning, with the reason, and in `warnings` in `--json`. The
manifest marks it with `"live": true`, and a drill says it again. The same goes when
the copy turns out to be slower than expected: the app goes on when the minute is
up, and the copy is finished while it runs. And it goes when `tar` finds that
something outside those containers, such as a sync program on the host, changed or
deleted files while it read them.

Choose the limit with `--max-pause 10m`, or in the config file. `0` means no limit,
so that everything is of one moment however long it takes:

```yaml
backup:
  max_pause: 10m
```

A database in one mount with hundreds of GB of media is where this matters. Give
the media a mount of its own, leave them out with `--exclude`, allow a longer pause,
or make a dump with the database's own tool.

The uncompressed copy needs room in the backup folder: a little over twice the size
of the data that is copied in the pause. With less than that free, the data is
compressed in the pause, as it is read, which took 17 to 20 seconds for each GB on
the same machine. The limit holds then too, and a warning says why the pause was
longer.

What no container can write to is copied while everything runs, so mounting a media
library read-only (`:ro`) in the apps that only read it takes it out of the pause.

`--no-pause` copies the data while the apps go on writing, as 1.15.0 and earlier
did, and so does this in the config file:

```yaml
backup:
  pause: false
```

What cannot be paused is copied while it runs, and named under `warnings`:

- the container homebutler itself runs in, one whose network it uses, and a
  socket proxy that it reaches Docker through. homebutler cannot tell every
  arrangement of proxies, so use `--no-pause` if yours has another one between
- a container Docker refuses to pause, such as a rootless one without cgroup v2
- a container that another backup, into another folder, has paused at that moment

A container you had paused yourself stays paused.

The containers go on when the backup fails, on Ctrl-C, `SIGTERM` and a closed
terminal, when the time is up, and when a copy makes no progress for two minutes. Where Docker does not
answer at that moment, because it is being restarted, homebutler goes on trying for
five minutes, and then exits with an error that has the command. When homebutler is
killed with `kill -9`, a small process it started resumes them two seconds later.
Where that was killed too, as `systemd` does with a whole unit, the next `backup`,
`watch check`, and `watch start` within a minute resume them, and `doctor` names
them with the `docker unpause` command. All of these have to run as the user the
backup ran as.

`watch` and the alert rules take a pause by a backup for neither a crash nor a
stop, whichever user they and the backup run as. While containers are paused,
homebutler runs a small container, `homebutler-hold-<id>`, whose labels name them.
It has no network and none of your data, runs the `alpine` image, and ends with the
backup, also when that is killed. Where Docker does not have that image and cannot
pull it, a backup of bind mounts goes on without, and the watchers of other users
report the pause. One of a named volume needs the image for the copy and fails. An alert rule does not restart a paused container either way: it says to
resume it with `docker unpause`.

1.16.0 does not know that container and does not start one. When either side is
1.16.0, a watcher of another user reports the pause, and a rule of 1.16.0 with
`action: restart` that runs as root restarts a container that a backup of yours has
paused. The backup then says that something else resumed it. Upgrade both.

Docker does not run the health check of a paused container, and calls it
`unhealthy` from the pause until the first check after it, which can be a minute.
A tool that restarts unhealthy containers, such as autoheal, would restart it, and
a proxy that asks Docker, such as Traefik, sends it no requests until then. Use
`--no-pause` where that is worse than a copy that may be damaged.

### Security

- Backup archives are **not encrypted**. They may contain sensitive data (database contents, environment variables with passwords, API keys).
- An archive is readable by its owner only (`0600`). With `sudo` it belongs to the owner of the backup folder. Archives from 1.15.0 and earlier are usually readable by every user on the machine; `chmod 600` them.
- Consider encrypting with `gpg` for offsite storage:

```bash
homebutler backup --to /tmp/
gpg --symmetric /tmp/backup_2026-03-11_1830.tar.gz
```

### What is NOT backed up

- Docker images (they can be re-pulled with `docker compose pull`)
- Container logs
- Docker networks (they are recreated by `docker compose up`)
- System-level configs outside of Docker
