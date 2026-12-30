# Changelog

All notable changes to this project will be documented in this file.

## [1.21.0](https://github.com/Higangssh/homebutler/compare/v1.20.0...v1.21.0) - 2026-12-30

**An alert that could not be sent was gone: when the internet was down as an app died, nobody heard of it, not even later. And a backup job that failed, or no longer ran at all, was visible only to somebody who ran `doctor`. An alert is now kept until its channel takes it, and with one line in the config a backup that fails or stops being made reaches your phone.**

There are no new commands. `backup.alert_after` in the config, such as `26h` for a nightly backup, turns on the messages about backups. The one that keeps alerts and sends them late is `watch start`, so restart a `watch` service after the upgrade.

### ⚠️ Behavior changes

- **An alert that a channel did not take arrives late instead of never.** It is kept in `~/.homebutler/notify/waiting` for 7 days, up to 100 for each channel. What waited for Telegram, Slack, Discord, ntfy or Gotify comes as one message whose title starts with `Late:`. A webhook gets each alert by itself, with the time it happened and one more field, `"late": true` (#541)
- **`doctor` warns about a channel with an alert that has waited for more than 10 minutes**, so `doctor --strict` can exit 1 while a channel is broken (#541)
- A receiver that takes longer than 10 seconds to answer gets the alert a second time, marked late, because homebutler cannot tell whether it arrived (#541)
- `watch start` prints a line for each channel that failed. It said nothing (#541)
- `doctor` has a new `info` line when there are backups and a notification channel and `backup.alert_after` is not set. The exit code is as it was (#542)

### ✨ Features

- `backup.alert_after` is how old the newest good backup may get, such as `26h` or `8d`. A running `watch start` looks once an hour, and tells every notification channel when a backup failed, when the newest one is older than that, when an app did not come back in its last drill, and when all of it is over. That covers a cron entry that never ran, a full disk and a drive that is gone. A problem that stays is said again every 3 days, not every night. Without the key nothing is read, written or sent. See [Scheduled backups](https://docs.homebutler.dev/backups/scheduled#what-you-are-told) (#542)
- With the [Telegram chat](https://docs.homebutler.dev/monitoring/chat) on, every user in `allowed_users` gets an incident late when Telegram could not be reached. Only the one in `notify.telegram.chat_id` had something to fall back on, and that was lost too (#541)

### 🐛 Fixes

- An alert whose first try failed started the cooldown, so the same app dying again within five minutes was silent as well (#541)
- The error for an ntfy, Gotify or webhook address that cannot be used could quote a password from it (#541)
- A user listed twice in `chat.allowed_users` got every alert twice (#541)
- Saving another backup folder in the dashboard says that `watch` has to be restarted, when `backup.alert_after` is set (#542)
- `watch install` with an empty watch list said that it will monitor nothing. Thresholds, rules and backups do not need the list (#542)

## [1.20.0](https://github.com/Higangssh/homebutler/compare/v1.19.0...v1.20.0) - 2026-12-24

**Somebody who follows the README on a new server met answers that were not true: a restore left out the folders most Compose apps keep their data in, `init` said `connected!` to a login that cannot work, a stopped service passed as fine, and a user without the right to use Docker was told that Docker is down. homebutler says what is the case now, and what to do next, and `upgrade` no longer fails on a server where homebutler is running, from the next upgrade on.**

There are no new commands. A restore that had to leave something out ends with the one command that finishes it, and `doctor.accepted_ports` in the config lists the ports you mean to be open.

### ⚠️ Behavior changes

- **Run `homebutler upgrade` twice this time if homebutler runs on your servers.** The version you have does the first run, and on a server with a `watch` service it still fails with `Text file busy`. By then this machine has 1.20.0, and the second run gets through. After `brew upgrade homebutler` one run is enough (#536)
- **`doctor --strict` exits 1 when the watch service is installed and not running.** That was a pass. A service that cannot be asked about, as from cron, is `info`, and so is an installed dashboard that does not run (#537)
- **Notifications start with the name of the machine**, the `local: true` server's or the hostname. ntfy and Gotify titles read `homebutler on homelab: ...` instead of `homebutler: ...`, so a filter on the old title needs a change (#537)
- **A critical threshold, a stopped container and a restart loop reach ntfy and Gotify at high priority**, as `notify test` did, and can get through quiet hours (#537)
- **`public_port_count` in the JSON of `report` can drop.** A port that listens on IPv4 and IPv6 counts once. No port was closed (#537)
- **The first `report` after the upgrade can say `gone homebutler` once.** The `homebutler mcp` process an agent runs is left out of reports from now on (#537)
- **`docker_logs` over MCP answers with at most 64 KB of log text**, the newest whole lines, and sets `truncated` and `note` when it left some out. The command line prints everything, as before (#537)
- `notify test` and `notify_test` fail when the only channel lacks a required key. They ended as if the message had been sent (#537)
- Channels other than the webhook show the reason of a crash without `category=... reason=...`. The webhook's `details` are as they were (#537)
- **Commands on a server run through `sh` there**, whatever the login shell of the SSH user is. An SSH key whose forced command compares the exact text it is sent has to expect `sh -c '...'` (#536)
- A command that failed on a server says what homebutler said there, without `remote command failed` around it. A script that looks for those words finds them only when the server gave no error line of its own (#536)
- `homebutler alerts --watch --server <name>` is refused. It never showed anything, and Ctrl+C left the watch running on the server (#536)
- **`homebutler init` takes Enter at `Add a remote server?` for no**, where it meant yes. A script that pipes an empty answer there has to send `y`. Right after you choose to add servers to an existing config, Enter still means yes once. When its input ends at a server's name, host or password, `init` exits `1` and saves nothing. A question with a default takes it, as before (#536)
- `homebutler init` reads and writes the config that `--config` or `$HOMEBUTLER_CONFIG` names. It changed the default one (#536)
- **The install script and the npm package install nothing when the download does not match the release's `checksums.txt`**, or cannot be checked. Neither looked (#536, #538)
- The text output of `restore` lists what was refused at the end. Exit codes and `status` are as they were (#538)
- `homebutler actions` shows a restore that was refused a part of the archive as `ok (partial)`. In `--json` and `actions_history`, `result` stays `ok` with `partial: true` beside it (#538)
- **On a Mac, `homebutler update` takes longer over the copy of the data it goes back to**, and the copy takes as much space as the data. See the fix below (#537)

### ✨ Features

- `homebutler restore` ends with what it did not restore and one whole command that restores it too. Folders of the host come back only where you allow it, because their paths come from the archive, and a plain restore left them out with a line in the middle of its output. A path that is no app's folder, such as `/etc`, `~/.ssh` or a Mac's `~/Library`, is named apart and never in that command, also when a link leads to it. `--json`, `backup_restore` over MCP and `POST /api/backup/restore` have it as `finish_command`. `homebutler backup` says beforehand how many folders and files that will be (#538)
- `doctor.accepted_ports` lists TCP ports that are meant to listen on all interfaces, such as `8080/tcp`. `doctor` warns only about the others, and still names what answers on the accepted ones. An entry it cannot read accepts nothing, and `config validate` names it (#537)
- `homebutler init` signs in to each server you add, and says whether the login works and whether homebutler is there. A failure gives the reason and lets you correct the entry, keep it or leave it out. The SSH password is not shown while you type (#536)
- `upgrade` and `deploy` end with what still runs the old version: the restart command of each service on this machine, and the names of the servers where homebutler was replaced (#536)
- `watch installed` and `serve installed` say whether the service runs, and `--json` gains `running`, which is `null` when that could not be asked (#537)
- `watch add`, `watch start` and `doctor` say when no container has the name of a Docker target. The target is still added (#537)
- The webhook gains a `host` field (#537)

### 🐛 Fixes

- `upgrade` and `deploy` failed with `Text file busy` on every server where homebutler was running, which is every server with `watch install`. The new binary is put beside the old one and renamed over it, and a failed upgrade leaves the old one in place (#536)
- On a Mac, the copy of an app's data that `homebutler update` goes back to could hold a piece of another file, in a place where the original reads as zeros. It was a clone made by the filesystem, and it was wrong now and then for a file that had just been written. The data itself was not touched, and Linux never cloned. What sets it off is not known, so the copy is read and written now (#537)
- Any failed command on a server told you to install homebutler there again, with a command that does not exist. The hint appears only when there is no homebutler to run, and it works (#536)
- With fish as login shell on a server, `docker` was said to be missing there. With tcsh, only `deploy` worked (#536)
- `upgrade` called a server up to date by the homebutler in `/usr/local/bin` when commands there run a second one, in `~/.local/bin`, and never replaced that one (#539)
- `init` took a second server of the same name, and the config it saved was not valid. It asks for another name (#539)
- `init` asked for a server name for ever when you pressed Enter or its input ended. It also dropped comments, `alerts.rules` and keys it does not know from a config it added servers to (#536)
- A user outside the `docker` group was told that the daemon is not running, and `install` told them to start one that was up. A failed `docker logs` gives Docker's reason instead of `exit status 1` (#537)
- `doctor` answered a missing notification channel with `notify test`, which could only fail. It names the file and the keys to write (#537)
- `update --check` said `Nothing newer was found` for an app whose tag names an old version. It says that only the tag in use was compared (#538)
- `update --check` without a name marked a project with ❔ and did not say what is not known about it (#538)
- `backup drill --all` said `1/1 passed` when it had left two apps out. It counts them on that line (#538)
- `restore --service` and `backup drill` with a wrong name list the right ones, and `backup list` says where the backups made with `--project` are (#538)
- `report` says that its changes are not shown again, and that `--no-save` looks without saving (#538)
- `backup` says that Docker can call a paused app unhealthy until its next health check, and `config validate` shows how many backups are kept (#538)
- `watch install` and `serve install` said on Linux that they survive a logout. They do once `loginctl enable-linger $USER` was run (#537)

### 📖 Documentation

- The README is a third as long, and says after Quick Start what homebutler needs, what it sends, which ports it opens, what it writes and how to remove it. The reference parts are on [docs.homebutler.dev](https://docs.homebutler.dev) (#535)
- The MCP configs on the pages can only look (`--max-risk read`). The default of `homebutler mcp` has not changed: without the flag it offers every tool (#535)
- The npm page told people to run `homebutler-mcp`, which stopped at 0.7.3. The package is `homebutler` (#535)

## [1.19.0](https://github.com/Higangssh/homebutler/compare/v1.18.0...v1.19.0) - 2026-12-24

**An app that lost its data in an update looks like one that did not: the container runs and the page opens. For the Docker Compose apps homebutler does not install or update itself, `homebutler update <project> --check` now says before an update what would be in the way of going back, and `--since-backup` says afterwards whether the app still has the volumes and folders it had.**

The way there and back is three commands around your own `docker compose pull` and `up -d`: `homebutler update <project> --check`, `homebutler backup --project <project>`, and then `homebutler update <project> --check --since-backup`. Neither check changes anything, and it does not matter who did the update. [Update a Compose app you installed yourself](https://docs.homebutler.dev/apps/compose-updates) has the steps, and those for going back.

### ⚠️ Behavior changes

- **`backup` pauses an app that has data in a folder under `/usr/local`**, other than `bin` and `sbin`, for as long as the copy takes and a minute at most, as it does for data anywhere else. Until now it copied that data while the app went on writing to it, without a warning, and a database in it could be damaged in the archive (#529)
- **A backup made with sudo or by root gives a new `projects/<name>` folder to the owner of the backup folder it is in.** The archives in it belong to that owner too, as those in the backup folder already do (#530)

### ✨ Features

- `homebutler update <project> --check` looks at any Docker Compose project before you update it. It says which images are new, what the old ones are called once their tag has moved on, which data to copy first, and what would be in the way of going back: data outside a volume, an image that came from no registry, an edit that is not applied yet, or an app that does not work now. Without a name it looks at every project. Agents get it as `update_check`, a `read` tool (#529)
- `homebutler update <project> --check --since-backup` compares the project with its newest backup from before the update. It says when a service started on another volume or folder than it had, when a volume was deleted and made anew, when a database is inside the container, or when something does not run, and prints the names of the old images and the backup again. Finding nothing is no proof that the app is well, and it says so: a new version that deletes rows leaves no trace outside the data. `update_check` has the same as `since_backup`. It needs a backup made by 1.19.0 or newer (#530)
- `homebutler backup --project <name>`, and `project` of `backup_create`, back up one Compose project. A restore of a backup of everything takes every app back, and `--service db` means the `db` of every project. It goes to `projects/<name>` in the backup folder, retention deletes nothing after it, and what the project only reads of another app is left out (#529)

### 🐛 Fixes

- `doctor` and `docker inspect` no longer count the unnamed volume that MongoDB's image asks for at `/data/configdb` as data that would be lost. Only the config server of a cluster keeps anything there (#530)

## [1.18.0](https://github.com/Higangssh/homebutler/compare/v1.17.0...v1.18.0) - 2026-12-23

**An update that passed its health check could not be taken back, however bad the new version turned out to be, short of doing it by hand with Docker; now `homebutler update <app> --revert` brings back the old version and the data from before the update. A container that keeps its data outside a volume also looked like any other until somebody replaced it and the new one was empty, and `doctor` now names it while the data is still there.**

`homebutler update <app> --revert` changes nothing: it says what would leave the app and prints the command that goes back, `homebutler update <app> --revert <id>`. An update after that leaves the version you went back from alone, and `--retry` brings it all the same. [Go back after an update that worked](https://docs.homebutler.dev/apps/install-apps#go-back-after-an-update-that-worked) says what it needs.

### ⚠️ Behavior changes

- **`doctor --strict` can exit 1 where it exited 0.** A container, running or stopped, that has a database in its own files or data in a volume without a name is a new `warn` finding, `N container(s) keep data outside a named volume or folder`. The daily digest and `/doctor` in the Telegram chat show it too. [Data outside a volume](https://docs.homebutler.dev/apps/docker#data-outside-a-volume) says how to move the data; the finding stays until the old container is removed (#525)
- **`doctor` and `docker inspect` run `docker diff` on the containers they look at**, and `docker cp` on a database file it names, to see whether that is a link. Each has five seconds. Where that is refused, as by a socket proxy that does not allow it, `docker inspect` says so and `doctor` does not: it goes by the volumes alone (#525)
- **An MCP client may name the machine homebutler runs on by its hostname**, as `server`, when the config lists no other server, and so may `/restart` and `/stop` in the Telegram chat. A call that was refused with `server "homelab" not found in config` now runs, a restart or a stop as well. With another server in the config it is refused as before, and the refusal says which names there are (#525)
- **Every message of the Telegram chat is laid out anew.** What reads them by their text has to be changed. An answer a model wrote ends with `Written by` and the model's name (#523)

### ✨ Features

- `homebutler update <app> --revert` goes back from an update that worked, until the next update that brings another image. What the app wrote since the update is not in it any more: it is kept, in a folder the output names. It works when the app is down. It is refused when the copy of the data is gone, when `docker-compose.yml` names other images or other data than at the update, or when another container uses the data. When it is cut off before any data was moved, the next `homebutler update` puts nothing back and the app stays at the new version. An update by 1.16.0 or 1.17.0 can be undone this way too, unless `homebutler update` ran again since and found nothing newer (#526)
- After that, `homebutler update` waits for another release: it exits `3` and says that the newest version is the one you went back from, and `--dry-run` exits `2`. `--retry` updates to it (#526)
- Going back is for a person, and no MCP tool does it. `install_update` says when the operator went back from the newest version and leaves the app alone. `homebutler actions` and `report` know it as `update_revert` (#526)
- `docker inspect` names data that a new container in this one's place would not have, under `At risk`, and `--json` and `docker_inspect` under `data_at_risk`. It finds volumes without a name and databases made in the container. It misses plain files, so an empty list is no promise (#525)
- An MCP client is given a short text for its model when it connects: call `report` first, call a destructive tool only when the user asked for it, and do not go around a refusal with a shell. It is advice and no limit (#524)
- An answer in the Telegram chat begins with what matters and a mark for how it is, then short lines with the names in bold. A model is asked to answer that way too, and its bold text, lists, headings and code are shown as such. They were shown as asterisks and backticks (#523)

### 🐛 Fixes

- Asked in plain words what changed, the model in the Telegram chat could answer that nothing had, with the changes there to be read. `report` was described to it as a call you have to approve, at every `max_risk`, so it left it out and answered from the restarts and alerts on record. It is told now that `report` runs at once, as `/report` does, and saves no snapshot. To save one from the chat, ask for that, and it proposes it. A dry run of `install_update` was described wrongly in the same way (#527)
- An agent was told that nothing starts a container again after `docker_stop`. `docker_restart` does, and its description did not say that it also starts one the operator stopped on purpose (#524)
- The agent skill said that `backup_restore` takes a confirmation argument and fails without it. It has none, and neither have `docker_stop`, `install_purge` and `install_update`: the call is what does it. Update the skill where you have a copy (#524)
- The daily digest in the Telegram chat said `Nothing needs attention` when part of the report could not be checked. It says so, and lists what was not (#523)
- The answer to `server/discover` lacked `ttlMs` and `cacheScope`, which the 2026-07-28 revision of MCP requires (#524)

## [1.17.0](https://github.com/Higangssh/homebutler/compare/v1.16.0...v1.17.0) - 2026-12-23

**An agent with homebutler's tools could restart, stop or purge an app the moment it decided to, and the only limit was to take those tools away; now `homebutler mcp` can ask you on Telegram first, and runs the call only when you press Approve.**

An `mcp.approval` block in the config turns it on, and `homebutler mcp --require-approval` refuses to change anything when no such block was loaded. [Phone approval](https://docs.homebutler.dev/agents/phone-approval) says how to set it up. It covers what goes through `homebutler mcp` and nothing else: an agent with a shell as you, or one that can edit your files, goes around it.

A backup from root's crontab looked like a crash to a watcher that runs as you, and an alert rule could restart the app in the middle of the copy; now every homebutler on the same Docker knows what the others have paused or stopped.

### ⚠️ Behavior changes

- **`mcp` is a key of the config now.** `config validate` warned about it as an unknown key and nothing read it. If you have one, `homebutler mcp` refuses every tool that changes something until the block is right or gone. Without one, nothing asks and nothing changes, but for the next point
- **`homebutler mcp` refuses every tool that changes something when it cannot look at `~/.config/homebutler/config.yaml`**, as in a sandbox that keeps it out of your home folder, and `config validate` calls that an error. It went on with the defaults as if there were no such file, and the owner may have asked for approval in it. Reads work, and so does everything with the config named by `--config` or `$HOMEBUTLER_CONFIG`
- `homebutler init` and `alerts init` keep an `mcp` block when they write the config anew, and stop at a file that may hold one and does not load
- `config validate` and the `config_validate` tool say `a field` with its line, not the name, for an unknown key that is longer than 24 characters or holds something other than letters, digits, `_` and `-`. A token pasted in the place of a key was repeated to the agent
- **With approval on, `report` over MCP never saves a snapshot** when `min_risk` is `write`, the default, as on a server started with `--max-risk read`. Take snapshots with cron or by hand
- **An alert rule with `action: restart` leaves a paused container alone**, whoever paused it, also when it restarts the rule's other containers, and a `docker` rule on `cpu`, `memory` or `disk` leaves alone what a `backup`, `restore` or `update` is at work on as well. It still triggers, and says to resume the container with `docker unpause`. It restarts nothing when Docker does not say whether a container is paused. It ran `docker restart`, which ends a pause that somebody may be copying data in. An app that a killed backup of another user left paused is reported and no longer brought back by such a rule (#515)
- **A `backup` or `restore` that runs as root is refused while the user who installed an app updates it**, and after an update of theirs that was cut off, until `homebutler update` has finished or undone it. The user's `update`, `install`, `uninstall` and `purge` are refused while root's backup or restore works on the app. So a backup in root's crontab, of all apps, can now fail for one of them. A user who is neither that one nor root is not refused, as before (#515)
- `backup`, `restore` and `update` start a small container, `homebutler-hold-<id>`, for as long as they have containers paused or stopped. It runs the `alpine` image, which Docker pulls when it is not there. Offline without that image, one that does not need it for the data goes on after the pull has failed, or a minute at most, and the watchers of other users then do not know of it. A backup or restore of a named volume needs the image for the data and fails without it, as before. Nothing is paused or stopped while they wait for it (#515)

### ✨ Features

- `homebutler mcp` asks one person on Telegram before it runs a `write` tool or a `destructive` one, or only before the `destructive` ones with `min_risk: destructive`. The message shows the tool, every argument and the machine, and Approve runs exactly that call, once. A `destructive` one takes a second press. There are five minutes to answer, and after three questions in a row without an Approve it asks nothing for 15 minutes
- It never runs what it could not ask about. With a mistake in the block, reads work and the rest is refused with the reason. With a bot that Telegram does not know, or no network, every call it would have asked about is refused. A block in `./homebutler.yaml` counts as a mistake, because that file belongs to whatever folder the client was started in, and so does one after a `---` line, which homebutler does not read. A config that is not valid YAML, or that others can read, stops the server as it did before
- An agent is told what became of its call in words and in `_meta`, under `dev.homebutler/approval`: `waiting`, `running`, `approved`, `declined`, `expired`, `busy` or `unavailable`. Clients give up on a tool after about a minute, so a call that is still `waiting` after 45 seconds says to make it again, which does not ask you twice. When the client closes, the question is withdrawn
- `homebutler actions` says `approved on telegram` on an action you approved, `approved_by` says so in `--json`, in `actions_history` and in the `origin` of a change in `report`, and `~/.homebutler/approval/audit.jsonl` keeps every question and how it ended
- `config validate` and `doctor` say when the block has a mistake in it

### 🐛 Fixes

- `watch start`, `alerts --watch` and alert rules reported a container that a backup by another user had paused as down, and a rule with `action: restart` restarted it in the middle of the copy, so a database in the archive could be damaged. A rule on `cpu`, `memory` or `disk` did so to a backup by its own user too, and a backup can itself be what takes one of those over the threshold. They now know what a `backup`, `restore` or `update` of any user on the same Docker has paused or stopped, while that runs, and `report` and `doctor` know a pause. Both sides have to be newer than 1.16.0. When a job is killed, what it left paused or stopped is reported (#515)
- Any user of the machine who could look into `~/.homebutler/apps/` could keep an app's lock file, `.<app>.lock`, locked, also without access to Docker. The app's `update`, `install`, `uninstall` and `purge` were then refused, as root's `backup` would be now. Only the app's user and root can open the file from now on. One that is there already is changed by the next job on the app
- `restore` said to run `docker unpause` on a container that a backup by another user had paused, which would have spoiled that backup. It says to wait for the backup (#515)
- `watch start` and `alerts --watch` now and then said that a helper container of a backup, such as `homebutler-backup-612-d1686f8a-1`, "is created", and `report` listed such a container as new and then as gone. `report`, `doctor` and `inventory` leave the helpers of a `backup`, `restore` and `update` out. `docker list` still has them
- An MCP client that starts with `initialize` and sends a progress token got `invalid request metadata` for every call that carried it. Only a request with some of the metadata of the 2026-07-28 revision, and not all it needs, is refused now

A restart or stop by another user's homebutler is still taken for a crash, and `watch check` still records an update or a restore by another user as a restart.

### 📝 Documentation

- docs.homebutler.dev covers 1.16.0 and 1.17.0, with what to check when upgrading

## [1.16.0](https://github.com/Higangssh/homebutler/compare/v1.15.0...v1.16.0) - 2026-12-23

**Updating a self-hosted app meant pulling the new image and hoping, with no way back once it had changed the data, and a backup archived a database that was being written to damaged, under "Backup complete"; now `homebutler update` puts the old version and its data back when the new one does not work, and the apps stand still while a backup copies their data. A backup drill also passed for apps that were not working, and every app homebutler installs now has a health check that a broken one fails.**

`homebutler update <app>`, with `--dry-run`, `--wait` and `--undo`, and `install_update` over MCP. `backup --no-pause` and `backup.pause: false` leave the apps running, and `backup --max-pause` and `backup.max_pause` say for how long they may stand still.

Before upgrading, look at what your scheduled backup covers: every app that writes to its data now stops answering for as long as that takes to copy, a minute at most. An app with more data than that in one mount, a database included, is not protected until you allow a longer pause or give the database a mount of its own. The backup names it.

### ⚠️ Behavior changes

- **`backup` pauses the containers that can write to the data while it copies it, and resumes them right after.** With constant writes, 17 of 20 backups by 1.15.0 held a damaged SQLite file and 15 a damaged Postgres, and the other 3 failed; of 20 with this change none did either. All containers that write to a project's data stand still until the last of its mounts is copied, so that a database and the files its rows name are of one moment, and so does a container of another project that writes to the same data. A paused app does not answer, and Docker calls one that has a health check `unhealthy` from the pause until the next check after it, so a tool that restarts unhealthy containers, such as autoheal, would restart it. `Paused` in the output and `paused` in `--json`, `backup_create` and `POST /api/backup` say which stood still and for how many seconds. Only copying is done in the pause, and compressing after it: about one second for each GB on the machine this was measured on. A copy made this way is what a power cut would leave, and a database recovers from that; a dump made with its own tool stays the most reliable. `--no-pause`, `no_pause` over MCP and HTTP, and `backup.pause: false` copy the data as before (#480)
- **A container that cannot be paused is copied while it runs, and named under `warnings`**: one that Docker refuses to pause, the one homebutler runs in, one whose network it uses, a socket proxy that it reaches Docker through, and one that another backup has paused at that moment. A container somebody else had paused stays paused (#480)
- **Run `backup` as the user that runs `watch start` and the alert rules.** Those tell a backup's pause from a container that is down by a note in that user's home. Under another user they take it for one that is down, and a rule with `action: restart` can restart the app in the middle of the copy (#480)
- **An app is paused for one minute at most.** Data that would take longer is copied after the app goes on, as 1.15.0 copied everything, and `backup` names it under `warnings`: a database in it may be damaged in the archive. Mounts with a database in them are copied first, then the smallest, so an app with a small database and a large media folder has its database copied in the pause. `--max-pause 10m` or `backup.max_pause` allow more, and `0` has no limit. `backup drill` says which data was copied that way (#480)
- **`backup` needs more space while it runs**: a little over twice the size of the data that is copied in a pause. Where that is not free it compresses the data in the pause, which takes 17 to 20 seconds for each GB, and says so (#480)
- `backup --json` prints the result as well when the archive was written and something after it failed, such as retention. It printed only the error
- **`backup drill` runs the image the backup was taken from, by its digest**, which the archive now records as `image_digest` and `image_id`. It ran whatever the tag meant that day, so a pass could be of a newer version that had migrated the data. Where that image cannot be had the drill says so and names the one it used, as it does for every archive made by 1.15.0 or earlier (#483)
- **A drill fails when an SQLite database in the data is damaged.** Apps answer their health check on one: Vaultwarden did. The check is SQLite's own `integrity_check`, in a helper container, with a program it fetches from Alpine once per drill. Offline, and for a database only its own app can read, the drill goes on and says that it was not checked. Other databases are not checked (#483)
- **The copy a drill runs is reachable from this machine only.** Its port was published on every address of the host, with your data behind it (#483)
- **`backup drill --all` drills five more apps**: `filebrowser`, `it-tools`, `stirling-pdf`, `speedtest-tracker` and `mealie` had no health check, so it passed over them without a word. A schedule that runs it can now fail for one of them, and takes longer. An archive of `speedtest-tracker` without an `APP_KEY` fails: the app does not start without one
- **A drill can fail where it passed**, because some apps answered it with `200` while they were broken. `nginx-proxy-manager` passed with the app behind its page down, `pi-hole` with its DNS server down, and `jellyfin` could while it was still migrating its database. `portainer` is asked over HTTPS on 9443, the port homebutler publishes, and not on 9000 any more; a Portainer older than 2.9 has no 9443. An app that sets up or migrates a database gets three minutes to answer instead of 30 seconds, and a container that exits fails the drill at once
- **A backup archive is readable by its owner only.** It holds compose files and `.env` files, with the passwords in them, and had the mode the umask gave it, usually `0644`. It is now `0600`, and with `sudo` it belongs to the owner of the folder it is written to. A job that copies archives as another user can't read new ones. Archives that are there keep their mode: `chmod 600` them
- **An MCP client sees one more destructive tool, `install_update`.** A server started with `--max-risk read` or `write` offers it too, and there it only looks: it says whether the registry has another image for an app, and pulls and changes nothing
- **One job at a time per installed app.** `install`, `install uninstall`, `install purge`, `backup` and `restore` are refused while another homebutler command works on the same app, and the message names that command. All but `purge` are refused too after an update that was cut off, until `homebutler update` has finished or undone it. A script that starts two at once can now see one fail. This holds between commands run as the same user: a backup with `sudo` or from root's crontab is not refused while you update an app you installed as yourself, so don't run the two at the same time
- **`doctor --strict` can now exit 1 after an update of an app**, when that was cut off or could not be undone. Each is a `fail` finding
- **An app in its default folder counts as installed when `installed.json` has lost it.** `backup` and `restore` take its lock, and `doctor` looks at its last update

### ✨ Features

- `homebutler update <app>` updates an app `homebutler install` put on this machine. It pulls the image its tag names now, stops the app, copies its data, starts the new version, waits until that answers its health check and watches it for half a minute. When it does not work, or you press Ctrl-C, the old image and the data from before both go back, and what was written in between is kept and named. The app is down while its data is copied, and the output says for how long. A passed check does not show that everything in the new version works, and the output says that too. The snapshot is on the same disk as the app and is not a backup. The compose file is never written. Run it again after homebutler was killed or the machine went down: it sees to that update and begins no new one. A new version that had been started may have been in use since, so it is not undone unless you say `--undo`. An update is refused, with the reason and the next step, where homebutler could not go back: for an app that does not work already, a compose file edited since the app was started, or data outside the app's folder. `--dry-run` asks the registry and pulls nothing. It exits with 0 when the app is up to date or was updated, and with 2, 3, 4 or 5 for an update that was refused, given up, undone, or could not be undone (#476)
- `doctor` reports an update that was cut off or could not be undone, as a failure, and names `homebutler update <app> --dry-run` when the image of an installed app has moved in its registry
- `report` names `homebutler update` as what replaced a container
- Containers are resumed when a backup fails, is interrupted, or makes no progress for two minutes, and after a `kill -9` by a small process that outlives it. While Docker does not answer, as when it is being restarted, both go on trying for five minutes. Where that was killed too, the next `backup`, `watch check` or running `watch start` resumes them, and `doctor` names them with the `docker unpause` command (#480)
- An alert rule with `action: restart`, `watch`, `doctor` and `report` take a container that a backup has paused for one that is running, when they run as the user the backup runs as (#480)

### 🐛 Fixes

- `backup` failed when an app deleted a file while a mount was copied with the app running, and on Linux when it wrote to one in a bind mount as well. It now goes on, without the deleted file. When what changed the files was not paused for the copy, such as a program on the host, a warning names the mount (#480)
- A helper container that an interrupted backup left in Docker, where it kept its volume from being removed, is removed by the next backup. It stayed when the backup had cleared its folder away (#480)
- `backup drill --all` names the services it did not drill, under `Not drilled` and `not_drilled` in `--json`, over MCP and HTTP. It passed over them, and "2/2 passed" read like the whole archive (#483)
- An interrupted `backup drill` removes its container, network and copy of the data, and records nothing. Ctrl-C left the app running. What a drill killed with `kill -9` leaves in Docker, the next one removes, and the volumes an image makes for itself go with its container (#483)
- A second `restore` of the same folder, from another backup folder, is refused until the first has finished. It went ahead when the first had already put its data in place, and if the first then had to put things back, because something had started the container, it moved the second one's data away under "Restore complete". A restore now puts back only what it had replaced itself, and says so when something else has replaced the folder since. A restore of a folder around or right inside one that is being replaced is refused as well (#492)
- What a restore that is still running has kept is not listed under `Kept by earlier restores` (#492)
- `install speedtest-tracker` gave a container that kept running and never served its page, because the image wants an `APP_KEY` and the compose file had none. `install` now generates one, and installing again keeps the key that is there, since what is encrypted with it cannot be read with another; when it cannot tell what that key is, it stops and changes nothing. The compose file is readable by its owner only, and the key is not printed, `--dry-run` included. Installed as root the app had a second reason not to start, `PUID=0`, and now gets 911, the user its image names. To bring back one that is installed: `homebutler install uninstall speedtest-tracker`, then `homebutler install speedtest-tracker` (#490)
- `backup drill homepage` failed with `HTTP 400` for a good archive: homepage refuses a host name and port it was not told about, and the drill's port is a new one every time. It is now asked by a name it always accepts
- A drill by a user who is not root left a full copy of the app's data in the temporary folder, and said nothing, when the image had given the data to a user of its own, as `uptime-kuma`'s does. It is now removed, by a container when it has to be, and a warning names the folder if that fails, in `--json` as well. A drill also removes the copies that earlier ones left, `homebutler-drill-*` in the temporary folder: those of 1.15.0 and earlier when they are yours, older than a day and in use by no container, and what a killed drill of this version left (#493)
- A failed drill of one app now prints why it failed. The reason was only in `--json`
- The pre-check of `install` said a port was "in use by in use" when it could not tell what had it. It now names the container that publishes the port, on `127.0.0.1` too, and else the process. Where it can tell neither, as for a user who is not root on Linux, it says "another process" (#495)
- `install homepage` gave a page that answered `HTTP 400`, `Host validation failed`, at every address a person can type, because Homepage accepts only the host names it is told and was told none. `install` now writes `HOMEPAGE_ALLOWED_HOSTS` into its compose file with `localhost`, `127.0.0.1`, the server's host name, that name with `.local`, and its IPv4 addresses, each with the published port. The check stays on: for another name, such as a reverse proxy's domain or an address that changed, add it to that line and run `docker compose -f ~/.homebutler/apps/homepage/docker-compose.yml up -d`. Installing again keeps the names you added. To bring back one that is installed: `homebutler install uninstall homepage`, then `homebutler install homepage`, with the same `--port` if you used one (#497)
- `backup` by a user who is not root failed on Linux with `Permission denied` when an app kept files in a bind mount that only another user can read, and one such app failed the backup of all of them. `gitea`, `pi-hole`, `portainer` and `nginx-proxy-manager` do, as `homebutler install` sets them up. Such a mount is now read by a helper container, as a volume is, and the files keep their owners and modes. The archive is yours and readable by you only, so it lets you read those files. When a container cannot read them either, the backup fails before it pauses anything, and the error says to run `sudo homebutler backup`. With rootless Docker and `userns-remap` the archive has the owners the files have on the host. Restore such an archive with `sudo` to give root's files back to root; without it they become yours, and no warning says so (#498)
- While `backup` runs, the folder it works in, next to the archives, can be opened by its owner only. The copies of the data in there could be read by every user on the machine
- `restore` and `backup drill` refused an archive with a named pipe in it, after a backup that said it was complete. They now make the pipe again, with its owner and mode, from archives made by earlier versions too. On a disk that cannot hold one, such as FAT, `restore` leaves the pipe out and a warning names it (#509)
- `backup` warns when a mount has a device in it. `restore` refuses an archive with one in a bind mount, and `backup drill` one in a volume too, as before, and that came out only when the data was needed. It also warns when it cannot read its own copy of a mount back (#509)
- `restore` puts back a folder from an archive packed by hand with sparse files in GNU tar's own format, which it refused. A volume from an archive with sparse files in the newer format came back with those files damaged, under "Restore complete"; it is now refused before anything changes, and the message says how to pack it (#509)
- `restore` could change the mode and the time of a file or folder outside the one it restores, of any on the machine with `sudo`. It took an archive made for that, which names a folder and a symlink in the same place; `backup` never makes one. Upgrade before you restore an archive from somebody else
- `alerts --help` said that `--watch` looks at resources only, and to load rules with `--config`. It reports containers too, and the flag is `--alerts-config`
- The Alerts card in the dashboard named a Config tab, which is called Settings
- `watch start` and `alerts --watch` said "Container 'web' is exited", `is dead` or `is created`, and then that it had recovered, when a check looked in the middle of a restart, restore, install or uninstall by homebutler. `watch start` sent both lines to your notification channels. A container that homebutler is working on is now left to the next check, by alert rules too (#494)
- A container that a restore had stopped stayed down without a word from `watch start` when the restore was killed or could not start it again, and so did one whose restart was killed. It is now reported at the first check after the job has ended, or within about half a minute of a kill (#494)
- `watch check` recorded a restart, which counts towards flapping, when homebutler had restarted or restored a container more than once since the check before, had stopped and then restarted it, or had uninstalled and installed it again. It now matches every one of them, and still records a crash before, between or after them. It also forgot what homebutler did after an hour, so a check that runs once a day recorded every restart: it now knows the last eight days, and the last 100 actions for each container (#494)

### 📝 Documentation

- The page of the `alerts` command said that `--watch` looks at resources only. It reports containers that stop or come back as well, and with a rules file it runs those rules and nothing else
- The Watch page said to start the watcher with `TZ=UTC` on a host in another time zone. 1.12.1 made that unnecessary; if you did it, remove it. Until the incidents recorded that way are older than `watch.flapping.long_window`, 24 hours by default, a target can be marked as flapping, or not, by mistake
- The alert rule docs did not say that a `docker` rule with `action: restart` restarts every container in `watch` when one of them is down, or which states of a systemd unit or PM2 app trip a rule
- docs.homebutler.dev covers 1.12.1 to 1.15.0, with what to check when upgrading

## [1.15.0](https://github.com/Higangssh/homebutler/compare/v1.14.1...v1.15.0) - 2026-12-22

**`restore` said `Restore complete` over a corrupt database or after writing nothing, an interrupted backup left a broken archive that every command took for the newest, and nothing could say whether homebutler had made a change; now a restore replaces the data under stopped containers and keeps what it replaced, an archive is whole or it is not there, and every action homebutler performs is written down with which way it was asked for.**

`homebutler actions`, `actions_history` over MCP, and `restore --no-keep`.

Four things to check before upgrading. `restore` stops the containers that use the data and keeps what it replaced, so it needs room for a second copy of a folder, and for a second and a third copy of a volume, the third on Docker's own disk; `--no-keep` is for a volume that does not fit. `backup` includes stopped projects and services, so an archive can be larger, and compose files are in `compose/<project>/`. A script that reads exit codes sees three new failures: `restore` when every mount was refused, `install` when the app does not stay up for five seconds, and `doctor --strict` while the backup folder holds an archive that was cut short. And 1.14.1 and earlier do not restore everything from an archive made by this release when it has a single-file mount, or two mounts whose names come down to the same file name, so upgrade every machine that may have to restore one.

One thing this release does not fix: a database that is written to while `backup` copies its files can be archived damaged. `Backup complete` is printed either way, and `backup drill` can pass on it (#480). Until that is fixed, run `docker compose stop` before the backup and `docker compose start` after it, which works from this release on because a stopped service is in the archive, or dump the database with its own tool. `docker compose down` does not do it: a project without containers is not backed up. An alert rule with `action: restart` starts a container you stopped, so stop `watch` for that long.

### ⚠️ Behavior changes

- **homebutler now writes a record of what it does to `~/.homebutler/actions/`.** Every restart, stop, backup, drill, restore, install, change to the watch list, wake, test notification and Proxmox guest action leaves two lines, one before it runs and one when it returns, whether it was asked for over MCP, in the chat, in the dashboard, on the command line or by an alert rule. Only the user homebutler runs as can read the files, which are kept to about 10 MB. A record that cannot be written is a warning on stderr, and the action runs. The chat keeps its own audit log, and its rule that nothing above `read` runs when that log cannot be written
- **`restore` replaces a volume or folder instead of unpacking over it, and stops the containers that use it while it does.** Files made after the backup used to stay beside the restored ones, and a leftover `-wal` or a Postgres that kept running left a corrupt database under "Restore complete". A restored mount now holds only what the archive holds. Every running container that mounts the volume, the folder or a folder inside it, or can write to a folder above it, is stopped for the swap and started again, whichever Compose project it is in, and so is every running container attached to one of those with `network_mode: service:`, `pid:` or `ipc:`, which would be left without a network. One that was already stopped stays stopped, and `watch` does not record the restart as a crash. Two restores between two runs of `watch check` are still one restart there (#477)
- **What a restore replaced is kept, and homebutler never deletes it.** A volume's old data goes to a new volume `<volume>.before-restore-<time>-<id>` on Docker's own disk, whatever disk the volume is on, and a folder's to `<path>.before-restore-<time>` beside it. A folder that cannot be renamed, such as a mount point, keeps it in `.homebutler-before-restore-<time>` inside, where the app sees it. A single file mounted into a container is kept the same way. The output has the command that deletes each. A restore therefore needs free space for a second copy of a folder and for a second and third copy of a volume, and copying a big volume makes the stop longer. A volume that does not fit there a second time is not restored, where it was before; `--no-keep` restores it and deletes the old data (#477)
- **`restore` exits non-zero when every mount was refused.** It printed `Restore complete` and exited `0` after writing nothing. A restore that was refused only some mounts still exits `0`; read `status` (#482)
- **The data folder of an app `homebutler install` put on this machine is restored without `--allow-bind`**, from the command line, the dashboard and `backup_restore` over MCP, which could not restore these apps at all. The path comes from homebutler's own record and the app's `docker-compose.yml`, never from the archive, and permits exactly that folder. Under `sudo` the record is root's, so `--allow-bind` is still needed there (#482)
- `restore` refuses to start, with nothing changed, where it could not make the swap or put things back: a container using the data is paused, was started with `--rm` or belongs to a swarm service; another filesystem is mounted inside the folder; the archive is inside the folder; Docker answers with an error, such as no permission; or, without root, the folder has files of another user. The last one prints the `sudo` command. These used to go ahead or fail halfway (#477)
- **`restore` puts everything back and fails when something else starts a container on the data while it is being replaced**, such as cron, a systemd unit or a person. That container would go on writing to the old folder. The error names it, and says that a homebutler alert rule running as another user is a usual cause (#477)
- **An alert rule with `action: restart` leaves a container alone while a restore has it down**, and does not trip on it. After a restore that was killed, the rule trips and says to run that restore again, and does not start the container on data that may be half replaced (#477)
- `serve` shuts down cleanly on `SIGHUP`, as it does on `SIGTERM`, so that closing its terminal lets a running restore put things back
- **`volumes` in a `restore` result counts the mounts that were restored.** It also counted mounts the archive had no data for, such as one left out with `--exclude`
- **`install` waits until the app has run for five seconds without a restart, and fails when that does not happen.** It used to look once, right after `compose up`, and exit 0 whatever it saw. An app that exits, keeps restarting or cannot be checked now ends the command with status 1, its last log lines and what happened, and the action is recorded as `failed`. The app is left in place, as before. `install_app` and `POST /api/install/{app}` answer `failed`, with the reason in `issues`, where they said `installed`; `path` is present when the app was started, and absent when a pre-check refused (#484)
- **`upgrade` replaces the file a server's `bin` names.** It read the version of the `homebutler` on that server's `PATH`, called the server up to date when that one was, and replaced that one when it was not. A `bin` that is missing, is not homebutler, cannot be written or is a script that runs homebutler is reported and left alone, so a server whose `bin` is a wrapper script is no longer upgraded this way. An error that names the version of the server's homebutler goes by `bin` too (#486)
- **`backup` includes stopped projects and stopped services.** It listed what was running, so a stopped database was missing from the archive and nothing said so. An archive can be larger than before, by the data of every compose project on the host that still has a container, and its `compose/` folder holds their `.env` files as well; `--exclude` leaves a bind mount out, and `docker compose -p <project> down` removes the containers of a project you no longer use. Containers left by `docker compose run` are not included. With nothing running and stopped projects on the host, `backup` used to fail with `no docker compose projects found`; it now backs them up (#479)
- **A container that cannot be inspected fails the backup.** It was skipped without a word. The project is read again twice before that counts, for a container that was replaced meanwhile (#479)
- **Compose files are in a folder per project**, `compose/<project>/docker-compose.yml` and `compose/<project>/.env`. All projects shared one folder, so of two `docker-compose.yml` or `.env` files only the last copied was in the archive. A script that takes a file out of `compose/` has to add the project (#479)
- **`services` and `volumes` count a scaled service once.** Three replicas on the same volume were three services and three volumes, and the volume was copied three times. A replica with a volume of its own is still listed (#479)
- **A bind mount of one file is archived with `"type": "file"` in the manifest.** 1.14.1 and earlier refuse it on restore, as `unknown mount type "file"`, and restore the rest. They would have made a folder of that name out of a `bind`. `backup drill` in those versions fails for a service that has such a mount, although the archive is good (#481)
- **Retention counts only archives that are whole.** One that was cut short stays, and is named, until a whole archive newer than it is removed, so the folder can hold more than `max_archives` or `max_bytes` by those (#478)
- **Ctrl-C, `SIGTERM` and a terminal or SSH session that closes end `backup` with exit code 1 and a message**, after removing what it had written. The process used to die on the signal, 130, 143 or 129 in a shell. A backup started with `nohup` still carries on (#478)

### ✨ Features

- `restore --json` and `backup_restore` say what happened: `status` (`complete`, `partial` or `none`), `restored`, `kept`, `stopped`, `started` and `warnings`. The dashboard shows them after a restore. The fields that were there stay, and only `volumes` counts differently, as said above
- `restore --no-keep` deletes the replaced data once every mount is in place, for a volume too big to copy. When a container that may still use that data could not be stopped, or Docker could not be asked, it is kept and named after all
- `doctor` reports a restore that was killed after it had stopped containers: which archive, which containers are still waiting, and the command that finishes it. It reads the note the restore leaves in the backup folder, so a restore of an archive kept somewhere else is not found. `backup` into that folder says under `warnings` that the data of those containers may be half replaced, and a backup into any folder says it of a mount the restore had begun to swap (#477)
- `backup` says what is not in the archive and why, under `Not in the archive`, in the manifest, in the dashboard, and as `left_out` in `--json`, `backup_create` and `POST /api/backup`: each entry has `project`, `service`, `type`, `target` and `reason`. `skipped` is still what `--exclude` left out (#479, #481)
- `backup list`, `backup_list` and `GET /api/backup` mark an archive that was cut short with `incomplete: true`, `doctor` names it in `Some backups were cut short`, which `--strict` counts, and `pruned.incomplete` lists the ones retention passed over (#478)
- `homebutler actions` lists what homebutler did, newest first: when, what, on which target, how it ended, and which way it was asked for. `--limit` shows more than 20, and `--json`, `--server` and `--all` work as they do elsewhere. An action with no end recorded reads as `unfinished`, not as failed or done: it is still running, its process was killed, or its end could not be written (#475)
- The MCP tool `actions_history` answers with the same list. It is a `read` tool
- An MCP client's name is recorded as `claimed_client`, from `initialize` or from each request's `_meta` in protocol 2026-07-28. It is what the client called itself, and nothing verifies it
- A container change in `report` that homebutler made itself says so: `(by homebutler: docker_restart via mcp ...)` in the terminal, and a new optional `origin` in `--json`. A start, stop or create is credited only when docker's own times put it inside the action, and a start only when the container was not already running. A container that is gone is credited only to an uninstall or purge that found that very container there. A change without an origin was not necessarily made by a person: no recorded action is known to have made it
- An action sent to another server is recorded on that server with the origin it had here. A server on an earlier release runs it and records nothing, and an action sent from an earlier release is recorded as `cli`, whoever asked for it there

Only arguments known to be safe are written, listed per tool. The text of an error is not, and neither is the command of an `exec` rule: its record names the rule. Saving a `report` snapshot and `watch check` are not recorded, and neither are demo mode, a dry run, or a call that was refused before anything was tried.

A change that is not in the list proves nothing about who made it. Each user has a list of their own, so a `watch` service running as root keeps another one; the oldest entries are dropped; and an action whose record could not be written is missing.

### 🐛 Fixes

- A damaged archive, a full disk or a `kill -9` in the middle of a restore left some mounts restored and others not. Every mount is now unpacked beside the live data and read to its checksum before anything is stopped or changed, and a mount that fails to swap takes the others back with it. After a `kill -9` during the swap itself, running the same restore again finishes it and starts the containers the first run had stopped (#477)
- Ctrl-C, `SIGTERM` or a closed terminal during a restore left a container writing to the volume after homebutler had exited. It now undoes the step, starts the containers again, removes what it made and exits non-zero. `kill -9` ends that container too (#477)
- A folder restored as root where there was none came back owned by root with mode `0755`, so an app that runs as another user could not write to it, and setuid, setgid and sticky bits were dropped. The folder now gets the owner and mode it had in the backup. Without root, folders keep their setgid and sticky bits and files a group you are in (#477)
- A backup and a restore of the same volume from two backup folders could run at once, and the archive could hold some of each. The backup now fails and says that a restore is replacing the data, and a restore that meets a backup or another restore, of the same volume, folder or file, changes nothing and says which to wait for. homebutlers that do not share a `/tmp`, as in a container, do not see each other this way
- With `sudo`, whoever owned the backup folder could put a link in place of `.homebutler.lock` or a drill record and have homebutler empty or overwrite the file behind it. Links are no longer followed there, a lock file that holds anything else is left as it is, and only homebutler's own words from it are printed. A backup stops when the folder it is about to work in is there already
- What an earlier restore kept or left inside a mount, `.homebutler-before-restore-*` and `.homebutler-restore-*`, is no longer archived again. The backup lists it under `Not in the archive`. An archive that has one already is restored without it, with a warning that names it
- A backup that was interrupted, or that filled the disk, left a broken archive that every command took for the newest backup, and with `max_archives` set the next one could delete a good archive and keep the broken one. An archive now gets its `.tar.gz` name only when it is finished and on the disk; a backup that fails removes everything it wrote, the container copying a volume included, which now also ends when homebutler is killed with `kill -9`, and the next backup removes what a killed one left. An archive an earlier version cut short is recognised from its first and last bytes: `backup drill` uses the newest whole one, and `doctor` takes the backup's age from it. About one in 512 of those older cut archives ends like a whole one and is not recognised; retention reads such an archive to its end before it deletes anything, but only while the folder the interrupted backup left is still beside it. That folder, `backup_<stamp>/`, is named and not removed, since an archive unpacked by hand has the same name (#478)
- One `/var/run/docker.sock` or `./config.yml:/config.yml` among the mounts failed the backup of every app. A socket, a named pipe or a device is left out and named; a single file is archived, and restored to that path as a file, with its owner and mode, under stopped containers like any other mount. `restore` asks for `--allow-bind` for it as for any bind mount, and `backup drill` mounts it as a file (#481)
- `backup`, `backup drill` and `restore` said only `exit status 1` when docker or tar failed. They now add the line that says why, such as `No space left on device`, with a network share's password hidden, and a failed restore says whether anything was changed. A bind mount that cannot be copied also says which `--exclude` gets past it (#481)
- `watch start` recorded a crash when homebutler itself removed a watched app, and enough of them read as flapping. `install uninstall`, `install purge` and an install over an app that keeps crashing, which replaces its container, now announce it, from the command line, MCP and the dashboard, as `docker restart` and `docker stop` already did. One that fails excuses nothing. An app that is uninstalled and installed again between two runs of `watch check` is still one restart there (#485)
- `install` said `Installation complete!` for an app that died a second later (#484)
- Gitea installed by root did not start: it was given `USER_UID=0`, and it refuses to run as root. It now gets 1000, the user its image names, or the owner of the data already in its folder. An app that is installed keeps its compose file until it is installed again; `homebutler install uninstall gitea` and `homebutler install gitea` bring back one that is crash-looping (#484)
- `backup --to <folder>` with a relative path failed with `exit status 125` for a named volume
- Two mounts whose names come down to the same file name, such as the folder `/srv/shop/data` and the volume `srv_shop_data`, shared one file in the archive, and a restore put the volume's data in both. Each has its own file now, recorded as `payload` in the manifest. 1.14.1 and earlier restore neither of them, and do not say so
- The last step of a backup no longer compresses data a second time that is compressed already, which was most of its time
- After a power cut left the last line of the chat's audit log half written, the next entry was appended to it and neither could be read. The next entry now starts on a line of its own

### 📝 Documentation

- The backup docs said `restore` puts compose files back. It never has: they stay in the archive
- The backup docs named PostgreSQL, MySQL and MongoDB as databases to stop or pause for a backup, and not SQLite, which most of the apps `homebutler install` offers use

## [1.14.1](https://github.com/Higangssh/homebutler/compare/v1.14.0...v1.14.1) - 2026-12-21

**A pm2 rule said only `not found` when homebutler was reading a pm2 with no apps in it, and the Chat section could call a model address local that the server would refuse.**

### 🐛 Fixes

- A pm2 rule said only `<app> is not found` when pm2 listed no apps at all, with nothing pointing at the cause: pm2 lost its apps, as after a reboot without `pm2 startup` and `pm2 save`, a `pm2 kill` or a `pm2 delete all`, or the app runs under another user or `PM2_HOME`, whose daemon homebutler does not read. When pm2 lists no apps at all, the trigger line, the notification and the history now say `<app> is not found, and pm2 lists no apps at all for user <name>: pm2 lost its apps, as after a reboot without pm2 startup and pm2 save, or the app runs under another user or PM2_HOME`, naming `PM2_HOME` too when homebutler has one set. The app is still `not found`, so a pm2 daemon that died with every app is still reported
- The page `serve` shows when the binary was built without the dashboard scrolled sideways on a phone, and without a viewport was drawn at desktop width and shrunk. The install command now scrolls inside its own box
- The Chat section said a model address was local when Go does not read it as an address at all, such as `http://evil.com\@127.0.0.1/`. It took the host after the last `@` without checking what came before it, while Go refuses a backslash, a space, a quote or anything not ASCII there, and a `%` without two hex digits after it in the userinfo, path or fragment. The server refuses to save such an address (`is not an http or https URL`), and one written into the file by hand counts as hosted; the section now says hosted too, before the save is tried. The page and the server are held to one table of addresses, which this release adds such cases to. `localhost` written with a non-ASCII letter that folds to an ASCII one, such as `localhoſt`, also counted as local on the server, and now counts as hosted on both
- A Telegram user ID above 2^53 was shown rounded in the Chat section, because a browser reads a JSON number that large rounded: `9223372036854775807` showed as `9223372036854776000`. `GET /api/config` now also returns the list as strings, `chat.allowed_users_text`, and the section shows those
- Each choice in Watch, Alert rules and Chat was announced by a screen reader with its whole description as its name, such as "Memory Memory in use, in percent.". A choice is now named by its label, with the line under it, and whether it is the default, read as its description

### 📝 Documentation

- The alert rule docs and the README say to give a `restart` rule a `cooldown`: there is none by default, so a target that stays down is restarted on every interval
- The Watch page said a rule looked every name up among Docker containers whatever its `kind`, which 1.14.0 changed. It now says how each kind is read, and that `pm2 jlist` runs as the user homebutler runs as

## [1.14.0](https://github.com/Higangssh/homebutler/compare/v1.13.0...v1.14.0) - 2026-12-21

**Most of what homebutler does could only be changed by editing `config.yaml` by hand, and an alert rule for a systemd or pm2 service fired on every check; now the dashboard's Settings tab changes watch messages, alert rules, the chat, backups, doctor's checks and Proxmox TLS, says when a change is saved but not yet running, and asks for a typed answer before trusting a certificate or letting someone new into the chat.**

The dashboard's Settings tab, formerly Config. Rules that run a command and `chat.max_risk` stay in the config file.

Three things to check before upgrading. `serve` now picks up hand edits to `config.yaml` the next time the dashboard reads it. A Proxmox save that lets a pin, CA file or `insecure` already in the file start deciding where the API token goes now needs `confirm: true`. And a container rule with `kind: systemd` or `kind: pm2` now checks that service, so a rule that fired on every check goes quiet, and a restart rule leaves a unit that is still starting to its supervisor.

### ⚠️ Behavior changes

- **The dashboard's Config tab is now Settings, with one section open at a time.** Thresholds, Notifications, Servers, Wake targets and Proxmox each have a row in a list that says what they hold now, and the open one is in the address, as `#settings/servers`. A bookmark to `#config` or `#config/<section>` opens Settings. Thresholds now save from a bar that appears once something has changed; the other sections still save one item at a time. Leaving a section with unsaved changes asks first, where it used to drop them without a word (#463)
- **`serve` picks up hand edits to `config.yaml` on the next `GET /api/config`, with a token set.** It used to answer with what it loaded at start or at its own last save, next to a revision read from the file as it is now. After a hand edit that was the old values under the new revision, so a dashboard save made from them passed the staleness check and wrote the old values over the edit. The values and the revision now come from one read of the file, after a dashboard save too. A file that does not load as it stands (broken YAML mid-edit, open permissions, or holding no settings, as while an editor writes it) is answered with what `serve` last loaded, no `revision`, and a `load_error` saying why in line numbers and fixed descriptions, never the file's values, and the Settings tab shows it read-only with that sentence until the file loads (#463)
- **`PUT /api/config/proxmox` asks for `confirm: true` whenever a setting already in the file starts deciding which certificate the API token is sent to.** Removing a pin in front of a `ca_file`, or a `ca_file` in front of `insecure: true`, went through without one, so a pin and CA file confirmed together left the CA file free to take over later unasked. A refusal now gives one reason per change, where it gave one per endpoint. `PUT /api/config/backup` refuses a folder of other `.tar.gz` files before asking to confirm a move, and the same folder with a trailing slash is no longer a move

### ✨ Features

- The dashboard's Settings tab answers a save the way it will answer every later section's: a refused value is said beside the field it names, a save that never reached the server keeps what was typed, and a config file changed on disk offers **Reload and keep my changes**, which keeps your edits over the new file and marks any that also changed on disk. A save `watch` only reads at start says **Not running yet** with the restart command for the installed unit, and, when the dashboard cannot see the restart, keeps saying so in that browser until **I restarted it**. A problem that keeps the chat from starting is listed at the top of the list with a link to the section that fixes it, and **Show config keys** puts each setting's `config.yaml` key under its label (#463)
- The dashboard's Settings tab has a **Chat** section: turn the chat on or off, add and remove the Telegram users who may use it, pick the model's provider, name and address, say whether it is on your network, replace or remove its API key, set the daily summary's time or turn it off, and move the audit log. Its row says what the chat is in plain words, such as "On · 2 people · Claude Haiku", and **Won't start** when `config validate` would say so. Adding someone asks first, and when `max_risk` is above `read` it asks for their ID to be typed back and says what they could then run. Changing the provider or address while a key is saved asks for the key before anything is sent. `max_risk` is shown with why it is changed only in the file. A chat that won't start says why in the section, with **Add a bot token**, which opens Telegram in Notifications and comes back once it is saved, and **Turn chat off**; the attention card at the top of Settings now links to Chat for every chat problem, a missing bot token included
- The dashboard's Settings tab has **Backup**, **Certificates** and **Image update checks** under Backups & checks, and Proxmox TLS in the **Proxmox** section. Moving the backup folder while retention is on asks you to type the new folder's name and says first what the next backup deletes there; turning retention on over a folder of someone else's `.tar.gz` files is refused with the files named. A certificate entry the server refuses is marked in the list. Each Proxmox endpoint shows its pin, CA file and **Skip the certificate check** as separate settings, which of them applies in the order the client checks them, and a file that sets more than one, as it is. Trusting a new pin means typing its last 8 characters after reading it in full; a new CA file or skipping the check means typing the endpoint's name, and a save that changes several endpoints asks about each in turn. The Proxmox row warns **Certificate not checked** while an endpoint has nothing checking it, and the Backup tab links to its settings
- The dashboard's Settings tab has **Watch** and **Alert rules**, and Thresholds can now set the containers not to report (`alerts.ignore`) and how long a level has to last before it is reported (`alerts.sustain`). Watch asks what to message you about in four plain choices rather than `notify_on`, and has a **Keep everything** switch for `max_incidents: -1`. Alert rules lists each rule in words and opens one at a time; additions, changes, renames and deletions all wait in the dock for one Save. A rule that runs a command or shares keys through a YAML anchor opens read-only with the server's reason, `exec` is never offered, and rules still in `~/.homebutler/alerts.yaml` are all read-only until they are moved. The rule form offers only what `watch` reads: a rule's `duration`, `max_retries` and `notify` keys are accepted in the file and do nothing, so the form leaves them out and a rule that has them says so. A wide `#settings` now opens Watch, the first row (#466)
- A settings save refused because it needs `confirm: true` now also lists its reasons as `confirm_reasons` beside the `error` sentence. A reason can quote a path or URL with `; ` in it, and the sentence joins reasons with `; ` (#463)
- `GET /api/watch` now says whether the watch service is running and since when: `running` and `since` under `service`, from systemd, or on macOS from the kernel's start time for the process launchd names. Both are `null` where the supervisor cannot say, and `since` is to the microsecond except under a systemd older than 248.
- `GET /api/config` returns `restart_pending`, so the dashboard can tell whether the running watch service has picked up the last settings save. It is `true` when the file changed after the service started in a way it reads only at startup. A save that answered no `restart_needed`, such as a wake target, a backup or a doctor setting, does not count, and neither does a `chmod` of what the dashboard wrote. Anything else in the file counts, because nothing says what it changed: an edit, a copy put in place, a save made before the dashboard restarted, and the dashboard's own content put back after an edit.
- `restart_pending` can be wrong both ways. A save that needed no restart reads `true` once the dashboard has restarted, until watch restarts, and so does a `chmod` made before the dashboard first reads the file after an edit. A config file that is a symlink re-pointed at an older file, or a `cp -p` copy of an earlier version of the file restored over a later edit, can read `false`. With a systemd older than 248 a change in the same second as the start counts as pending. It is `null` when the service is not installed or not running, when the start time is unknown, and when the dashboard reads a file other than `~/.config/homebutler/config.yaml`, which is the one the service reads. In `serve --demo` it is always `null`.

### 🐛 Fixes

- The red button that confirms a removal, a restore, a container stop or a settings change no longer turns pale pink under its white label while the pointer is over it, which made it unreadable at the moment it was about to be pressed
- An alert rule with `metric: container` and `kind: systemd` or `kind: pm2` fired on every check. Its targets were looked up in the docker container list, where a systemd unit or pm2 app is never found, so the rule tripped as soon as its cooldown ran out and its action ran again: a notification each time, or a restart of a service that was running. The rule now reads the target's state with `systemctl show` or `pm2 jlist`, the commands `watch` polls. systemd's `failed` and `inactive`, pm2's `stopped` and `errored`, and a unit or app that systemd or pm2 does not know, which the log calls `not found`, trip the rule on the check that sees them. A unit that is `activating` or `deactivating`, or a pm2 app that is `launching` or `waiting restart`, is being started or stopped by its supervisor. It trips the rule only when it is still that way on the next check, a check skipped in cooldown breaking the run, and then the rule logs, notifies and records it, but never restarts it or runs its `exec`; the log says `→ Not acted on: "<target>" is activating, left to systemd`. A restart restarts only the rule's targets that are down and known to systemd or pm2, and the `→ Executing:` line names `systemctl restart` or `pm2 restart` and those targets instead of `docker restart`; a `not found` target is reported and not restarted. A pm2 app is up when any of its instances is `online`. Rules see system units, not `--user` ones. A unit name starting with `-` or holding `*`, `?` or `[` is not checked, since `systemctl` would read it as an option or a pattern (#468)
- A rule whose targets could not be read was skipped without a word, and the check still printed `All clear`. The log now says `<rule>: "<target>" not checked (<reason>)` when that starts and when the reason changes, `<rule>: "<target>" checked again` when it ends, and `All clear` ends with `not checked:` and the rules it left out. One systemd unit that cannot be read leaves the rule's other units judged. This applies to docker rules when docker does not answer, too; what a docker rule trips on is unchanged (#468)
- `pm2 jlist` output with a daemon banner before the list, as after pm2 starts its daemon, is now read. The pm2 monitor read it as no processes, and missed a restart in that poll. Output that is not a whole list, such as one cut short, is not read as one: a rule says the app was not checked rather than calling every app not found (#468)

## [1.13.0](https://github.com/Higangssh/homebutler/compare/v1.12.1...v1.13.0) - 2026-12-20

**A dashboard save could move a server's password to the next server added, a drill of every app was never counted by `doctor`, and with a Claude model the chat repeated its own alerts, took back facts it had read correctly and dropped messages whenever the API was busy; now saves are checked against the whole file, the dashboard has a Backup tab, and watch, alert rules, the chat, backups and doctor's checks can be changed from the settings API.**

The dashboard's Backup tab, and `PUT /api/config/watch`, `/alert-rules`, `/chat`, `/backup` and `/doctor`. Rules that run a command and `chat.max_risk` stay in the config file.

Three things to check before upgrading. A second backup, drill or restore in the same folder is now refused while one runs. `on_incident: true` without `notify_on` now sends every incident, where it sent only flapping. And a drill of an app the newest archive does not hold no longer leaves a failure for `doctor` to report.

### ⚠️ Behavior changes

- **One backup, drill or restore runs at a time in a backup folder, from anywhere.** A second one, from the CLI, cron, `homebutler mcp` or the dashboard, is refused at once and names the one that is running, with its process ID and start time; nothing is queued. Two at once could archive volumes a restore was halfway through writing. The lock is `.homebutler.lock` in the backup folder (a restore locks the archive's folder) and is let go when the job ends or its process dies. A folder the lock cannot be created in, such as a read-only copy, still works, unlocked. Over HTTP a refusal is `409` (#462)
- **Each docker and tar command a backup, drill or restore runs is stopped after 2 hours.** A docker daemon that stopped answering used to hold the job, and now the folder's lock, until the process was restarted. A single volume that takes longer than that to copy now fails instead of finishing (#462)
- **A drill of an app the archive does not hold is no longer recorded.** It still answers `passed: false` with `service "<app>" not found in backup`. Its record stood as a failure that nothing would drill again to clear, and `doctor` now also leaves out records of apps the newest archive does not hold, reading that archive's manifest. A record dated more than five minutes ahead of the clock is ignored, and drill records are pruned in the order they were written rather than by the date they carry (#462)
- **`backup drill --all` now leaves a drill record for each app, so `doctor` counts it.** It used to record nothing, so `doctor`, whose own advice is `homebutler backup drill --all`, kept saying no backup had ever been drilled after you followed that advice. The MCP tool with `all: true` and the dashboard's Run drill behave the same way. After a drill of every app, "No backup has ever been drilled" and "The newest backup has never been drilled" clear. `doctor` now judges each app by its own newest record, where it used to read only the newest record of any app: "The last drill did not come back" names every app whose latest drill failed and when it ran, even if another app passed after it, and it is reported alongside "The newest backup has never been drilled" instead of being dropped (#462)
- **A dashboard save that would change which file `watch` reads its alert rules from is refused while `~/.homebutler/alerts.yaml` exists.** `watch` reads that file only while `config.yaml` has neither `alerts.rules` nor a notification channel. Adding the first notification channel from the dashboard used to put every rule in it to sleep without a word, and removing the last rule and channel would wake them, `exec` rules included. Move the rules into `alerts.rules` in `config.yaml`, or delete the old file, and the save goes through (#458)
- **`doctor` no longer says why a certificate could not be read, and no longer reads one at a link-local or cloud metadata address.** A closed port, a port that answered without TLS and one that never answered all read "No certificate could be read from host:port"; run the `openssl` command in the finding to see which. The `certificates` list can now be written from the dashboard, and the difference would have told whoever wrote it what listens where. A `certificates` entry at `169.254.0.0/16`, `fe80::/10`, `fd00:ec2::254` or `metadata.google.internal` is now an error in `config validate`, and doctor does not dial a name that resolves to one (#460)
- **`on_incident` and `on_flapping` now take effect when `notify_on` is not set.** A config with `on_incident: true` and no `notify_on`, under `watch.notify` or as the flat `watch.on_incident`, was read as `notify_on: flapping`, so it sent nothing for a single crash. It now sends every incident, and repeated restarts as flapping too unless the file also sets `on_flapping: false`. A config with `on_flapping: false` and no `notify_on` now sends nothing, where it used to send flapping alerts, and `config validate` warns about it. A config that sets `notify_on`, or none of the three, behaves as before (#453)

### ✨ Features

- The dashboard's settings API can change what `watch` does with an incident: `PUT /api/config/watch` sets `watch.notify.enabled`, `notify_on` and `cooldown`, the four flapping windows and thresholds, and `watch.retention.max_incidents`, and `GET /api/config` returns them under `watch`. It writes `notify_on`, never the `on_incident` and `on_flapping` booleans. A file that still uses those booleans, or the flat `watch.enabled`-style keys, is rewritten into a `watch.notify` block with the `notify_on` they meant, and the save says so; flat keys a `watch.notify` block was already overriding are removed without being carried over. Values `config validate` would refuse are refused by name, and so are a zero flapping window or threshold and `max_incidents: 0`, which mean nothing a form could ask for (#457)
- The dashboard's settings API can change alert rules: `PUT /api/config/alert-rules` adds, changes, renames and removes `alerts.rules` entries, `PUT /api/config/alerts` now also takes `ignore` and `sustain`, and `GET /api/config` returns the rules under `alert_rules`. A rule that runs a command stays in the config file: the API refuses `action: exec`, `exec` and `timeout`, and refuses to change, rename or remove a rule that has either, or that shares keys with another through a YAML anchor. Those rules are returned `locked`, without their command, since a dashboard started without a token serves `GET /api/config` to anyone who reaches it. Rules still in `~/.homebutler/alerts.yaml` are returned read-only with that path, and saving a rule is refused while they are, because a rule written into `config.yaml` would stop that file being read. A rule's `watch` names are held to what `watch add` accepts, since a restart hands them to docker, systemctl or pm2. A value from the dashboard that contains a line break, starts with `-` or `!`, or holds any other unprintable character is now always written quoted (#458)
- The dashboard's settings API can change the chat: `PUT /api/config/chat` sets `enabled`, `allowed_users`, `audit_log`, the `model` block and `digest.at`, and `GET /api/config` returns them under `chat`, with whether a key is set but never the key. `max_risk` is shown and not writable: a request carrying it is refused, so raising what a Telegram message can run is done at the machine. Adding a Telegram user, changing `model.provider` or `model.base_url`, or changing whether the model counts as local, so may be sent container logs, needs `confirm: true` like a guest shutdown, judged against the config file as it is on disk; removing a user or the model needs none. `api_key` is set or cleared like a notification secret, and changing the provider or address while one is saved also needs the key sent again, so a working key is not carried to a new address. From the dashboard, `audit_log` has to be a `.jsonl` file inside `~/.homebutler`: the audit log records what Telegram users sent, and pointed at a shell startup file it could have run a line of it (#459)
- The dashboard's settings API can change backups, doctor's checks and Proxmox TLS: `PUT /api/config/backup` sets `backup.dir` and `backup.retention`, `PUT /api/config/doctor` sets `doctor.image_updates` and the `certificates` list, and `PUT /api/config/proxmox` now also takes `fingerprint`, `ca_file`, `insecure` and `timeout`. `GET /api/config` returns all of them. A change that has an endpoint trust a certificate it did not trust before needs `confirm: true`, as a guest shutdown does, because it decides which machine the API token is handed to: `insecure: true`, a new fingerprint or CA file, or clearing one while `insecure` stays on. It is judged against the config file on disk. `backup.dir` from the dashboard has to be an absolute path outside the system's directories, the home directory and its hidden directories other than `~/.homebutler`, and moving it while retention is on needs `confirm: true`. Retention deletes the oldest `.tar.gz` files in the folder whoever wrote them, so the dashboard refuses to turn it on over a folder holding any `.tar.gz` that is not a homebutler backup with its manifest inside. A `max_bytes` that `config validate` refuses, including the out-of-range sizes from #448, is refused, and so is a `cache_ttl` that doctor would clamp. Saving `backup.dir` removes the older `backup_dir`, which would otherwise come back into effect when `backup.dir` was cleared (#460)
- With an `anthropic` model, the chat caches what it sends again. Every request of a turn sent the system prompt and every tool definition, about 8k tokens before the question, and a question that called a tool took two or three such requests. Those and the conversation so far are now cached for five minutes: a later request in the same turn, or a question asked within five minutes of the last, reads them at a tenth of the price or less. Writing the cache costs a quarter more than sending those tokens plainly, so a lone question with no tool call and nothing after it within five minutes costs slightly more than before. Cached tokens count toward a message's token limit as they did when they were sent uncached (#452)
- The dashboard has a Backup tab. It lists the archives in the backup folder, newest first, with how old the last one is and how close the folder is to its retention limit, and creates a backup or runs a drill of every app from the newest archive on a click. A drill result says which apps came back and what was checked for each. Restoring an archive replaces the data its apps are running on, so it asks for the archive's name typed back, the way removing an app with its data does. The last drill is the newest drill record, whether the CLI, an agent or the page ran it, and the tab says when that drill is older than the newest archive. `GET /api/backup/drills/latest` returns that record. Without a token the tab is read-only (#462)

### 🐛 Fixes

- A dashboard settings save could move a setting to another item and still report it saved. A blank line or a comment at the start of a line inside the last server, wake target or notification channel ended it as far as the writer could tell, so a server added after it took the keys below that line: its password went with the new server, to the new address. Keys inserted after a line where two sections ended also came out in reverse order. Every save now reads the file back and is refused unless the whole file reads as it did with only the requested change made, so a setting that lands anywhere else is never saved. Removing a list item written with its dash on a line of its own left an empty item behind, a list at column 0 followed by another section could not be added to, a key with no value was written as `cpu:50`, saving over a `|` or `>` value left its old lines behind, a value written in quotes could not be saved again, and two settings that both created a missing section wrote it twice. A value with a YAML anchor, or a list item whose name is written unquoted as a number, is now refused with what to change in the file. A value such as `0x1F`, `010` or `2024-01-01` is written quoted, where it used to be written bare and read back as a number or a date. `servers: []` can now be added to, and an item added after one that ends in an indented comment goes below the comment. A save that changes nothing writes nothing, including one that sends back a value an alias or a `<<` merge already gives, and a save that does change something leaves every other line byte for byte as it was, its line ending and a missing final newline included (#461)
- Asked a follow-up, the chat could take back facts it had read correctly, saying the tools never showed it things its first answer was right about. A conversation remembered each tool result cut to 1,500 bytes, marked only as "cut for the conversation history", and on the next message the model read the cut copy as all it had seen. The latest exchange is now remembered with each result whole up to 6 KB, and older exchanges are cut to 1,500 bytes as before. A cut result now says the rest of the result as it was sent was read when its answer was written, and that the tool can be called again. A follow-up to an exchange with large results starts with more history and so has less of the message's 150,000-token budget left for its own tool calls: right after an exchange with several large results, noticeably less, a few tool calls fewer. When the latest exchange kept that way does not fit in the history's share of the budget, it is cut to 1,500 bytes a result as before rather than forgotten (#454)
- Two messages after reading a result, the chat could still doubt its own earlier answer, as in "my earlier count of 3 … weren't confirmed by the text I received", even with the shortened result saying the rest had been read. The model is now told, in its instructions rather than in the result, that earlier results are kept shortened, that its earlier answers were written from the results as they were sent, so a shortened result is no reason to doubt them, and to call the tool again when a question needs detail that is no longer there or is about the server now (#456)
- `watch.notify.on_incident: true` without `notify_on` sent no alert for a single container crash; only `notify_on: all` did. The default `notify_on: flapping` was applied before the file was read and outranked the booleans the file set. `config validate` and `doctor` now report the mode that was derived, and `config validate` warns when `on_incident` or `on_flapping` contradicts a `notify_on` set beside it, which is the one that decides, and when watch notifications are enabled but the booleans leave nothing to send (#453)
- With an `anthropic` model, an API that answered 529 overloaded dropped the message, and an alert went out without its wording. A 529, 500 or 503, or a 429 that says when to come back, is now asked again up to twice, after `retry-after` or a second, then two. A retry that would not leave the turn, or the alert's 20 seconds of wording, five seconds to answer in is not made, and a 400 is never retried (#452)
- After an answer cut at the model's length limit before it said anything, the next message failed with `anthropic answered 400` and so did every message after it until `/new`: the empty answer was remembered, and the API refuses an empty message. An answer with no words is no longer remembered (#452)
- Every 400 from an `anthropic` model said to send `/new`, though only a 400 about the conversation is helped by it: a thinking block whose signature no longer matches, or a conversation too long for the model. The advice is now given only for those (#452)
- `backup.retention.max_bytes` accepted `NaNGB`, `InfGB` and sizes of 8 EiB or more, which passed `config validate` and then turned into no limit at all. They are now refused as out of range, like a negative size (#448)
- `backup drill` could not find a Pi-hole that `homebutler install` had set up, and `backup drill --all` left it out without a word. The app is `pi-hole` and its compose service is `pihole`, which is the name a backup holds. Both names now work, and the result names the service (#449)
- A crash alert worded by a hosted model repeated the Why and Exit code lines printed just above it, and ended every time with a line saying container logs were not available and should be read on the server, under the alert's own Logs button. Wording an alert or a digest no longer carries that note. Those requests are offered no tools and read incidents without their logs, so the prompts now say log fields are left out on purpose and not to mention them. The model is also told which fact lines this alert shows, so it leaves those out and still uses anything else, such as a restart count on a container that is not flapping. The note stays in a conversation, where a question can need logs (#451)
- Asked "is the server ok?" right after a container crashed three times, the chat could open with "Yes" and only get to the crashes further down, in an answer that ran to a screen on a phone with backticks in it. The chat now leads with any incident, crash or warning the tools returned, keeps to a few lines unless you ask for more, and is told the message shows backticks as backticks (#451)
- The chat said the watcher was not running when it was. `alerts_history` said an empty list meant nothing was recording, but it only holds alert rules that fired, so a running watch with no rule triggered looks the same as none. And `doctor`'s "no service installed" finding said nothing was polling the watch list, which is untrue while `homebutler watch start` runs by hand. Both now say what they checked: `alerts_history` points to `watch_history` for incidents, and the finding says it looks only for homebutler's own user service, so a watch run by hand, under tmux, as a system unit or in a container is not seen and may not come back after a reboot (#451)

## [1.12.1](https://github.com/Higangssh/homebutler/compare/v1.12.0...v1.12.1) - 2026-12-12

**With a Claude model, the chat answered the first question and then failed every one after it, and outside UTC a restart loop was judged by a clock off by the time zone.**

### 🐛 Fixes

- With an `anthropic` model, the message after one whose answer read a long tool result failed with `anthropic answered 400 (invalid_request_error)`, and so did every message after it until `/new` or 15 idle minutes. The model's thinking signs everything the conversation held before it, and the chat remembers a tool result shorter than the model read it, so the signature no longer matched. An earlier answer is now remembered without its thinking, which the API accepts; its words and tool calls are kept as they came. A model API that refuses a request with a 400 now says to send `/new` (#444)
- Flapping was judged hours off on any machine not set to UTC. An incident's time is read back from its filename, which is written in local time, and it was read as UTC. East of UTC an incident stayed in the 10-minute acute window for the zone offset longer, so in Korea three crashes spread over nine hours were called a restart loop: the incident was marked flapping and an alert rule refused to restart the target. West of UTC a container crashing every minute never reached that window, so a restart loop was not called flapping and alert rules kept restarting it. Incidents already on disk read correctly after upgrading, as long as the machine's time zone has not changed since they were written; nothing needs rewriting (#443)
- A container that had been up or stopped for about a minute showed as `Running · Aboutam` in `docker list`, the dashboard, the TUI and the `docker_list` tool the MCP server and the chat's model read. Docker's "About a minute", "About an hour" and "Less than a second" now read `1m`, `1h` and `0s`, years read `2y`, a healthcheck result keeps its spaces (`Running · 5m (healthy)`, not `5m(healthy)`), and anything else is shown as docker wrote it (#445)

## [1.12.0](https://github.com/Higangssh/homebutler/compare/v1.11.0...v1.12.0) - 2026-12-07

**What homebutler finds reached you as one bare line, and doing anything about it meant opening a laptop; now a crash arrives in Telegram with what changed around it and a restart one tap away, the server answers questions in plain words, and nothing above `read` runs without your approval.**

`homebutler chat`, or `chat.enabled` inside `watch start`, with `chat.allowed_users`, `chat.max_risk`, an optional `chat.model` and `chat.digest.at`. See the [chat docs](https://docs.homebutler.dev/monitoring/chat).

Three things to check before upgrading. A CPU, memory or disk threshold is now reported only after it has held for a minute; set `alerts.sustain: 0s` to keep the old behaviour. A restart or stop homebutler performed is no longer an incident, a notification or a flapping restart. And plain Telegram, Slack, Discord, ntfy and Gotify notifications read differently, while the webhook payload is unchanged.

### ⚠️ Behavior changes

- **A CPU, memory or disk threshold is reported only once the new level has held for a minute, and so is its recovery.** `watch start` and `alerts --watch` used to send a critical alert on one sample over the threshold and a recovery on the next sample under it, so a build or a test run sent a pair of messages every time. The new optional `alerts.sustain`, `1m` by default, is how long a level has to hold, judged over every sample in that time: readings that stay at or above warning for the whole minute are reported at the lowest level they all reached, even while they flip between warning and critical, and a reported level comes down to the highest level every sample in the minute stayed under. A true sawtooth that drops back under warning within every minute, such as 100% and 50% on alternate samples, is never reported; set a shorter `sustain`, or `0s` to report every change at once as before. With an `--interval` longer than `sustain`, a change takes two samples. A report names a reading at the level it reports. Container state changes are reported as they were. `config validate` refuses a `sustain` that is not a duration (#434)
- **A restart or stop homebutler performed itself is no longer reported as a crash.** A `docker_restart` approved in the chat came back as a new incident ("SIGKILL … exit 137"), a flapping alert, an entry in the digest, and the watcher's "is restarting" and "recovered" lines. `docker.Restart` and `docker.Stop`, which the chat, MCP, the dashboard, `homebutler docker restart` and alert rules all go through, now record each action in `~/.homebutler/watch/deliberate/`, with when it started, when it returned and whether it worked. What the action itself did is not an incident, a notification or a flapping restart, in `watch start`, `watch check` and `alerts --watch`: the death of the run that was running when it began, as recorded then, once, while it ran, and the start it set. The death of the run a restart started, however soon after, a crash just before the action (in `watch check` as well: a restart is excused there only when the run it ended is the one the last check saw), a run that exits on its own during the action before docker signals it (the event monitor requires docker's `kill` of the run), a death after restarting a container that was stopped, paused or restarting in its policy's backoff, a second death, a restart that failed, and any restart the daemon's policy counted since the action are reported as before. The state watcher judges a stopped container by docker's record of the run that ended, so a stop homebutler performed stays quiet however late the next check is. A record excuses nothing after an hour (#434)
- **Plain notifications read differently.** The webhook payload is unchanged, `details` included. Telegram, Slack and Discord leave out the Action and Result lines when there is nothing in them, where they used to send `→ Action:` and `→ Result:` empty, and Discord, which refuses an empty field, now gets the event. A threshold event has a title instead of the resource key and severity word: `🔴 CPU at 91% (threshold 90%)` and `🟢 CPU back to 10%` instead of `⚠️ cpu critical` over `CPU 91.0% (threshold: 90%)`, and the terminal's column padding is no longer sent; a container is `web is restarting` and `web is running again`. ntfy and Gotify take the same title after `homebutler: `. Recoveries are marked 🟢 and critical events 🔴 on Telegram, and the Telegram text is escaped, so a name or detail containing `<`, `>` or `&` no longer makes Telegram refuse the message (#434)

### ✨ Features

- `homebutler chat` answers from Telegram, in a private chat with the bot `notify.telegram` already sends alerts with: `/status`, `/report`, `/changes` (what changed since the last saved report) and `/doctor`. `/report` and `/changes` never save a snapshot, so asking from a phone does not move the baseline the nightly report compares against. `watch start` runs the same chat when `chat.enabled` is `true`; a chat that cannot start, or stops on an error, is reported and the monitors run without it. It long-polls, so nothing new listens on the network, and link previews are off on everything it sends (#434)
- Only the Telegram user IDs in `chat.allowed_users` are answered, and only in a private chat: there is no default that lets anyone in, a chat enabled without them refuses to start, and `config validate` says so. Anyone else, any group or channel, and a message with no text get no reply at all, and what Telegram was holding when the chat started is skipped, so a command sent while homebutler was down does not come back as a proposal. `chat.max_risk`, `read` by default, is enforced by the same gate as `mcp --max-risk`. Above `read`, `/restart <container> [server]` and `/stop <container> [server]` are sent as a proposal naming the tool and its arguments, with Approve and Decline; it runs only when the person who asked approves it, in the chat it was proposed in, once, within 5 minutes, and `docker_stop` asks a second time. A server not in the config, a name the tool would refuse, and text with control or bidirectional formatting characters are refused before anything is proposed, so what is shown is what runs (#434)
- Every request is a line in `~/.homebutler/chat/audit.jsonl`, and nothing above `read` runs when its line cannot be written. The file is created `0600`, is never followed through a symbolic link or written through a hard link, takes back a line it could only partly write, flushes the line written before an approved call runs, rotates to `audit.jsonl.1` at 10 MB, and notes a stranger or a group at most once a minute without what they wrote. The bot token is never written to it or to the log. Its keys and words are documented for reading and are not frozen in 1.x (#434)
- With a `chat.model` block, a message that is not a command is answered by a model you choose, from what homebutler's own tools return: `anthropic`, `openai`, or `openai-compatible` for Ollama, llama.cpp or vLLM. The model is offered the tools `chat.max_risk` allows, runs reads itself, and can only propose anything above `read`, through the same approval `/restart` gets, one proposal per message; it is told what became of the proposal when the conversation continues. Unknown tools, invalid arguments and calls above `max_risk` are refused before anything is proposed. A message is capped at 8 tool calls, 150,000 tokens and 2 minutes, after which no tool starts; a chat remembers its last 10 exchanges for 15 idle minutes, leaves out the oldest when they would crowd the budget, and `/new` forgets them. Questions keep their line breaks, their script and the joiners ordinary writing uses; a proposal shows its arguments one per line, quoted, and refuses an argument the tool does not declare or one it could not show as it is, including characters that render as a blank. An approval's outcome waits for the model until a message carrying it is answered. A frontier model is recommended, because picking the right tool out of 45 is where smaller models slip. Without a `model` block nothing changes, except that when an Ollama answers on `127.0.0.1:11434` the chat says once how to use it, having asked it only for its version (#434)
- A hosted model is never sent raw container logs: `docker_logs` is not offered to it, `watch_history` and `incident_context` lose `include_logs`, and `logs`, `pre_logs` and `post_logs` are withheld from any result it is sent. A model counts as local, and may read them, with `local: true`, or as `openai-compatible` at `localhost` or a loopback, private or link-local address. `chat.model.api_key` is kept like `bot_token`, and is never in the log, the audit log, the chat or an error: a model API's error is reported by status and a documented error code only. Redirects from the model API are not followed, and `local: true` on an address that is not local is warned about at start. The audit log marks what a model did with `via`, `provider` and `model` (#434)
- Inside `watch start`, an incident `watch.notify` sends also reaches every allowed user as a chat message with what `incident_context` found around it, its note that a change may have come after the incident always shown as it came, and **Restart**, **Logs** and **Dismiss** buttons. `notify_on` and `cooldown` decide for the chat message as for the plain one. With a model configured, the model words the changes in a few lines from the same answer, offered no tools, and a hosted model gets it with every log field withheld by the same redaction its answers use; without one, or when the model does not answer within 20 seconds, the alert lists them. `incident_context` gets 15 seconds, after which the alert goes out without the changes and says so, and no new call starts while 8 are still hanging; up to 8 targets' alerts are put together at once, so a hung `docker` or a slow model does not hold up the rest, and one target's alerts arrive in the order they happened. **Restart** never runs anything: it opens a fresh `docker_restart` proposal with its own 5 minutes, bound to the person who tapped, so an alert read an hour later asks about the container as it is then. It is offered only on a Docker target that restarted and is not flapping, and only when `chat.max_risk` allows it; a recovery, a systemd unit and a pm2 app get **Dismiss** only. An alert's buttons answer only the person it was sent to, in their private chat, on that message, for a day, and do nothing after homebutler restarts (#434)
- One incident reaches the phone once: when `notify.telegram.chat_id` is one of `chat.allowed_users`, an incident the chat takes skips the plain Telegram line there, and every other channel gets its message as before. A `chat_id` that is a group, a channel or someone not on the list keeps the plain line, and so does an incident the chat could not take. An incident it took and could not get to that chat goes out as the plain line too: Telegram refused it after one wait of at most 30 seconds for `retry_after`, putting it together failed, or the chat stopped first, which hands it back at once even while a tool hangs. A plain line that then fails too is logged. With the chat off, notifications are sent exactly as before (#434)
- `chat.digest.at: "08:00"` sends every allowed user a digest once a day at that local time: what needs attention and what changed from `report`, which it never saves, the warnings and failures from `doctor`, and the incidents recorded since the last digest. A model words it when one is configured. The day's slot is written to `digest.json` next to the audit log, mode `0600`, before the digest goes out, so a restart never sends it twice; one more than an hour late is skipped, and days the chat was not running are not sent in a burst. `digest.json` is not read through a symbolic link or from anything but a regular file, it keeps the last 14 slots sent so a clock that jumps ahead and back never sends a day twice, and a recorded slot that has not come yet is logged and holds back nothing. Off without the block, and `config validate` refuses an `at` that is not a time of day (#434)
- The chat's messages are set for a phone, with Telegram's HTML formatting: an alert opens with a mark and a bold title such as `🔴 nextcloud crashed`, then `Why`, `Exit code` and `What changed around it` as headings over bulleted changes; the digest has `Needs attention`, `Changed` and `Incidents` sections; `/status`, `/report`, `/changes` and `/doctor` have bold headings and bulleted findings, and logs come in a fixed-width block, marked as a log so Telegram does not guess a language for it, that keeps their newest lines. A proposal shows the tool and each argument on a line of its own in monospace and names the person by their Telegram name and @username instead of their user ID, and an approved restart says `✅ Restarted nginx.` or `❌ Restart failed: …` instead of the raw JSON. Everything that did not come from homebutler, container names, logs, Telegram names and what a model wrote, is escaped, so it reads as typed and never as formatting; names are cut to 40 characters with characters that would not show as themselves escaped by code point, and only `b`, `i`, `code` and `pre` are written, the one attribute being a block's fixed language. A long message is cut at 4096 characters as Telegram counts them, after the formatting, never inside a tag (#434)
- When the chat covers `notify.telegram.chat_id`, the watcher's own "is restarting" line for a container on the docker watch list, and the "running again" that ends it, go to the other channels and not to Telegram, so a crash is the chat's one message on the phone. A container restarting itself is reported by the incident path, under `watch.notify`'s `notify_on` and `cooldown`: with `notify_on: flapping`, or inside the cooldown, those restarts are not on Telegram at all, and with `notify_on: incident` a crash loop reaches the phone once, as the alert for its first crash; `notify_on: all` adds the flapping alert. "exited", "dead", "paused", "created" and every other state that means a container stays down still go to Telegram, even when the chat has said the same, so a container down for good is never silent (#434)

### 🐛 Fixes

- An alert said "Nothing was compared around it." and then a note saying the same; the note is now the one line. The digest no longer says there is no report baseline twice, and the first digest says it covers the last 24 hours instead of naming a previous digest that was never sent (#434)
- Under **Needs attention** in the digest, warnings are no longer each marked ⚠️ under a heading that already says it; a failure keeps its 🔴 (#434)

## [1.11.0](https://github.com/Higangssh/homebutler/compare/v1.10.0...v1.11.0) - 2026-12-05

**The SSH library homebutler is built on stopped reading DSA keys and started skipping known_hosts lines it cannot parse, which would have let a host whose pinned line was corrupt be trusted again on first use; known_hosts stays as strict as it was, and `install status` answers in one state for an app with more than one service.**

Two things to check before upgrading. If `~/.ssh/known_hosts` still pins a server only with a DSA (`ssh-dss`) key, that server is refused with a message saying so instead of `SSH HOST KEY CHANGED`; check its fingerprint and run `homebutler trust <name> --reset`. And a server presenting a host certificate that lists no principals now fails to connect: reissue it with the host's name as a principal.

### ⚠️ Behavior changes

- **A host whose only lines in `~/.ssh/known_hosts` involve DSA (`ssh-dss`) is refused with its own message** (#432). That covers a DSA key, a DSA certificate, a certificate signed by a DSA authority, and a DSA `@cert-authority` line. golang.org/x/crypto 0.59 no longer reads DSA keys at all. Such a host used to be refused as `SSH HOST KEY CHANGED`, because the DSA key never matched the one the server presented. It now says known_hosts pins the host only with DSA, which homebutler can no longer check, and points to `homebutler trust <name> --reset` once you have checked the fingerprint. It is still never trusted on first use. A DSA line for some other host blocks nothing. A malformed DSA line, certificates included, still stops the file and names the line, as before. Keeping that pin takes a temporary copy of known_hosts; where none can be written, such as a container with a read-only root and no writable `$TMPDIR`, a known_hosts with a DSA line is refused and the message says to make `$TMPDIR` writable or remove the DSA lines. Without a DSA line, known_hosts is read where it is, as before
- **A host certificate with no principals is no longer accepted** (#432). golang.org/x/crypto 0.59 dropped the old rule that a certificate listing no principals is valid for every host. Under a `@cert-authority` line, a host whose certificate lists no principals now fails to connect with `ssh: principal "<host>" not in the set of valid principals`. Reissue the certificate with the host's name as a principal (`ssh-keygen -s ca -h -n <host> …`)

### 🐛 Fixes

- An app with more than one service got a warning instead of `Installation complete!` after a healthy install, `⚠️ Status: running` with a second `running` on the next line, and `install status`, `install_status` and the dashboard's install routes answered with one state per line. With one service exited and the rest up, it read as `running`, because compose leaves an exited container out of `ps` unless asked for all of them. The state is now `running` only when every service the app's compose file declares is running, `stopped` when none is up, and otherwise names the services that are not, as `worker exited`, or `worker missing` for one with no container; `install` also refuses such an app as already running, as it does a single-service one. Containers left by `docker compose run` and those of services the file no longer declares are not counted, so a finished setup command does not leave the app reading `exited`. An app with one service answers as before, except that a warning compose prints, such as an unset `${VAR}` in a compose file you edited, is no longer read as part of the state. Every app in the catalogue has one service today; this is for the ones that will not, and CONTRIBUTING now says every service in an entry is expected to stay running (#427)

## [1.10.0](https://github.com/Higangssh/homebutler/compare/v1.9.0...v1.10.0) - 2026-11-29

**The dashboard gave every card the same weight and left you to find what was wrong, and `watch check` inspected a docker target added with `--unit` by a name that was not its container; the dashboard now opens with what needs attention and follows the system theme, and `watch check` inspects the unit.**

Two things to check before upgrading. A docker target added with `--unit` is now reported and recorded under its unit by `watch check` and `watch_check`, the first check after upgrading sets a new baseline for it, and rolling back to 1.9.0 afterwards can report one spurious incident for each such target. And on the dashboard a running container's Restart and Stop, and a running guest's Reboot and Shut down, have moved behind the **⋯** button on its row; nothing in the API changed.

### ⚠️ Behavior changes

- **`watch check` inspects a docker target added with `--unit` by its unit, and records its incidents under the unit** (#419). It used to inspect the name `watch list` shows, which for such a target is not a container at all, so it either warned `no such container` on every run or checked a different container of that name; `watch start` already watched the unit. Incidents from `watch check` now carry the container's real name in `container` and in their ID, the same as the daemon's, so `watch check --json` and `watch_check` print the unit where they printed the listed name, and flapping counts both monitors' incidents for the container together. Targets that share a unit are inspected once and a restart of it is one incident, where it was one per target. The first check after upgrading sets a new baseline for such a target instead of comparing against the other container's state. Incidents an earlier `watch check` recorded under the listed name were about the container of that name, not the unit, and stay so: they are found by that name only. Rolling back to 1.9.0 afterwards is not clean: its first check compares the container of the listed name against the state this release recorded for the unit, and reports one spurious incident for each such target whose listed name is also a container
- `watch history --container` and `watch_history` given a docker target's listed name now also return the incidents recorded under its unit, where `watch start` has always recorded them and `watch check` now does, as `watch show --container` already did (#419). The name matches its target ignoring case, as the incident filter always has. An incident is counted under the unit only when a docker monitor could have recorded it: not a Proxmox incident, and not one that does not record its kind while a systemd or pm2 target has the unit's name, which `watch show --container` now skips too. When the watch list cannot be read, `watch history` says so on stderr and filters by the name alone; `watch_history` answers with a bare list, so it filters by the name alone without saying so

### ✨ Features

- The web dashboard follows the system's light or dark setting, and opens with what needs attention. A sentence at the top counts what the new **Needs attention** card lists: servers that are not answering or refused the connection, thresholds at warning or critical on the picked server, and a Proxmox endpoint or node that is not current, each in one sentence with the `homebutler trust` command where the host key is the problem. It says it is still checking until every card it counts has answered, lists a card that could not be read as not checked rather than as fine, counts every Proxmox endpoint and not only the one on screen, and when nothing needs you says so plainly and names what it checked. Stopped containers are not on it: the dashboard cannot tell one stopped on purpose from one that died, and the Report tab judges that against a snapshot. Every tab is restyled on one layout, and a running container's Restart and Stop, and a running guest's Reboot and Shut down, sit behind a **⋯** button on the row. The confirmations are the same three tiers, now a dialog, or a sheet from the bottom on a phone, and a refusal from the server is said inside it. Nothing in the API changed (#425)

### 🐛 Fixes

- A dashboard without a token showed **Wake** buttons and **Save a snapshot**, and both answered `no such endpoint`: without a token those routes are not registered. They are now offered only with a token, like every other action, and the card says how to get one (#425)
- A failed wake replaced the dashboard's whole Wake-on-LAN list with its error until the page was reloaded. The error is now said under the list, naming the device (#425)
- Removing a Wake-on-LAN device on the Config tab that the server refused said nothing: the device stayed on screen with no reason given. The refusal is now shown on the card (#425)
- A systemd unit that restarted and died again between two polls was recorded with `curr_started_at` set to the start of the run that died, so `incident_context` placed its window before the crash (#419). The monitor now also reads `ExecMainExitTimestamp`, and when the unit is anything but `active` or `reloading` (failed, inactive, or activating towards its next `Restart=` attempt) and its last exit is at or after its start, `curr_started_at` is empty. Incidents already recorded keep the value: nothing in them says when the run exited, and the error is at most one poll interval
- `watch show --container` and `incident_context` could warn that an incident file "could not be read" when they caught `watch start` writing it (#419). Incidents are now written to a temporary file and renamed into place, with the mode a new file got before (0644 under the umask) or the one the file already had. A temp file left by a crash mid-write is removed by the next save once it is an hour old

## [1.9.0](https://github.com/Higangssh/homebutler/compare/v1.8.0...v1.9.0) - 2026-11-25

**homebutler said what changed on a box, but not when a tag had moved to another image, when the machine itself needed attention, or what had changed around a container that just stopped; `report` and `doctor` now name the image under a tag, `doctor` reads certificates, pending updates and a pending reboot, and `incident_context` answers for a crash with the changes around it.**

Three things to check before upgrading. `doctor --strict` can exit 1 on a machine that passed before: a pending reboot, a pending security update, a failed package check, or a Proxmox certificate that has expired, is not yet valid, does not name the host or expires within 14 days now each raise a finding that `--strict` counts. `doctor` findings can carry a fourth severity, `info`, and `summary` an `info` count; `status` and the `--strict` exit code never count it. And `doctor` now asks the registry of each running container's image about its tag, an anonymous `HEAD`, which Docker Hub does not count as a pull, plus a `GET` of a multi-arch index only when Docker cannot say how the image was pulled, caching the answer in `~/.homebutler/registry/digests.json`; `doctor.image_updates.enabled: false` turns it off, per machine. `incident_context` against a `server` needs that server on this release.

### ⚠️ Behavior changes

- **`doctor --strict` can now exit 1 on a machine that passed before** (#417). On Debian, Ubuntu, and RHEL-family systems with `needs-restarting`: while a reboot is pending, while a security update is pending, or when `apt-get --simulate` or `dnf -C check-update` fails. On any machine with a Proxmox endpoint, which is checked without being listed: its certificate has expired, starts in the future, does not name the host (not checked for a `fingerprint` pin or `insecure: true` alone), or expires within 14 days, or the certificate cannot be read while the API answers. Nothing else new warns: a stale package list, held packages, an empty dnf cache, and a system with no apt or dnf are said in a `pass`. `✅ No obvious issues found`, and its `overall` finding in `--json`, no longer appears, because the update check always adds a finding of its own; a script that looked for it should read `status` instead
- **`doctor` findings can carry a new severity, `info`, and `summary` a new count, `info`** (#412). A script that switches on `severity` meets a fourth word; one that reads `status`, or `doctor --strict`'s exit code, sees no change, because `info` never sets the status. The dashboard lists info findings between warnings and passes and counts them as `to know about`
- **`doctor` asks registries about running images, and writes one file** (#412). For each running container's tag it sends an anonymous `HEAD` to that image's registry (Docker Hub, ghcr.io, or whichever the reference names), plus the anonymous token request those registries ask for first. For a container behind a multi-arch tag it may also `GET` the tag's index, which Docker Hub counts as a pull, unless Docker says the image was pulled as an index. It keeps the answers in `~/.homebutler/registry/digests.json`. It is on by default; `doctor.image_updates.enabled: false` turns it off. That setting is per machine: under `--server` the check runs on the server, so the server's config decides. A machine with no route to the registry adds at most ten seconds to the run and says which containers it could not check. `doctor --no-save` reads the cache without writing it; read-only MCP passes it, here and to a server, and asks a server whose homebutler predates the flag again without it, since such a server has no image check and writes no cache. Without a cache to read, `--no-save` asks about a behind container on every run

### ✨ Features

- `doctor` says when a running container's tag names a different image in its registry than the one it runs (#412): `web: nginx:1.27 now names a different image in the registry`, with the digest the tag names upstream and the one the container was pulled as. It says different, not newer: a tag moved back looks the same. A multi-arch tag is compared by its index digest, which is what Docker records on pull, and an image pulled by one platform's digest is matched against the index's manifests, so neither looks changed when it is not. A cached answer that disagrees with what runs is asked again first, so pulling the update inside the cache window does not leave a stale line; once a fresh answer has disagreed with the image running, it is not asked again until it expires. Containers pinned by digest, images built on the machine, images whose origin Docker before 29.2 does not report under the containerd store, and registries that want credentials, answer `429` or do not answer are listed under `N running container(s) not checked against their registry` with a reason each. Answers are reused for `doctor.image_updates.cache_ttl`, six hours by default, held to 5 minutes to 7 days. Nothing is pulled or restarted
- `report` says when a recreated container came back on a different image under the same tag (#411). After `docker compose pull && up -d` with `nginx:latest` in the compose file, `docker ps` prints `nginx:latest` before and after, so the line said `replaced: web — recreated, 7d4a91f0aa11 → 91be0322bb22` and nothing about the image. It is still `replaced`, and now reads `replaced: web — recreated, 7d4a91f0aa11 → 91be0322bb22, image 605c77e624dd → 1a2b3c4d5e6f under nginx:latest`. Snapshots record each container's image ID under `image_ids`, read with one `docker inspect` per run; containers it does not answer for are compared by tag as before, and `warnings` names them. The first report after upgrading compares against a snapshot without image IDs, so its lines are the ones the last release wrote
- `doctor` checks TLS certificates: a new `certificates:` list of `host:port` entries, plus every configured Proxmox endpoint without being listed (#417). A chain with any certificate expired or not yet valid, or a leaf that does not name the host it was reached by, is `❌ [exposure]`; inside 14 days is `⚠️`; the rest share one `✅` line with the days each has left. It does not judge the issuer, so a self-signed Proxmox certificate in date passes. A Proxmox endpoint pinned with `fingerprint`, or `insecure: true` without `ca_file`, is one homebutler's client does not verify, so its name is not checked and an expired certificate there is `⚠️` about other clients. Each endpoint gets 5 seconds, a single failed connection is retried inside them, and up to 8 are dialled at once. With no list and no Proxmox endpoint, nothing is reported. `config validate` refuses an entry that is a URL or not `host:port`
- `doctor` counts pending updates the way the package manager already knows them, without root and without the network (#417). On Debian and Ubuntu it reads `apt-get --simulate dist-upgrade`, counting a suite ending in `-security` as security and naming held or phased packages; on Fedora and RHEL `dnf -C check-update`, `dnf -C updateinfo list --security` and `needs-restarting -r` where that is installed. It never runs `apt update`, and the count says how old the list is, from `update-success-stamp` where it exists. A `/var/run/reboot-required` is `⚠️ A reboot is pending`, with the local date and the packages that asked for it. dnf is not strictly read-only: dnf4 writes logs to `/var/tmp/dnf-<user>-*` and dnf5 as root rebuilds its `.solv` files, and as a user that is not root dnf5 would copy about 100 MB into `~/.cache/libdnf5`, so doctor does not count there and says so. On macOS, Windows, inside the container image, or on Linux with neither apt nor dnf, it says `✅ Pending updates are not read on <system>`. Under `--server` it runs on that server, against its packages
- the MCP tool `incident_context` answers "why did this container stop" with one call (#414). Given an incident ID, or a target as `watch_list` names it for its latest incident, it returns the incident as `watch_history` does, the report changes between the last snapshot before it and the first one after it, and those changes split into `about_target` and `other_changes`. The window is placed at the restart (`curr_started_at`) when the incident has one earlier than `detected_at`, because `watch check` stamps the time it ran, which can be after a report that already saw the restarted container; `anchored_on` says which. Two snapshots bracket the incident without ordering what changed between them, so `note` says on every comparison that a change may have come after it. A port is the container's when the snapshot attributed it to that container, so `new: :8001/tcp — now docker-proxy` lands under the container that published it, and `paperless-db` is not taken for `paperless`. Changes are tied to a target only when the incident is known to be a Docker container's; otherwise `unattributed` says why and everything is in `other_changes`. When no report has run since, the comparison runs to the current state, read and not saved, and `after_is_current` and `note` say so; inside a container it is not read. With no snapshot before the incident, it comes back alone with `compared: false` and a `note` that tells pruned snapshots from none. It is classed `read` and offered under `--max-risk read`. On the command line it is `watch show --context` (`--logs` adds the logs), and `watch show --container <name>` shows a target's latest incident; `incident_context` with a `server` runs `watch show --context` there, so the server needs this release
- incidents record the kind of monitor that wrote them, as `kind` (`docker`, `systemd` or `pm2`) in `watch_history`, `watch history --json`, `watch check --json` and the incident files (#414). The watch list cannot say after the fact: it allows a docker and a systemd target of the same name, and a target can be removed. Left out for Proxmox incidents and for incidents recorded before this release

### 🐛 Fixes

- A systemd unit that failed and stayed failed was recorded with `curr_started_at` set to the start of the run that died, the same as `prev_started_at`, so the incident read as if the unit had started again (#414). `curr_started_at` is now empty when the start did not change. Incidents already recorded keep the old value; `incident_context` ignores a `curr_started_at` equal to `prev_started_at`
- `watch show <id>` named an incident file by its full path, home directory included, when it could not be read; the error now names the incident and the reason (#414)
- A report taken between `docker compose pull` and `up -d` saw the container's image as a bare ID, because the pull had moved the tag off it, and the next report called the recreate `… 73aaf090f3d8 → nginx:latest`. With image IDs on both sides it now reads as the same update as above (#411)
- `watch --help`, `watch list`, `watch remove` and `watch check` described a Docker-only tracker; the help now names systemd units and PM2 apps where the command handles them, and `check --help` says it checks Docker targets only (#410)

### 📚 Documentation

- The README said an `image` line comes from pulling a new tag. Pulling and recreating is a `replaced`; `image` is what a pull leaves behind when it moves the tag off a container that is still running, so Docker names that container's image by ID. The README, `docs/report.md`, the docs site and the agent skill now say so (#411)

## [1.8.0](https://github.com/Higangssh/homebutler/compare/v1.7.0...v1.8.0) - 2026-11-11

**An answer about a server could describe the wrong machine, come back in another shape, or not come back at all, and answering `n` to `trust --reset` left a server with no host key, so the next connection trusted whatever answered; an answer now describes the machine it names or says why it cannot, comes in the shape it has for this machine, and `--reset` keeps the old key until the new one is accepted.**

Four things to check before upgrading. On the container image, a `local: true` server is refused wherever its readings would have been the container's: the dashboard routes that read this machine answer `501`, and `--all` and `--server` exit 1 for `status`, `alerts`, `ports`, `processes`, `report`, `doctor` and `network scan`, so a Homepage widget pointed at `/api/report` or a cron job running `status --all` over such a config gets an error where it got the container's numbers. A script that read a server's answer in its remote shape gets the local one: `open_ports` with a `server` and `/api/ports?server=<name>` answer `{"ports": […]}`, `/api/processes?server=<name>` answers the bare list, and `watch add`, `watch remove` and a `watch check` with nothing to check print JSON under `--json`. `watch_add` with a `unit` fails against a server on 1.7.0 or older instead of watching the wrong name, so upgrade the servers or leave `unit` out. And under `--server`, a command that printed its result and then failed, such as `backup drill` or `doctor --strict`, now prints that result on stdout before it exits 1, and the server's stderr goes to stderr instead of into stdout; over MCP, `backup_drill` and `notify_test` answer with the failed result instead of an error. The `trust` fix needs only the machine `trust` runs on upgraded, and a `@cert-authority` line that holds a server's old key is still neither removed nor reported.

### ⚠️ Behavior changes

- **Inside a container, every dashboard route that reads this machine refuses as `GET /api/status` does** (#400). `GET /api/servers/<name>/status` for a server marked `local: true` answered 200 with the container's own CPU, memory and disks as that server's, while `/api/status` refused the same reading. `/api/processes`, `/api/alerts`, `/api/ports`, `GET /api/report`, `POST /api/report/snapshot` and `/api/doctor`, with no `server` or with one marked `local: true`, did the same, and `report` and `doctor` put the server's name on them. Each now answers `501` with `{"error":"homebutler is running in a container, which cannot see the machine it is on. …"}`, the body `/api/status` gives. A Homepage widget or script pointed at `/api/report` on the container image gets that error instead of a report about the container; point it at `?server=<name>` for a server reached over SSH, which works as before. The docker routes, which reach whatever daemon the mounted socket leads to, are unchanged. Nothing changes outside a container
- **The dashboard opens on a server it can read, and the Report tab follows the server picker** (#400). In the image, a config with only SSH servers left the picker empty, so the Dashboard tab showed the refusal in four cards, and the Report tab asked about the container and showed nothing but the refusal, Doctor and **Save a snapshot** included. The dashboard now opens on the local server when it can be read and otherwise on the first one that can; a `local: true` server in the image is still listed, as `(local, not visible from this container)`. The picker shows on the Report tab too, and the report, the doctor findings and **Save a snapshot** are for the server it names, so saving from the Report tab with an SSH server picked saves the snapshot on that server. A report or doctor reading that fails is shown in its own section and the rest of the tab stays. `GET /api/servers` gives each server a `visible` field, `false` only for a `local: true` server inside a container
- **Inside a container, `--all` and `--server` refuse a `local: true` server for `status`, `alerts`, `ports`, `processes`, `report`, `doctor` and `network scan`** (#400). `status --all` printed the container's readings on that server's line and `status --server <name>` printed them as its own. The `--all` line is now `❌` with the same sentence, and so the run exits 1 as any failed server does; `--server` exits 1 with it. The SSH servers in the same run are still asked. `docker list`, `docker stats` and `backup list` are unchanged, and so is a command run with neither flag
- **`/api/processes?server=<name>` and `/api/ports?server=<name>` answer in the shape the same route gives for this machine** (#402, #403). `/api/processes` for an SSH server was `processes --json`'s `{"processes": […], "total": n}` where the local route is the list on its own, and `/api/ports` for one was `ports --json`'s bare list where the local route is `{"ports": […]}`. A script that read either the remote way gets the local shape now, and a remote answer in neither shape is a 502 rather than passed on. `processes --json` and `ports --json` are unchanged, and so are both routes for this machine
- **The MCP tool `open_ports` answers `{"ports": […]}` when given a `server`, as it does without one** (#403). For a server it passed on `ports --json`'s bare list, in every release since the MCP server was added, while the answer `docs/compatibility.md` freezes for the tool is `ports.Result`. This is a fix toward that documented contract: a client that read the bare list for a server gets the object now, the same one it gets for this machine. The MCP tool `processes`, given a server running a homebutler older than 0.12.0, which printed the list without a total, refuses it with a request to upgrade instead of passing it on in another shape; the dashboard's `/api/processes?server=<name>` still reads that list
- **`watch add --json` and `watch remove --json` print `{"container", "kind", "added"}` and `{"container", "removed"}`, and `watch check --json` prints `{"checked": 0}` when nothing is watched** (#403). Each printed a sentence even under `--json`. A script that matched on that sentence under `--json` gets JSON now; without `--json` the sentences are unchanged
- **The MCP tool `watch_add` with a `unit`, pointed at a server on 1.7.0 or older, fails instead of adding the target under the wrong name** (#404). The unit is now sent as `watch add --unit`, which those releases do not have, so the server refuses the flag before touching its watch list and the error names the server's version and the flag it lacks. Upgrade the server, or leave `unit` out, which works as before against any release. `backup_create` with `exclude` does the same against a server older than 0.40.0, where it archived the paths it was told to leave out
- **`watch add` and the MCP tool `watch_add` refuse a name or unit that starts with `-`, and `watch_add` without a server refuses the names `watch add` already did** (#404). Both are passed to `docker`, `systemctl`, `journalctl` and `pm2` as an argument, where a leading `-` is an option: a unit of `--help` became `systemctl restart --help`, which exits 0 and was counted as a restart. `watch_add` for this machine stored any `container` and `unit` it was given, spaces, slashes and `;` included, while the same call naming a server was refused there; it now refuses them with `invalid name` or `invalid unit`, as `watch add` does. Only adding is checked: a target already on a watch list keeps working, and `watch remove` still takes it off
- **The MCP tools `backup_drill` and `notify_test` given a `server` answer with the `DrillResult` or the per-channel results when a drill fails or a channel does not send, as they do without one** (#405). The server's command exits 1 in both cases, and that made the call an error whose message had the JSON pasted into it, so an agent was told the call failed instead of which step broke or which channel. An agent that took that error to mean the drill failed should read `passed`, or each `sent`, as it already does for this machine. A failing exit is an answer only for these two tools, and only when the document says the same failure; anything else, a connection that failed, a missing binary, output that is not JSON, stays an error with the server's stderr in it
- **`--server` passes on what the command printed before it failed, and keeps the server's stderr on stderr** (#405). `backup drill <app> --server <name> --json`, `notify test` and `doctor --strict` printed nothing on stdout when the result was a failure, and exited 1 with the result inside a `remote command failed … homebutler deploy` message. They now print the result and exit 1 with the server's own sentence, such as `[rpi5] vaultwarden did not come back from the backup`, as running the command there does, with any warning it printed before that sentence on its own line above it; a server that printed its answer and no sentence exits 1 with `[rpi5] exited with status N`. What a server printed on stderr beside a successful answer, such as a deprecation warning, used to be printed into stdout ahead of the JSON; it now goes to stderr

### 🔐 Security

- `trust <server> --reset` deleted the server's `known_hosts` entry before it showed the new fingerprint, so answering `n` left no key at all (#401). `--reset` is what the host-key-changed error tells you to run, and answering no is how you say the new fingerprint is not the one you expected; the next key-authenticated connection then found nothing recorded and trusted whatever answered, which is exactly what the old key was there to stop. A host that could not be reached lost its entry the same way. The old entries are now replaced only after a `y`, in one write that swaps the file whole; answering `n`, giving no answer, pressing Ctrl-C at the prompt, or failing to connect leaves `known_hosts` byte for byte as it was. The prompt under `--reset` now says it will replace the keys, and the command reports `host key for <server> replaced in known_hosts`. There is no non-interactive way to reset trust: `trust` has no `--yes`, and neither MCP nor the dashboard exposes it
- `trust <server> --reset` said `replaced` while the old key was still trusted beside the new one (#401). Only entries written exactly as `host` or `[host]:port` were removed, so the hashed names OpenSSH records by default on Debian and Ubuntu (`|1|…`, from `HashKnownHosts yes`) and `[host]:22` kept the old key, and a connection went on accepting either. Those are now removed too, matched the way a connection matches them. A wildcard line such as `192.168.0.* ssh-ed25519 …` that still accepts the old key is someone's own rule for many hosts, so it is left as it was: the new key is recorded, and the command names the line and exits 1 instead of reporting the key replaced. `@revoked` lines are never removed. A `@cert-authority` line that holds the server's old host key is neither rewritten nor detected: it goes on accepting that key, and the command still reports it replaced. A `known_hosts` with a line that cannot be parsed is left as it was, and the error names the file and the line. A `known_hosts` that is a symlink to a file that does not exist yet is written through to where it points, where it was replaced by a regular file; if the directory it points into is missing, or the chain is longer than 40 links, the command fails and leaves the link alone

### 🐛 Fixes

- the dashboard's Top Processes card showed only its header for an SSH server, and its Network Ports card showed nothing for this machine, not even "No open ports detected" (#402). Each card read one shape and its route answered the other for one kind of server, which the demo did not, so nothing caught it. The ports card has been blank for this machine since 0.11.2
- the MCP tools `watch_add` and `watch_remove` failed with `invalid JSON from remote` for every server, after the remote had already changed its watch list, and `watch_check` failed the same way for a server watching nothing (#403). The remote's `--json` printed a sentence. They now answer as they do locally, from a remote on this release or on an older one, whose sentences are read as the outcome they report
- the MCP tools `watch_add` and `backup_create`, given a `server`, dropped `unit` and `exclude` and reported success (#404). A systemd unit or PM2 app added as `web` with `unit: nginx.service` was watched as `web`, a unit that is not there, and a backup told to leave out `/mnt/media` archived it. Both are now sent, and `watch add` takes the unit as `--unit`, which it did not have. Every other argument of the 26 tools that take a server already reached it, and a test now fails for an argument that does not, unless it is marked local-only with a reason. An `exclude` path with a comma in it arrives as one path
- a server's stderr was read as part of its answer, so a warning printed beside the JSON broke it (#405). A server that still had `~/.homebutler/alerts.yaml` made `notify_test` fail with `invalid JSON from remote`, after the test message had gone out, and a drill whose record could not be saved did the same to `backup_drill`. The MCP server, the dashboard, `--all` and the TUI now read only stdout as the answer, and stderr is still in the error when the command fails

### 📚 Documentation

- `docs/docker.md` lists the dashboard routes and the `--all` and `--server` commands that refuse a `local: true` server inside a container, and says the image's dashboard opens on a server it can read; `docs/web-dashboard.md` says the Report tab and **Save a snapshot** are for the server picked in the header (#400)
- the README shows `watch add --kind systemd web --unit nginx.service`, a target listed under one name and checked under another (#404)

## [1.7.0](https://github.com/Higangssh/homebutler/compare/v1.6.0...v1.7.0) - 2026-11-10

**Windows had nothing to install — `npm install -g homebutler` asked for a zip no release had ever carried — and a script was told the opposite of what happened: `status --all` exited 0 after a server could not be reached, and `upgrade` from a `go install` build exited 1 on every run; each release now carries a Windows zip and Claude Desktop extension, and `--all` and `upgrade` exit with what they printed.**

Three things to check before upgrading. A cron job or script that runs `--all` now exits 1 when any server could not be asked or its command failed there, and that includes a server that can never run the command, such as one without Docker under `docker list --all`. `upgrade` from a `dev` build exits 0 again, and in `--json` the local binary's `status` is the new value `"skipped"`, not `"error"`. The Windows extension was run from its unpacked files on Windows 11 on Arm but has not been installed in Claude Desktop itself, and like the macOS and Linux bundles it is not signed; Homebrew and the container image stay macOS and Linux only.

### ⚠️ Behavior changes

- **`--all` exits 1 when any server could not be asked or its command failed there** (#397). `status --all`, `alerts --all`, `docker list --all` and the rest printed a `❌` line for that server and exited 0, so `homebutler status --all && …` went on as if every server had answered. Every server is still asked and printed, and the `--json` output is unchanged; the command then fails with `status failed on 1 of 2 servers: nas`. A server that answered with something this version cannot summarise, printed with `⚠️`, does not count, because it did answer and its JSON is passed through whole. `doctor --strict --all` still gives its own single verdict, which already counted an unreachable server, and is not reported twice. A cron job or script that ran `--all` against a fleet with a server that is often off now sees that as a failure. So does one that runs `--all` over a server that can never run the command: a server without Docker makes `docker list --all` and `docker stats --all` exit 1 every time, and on Windows a `local: true` server does the same to `ports --all` and `processes --all`, so a cron job over such a fleet now fails on every run
- **`upgrade` run from a `dev` build exits 0** again, undoing what 1.6.0 did to it (#397). A binary from `go install` or `go build` reports its version as `dev`, and upgrade rightly will not replace the local binary when it is one, but it called that `✗ running dev build — upgrade from release builds only` and exited 1, so `upgrade` from such a binary failed on every run even when every remote server was upgraded. The local line is now ``─ dev build, left as it is: upgrade does not replace the binary it runs from when that is a dev build. Update it with `go install github.com/Higangssh/homebutler@latest`, or rebuild it from your checkout``, and the summary counts it as `1 skipped`. In `--json` its `status` is the new value `"skipped"` instead of `"error"`, with `new_version` `"dev"`; a script that matched on the old status should accept the new one. Only the local binary is skipped: a remote server running a `dev` build is still replaced with the release, as before, and a remote server that fails still exits 1

### ✨ Features

- each release carries Windows builds for x64 and Arm: `homebutler_<version>_windows_amd64.zip` and `_windows_arm64.zip` with `homebutler.exe` inside, and a Claude Desktop extension for each, `homebutler_<version>_windows_amd64.mcpb` and `_windows_arm64.mcpb` (#394). The extension starts `server\homebutler.exe mcp` at the **Highest tool risk** it is set to, `read` unless raised, with the `PATH` Windows gives Claude Desktop rather than the Unix one the macOS and Linux bundles set, so `ssh.exe` and `docker` are found where Windows finds them. `npm install -g homebutler` on Windows now installs, where it failed on a missing archive and would then have failed on `unzip`, which Windows does not have; it extracts with Windows' own `tar.exe`, so it needs Windows 10 1803 or later, and on an older one names the zip to download by hand. `homebutler upgrade` on Windows fetches the `.zip`, and leaves the previous binary beside the new one as `homebutler.exe.bak`, because Windows does not delete a program that is running; the next upgrade replaces it. On Windows, `status` and what is built on it read the machine, and `ports` and `processes` still refuse. Homebrew and the container image are unchanged, macOS and Linux only

### 🐛 Fixes

- `backup drill --all --server <name>` failed on the server with `accepts 1 arg(s), received 0` (#396). The drill's own `--all`, which drills every app in the archive, was taken off the command line along with the global `--all` before it was sent, so the server was asked for `backup drill` with neither an app nor `--all`. A command's own `--all`, in any of its `--all`, `--all=true` and `--all=false` forms, is now sent on; the global one is still taken off

### 📚 Documentation

- the README says which Windows zip to download and that the npm package needs Windows 10 1803 or later, and the README and `docs/mcp-server.md` list the two Windows extensions (#394)
- `docs/multi-server.md` says that `--all` exits 1 after printing every server when one failed, and that `upgrade` leaves a local `dev` build alone and still upgrades the servers (#397)
- `docs/mcp-server.md` installs the skill from `skills/SKILL.md` as `/homebutler`, and OpenClaw from `@higangssh/homebutler`, instead of the retired `homeserver` slug (#395)

## [1.6.0](https://github.com/Higangssh/homebutler/compare/v1.5.0...v1.6.0) - 2026-11-09

**A command given `--server` or `--all` could act on the wrong machine — `install jellyfin --server rpi5` installed jellyfin here and `docker restart nginx --all` restarted it on every Pi — and `deploy`, `alerts --all` and a build for Windows could report a success or a reading nobody had measured; each now refuses, fails, or reads the real number.**

Three things to check before upgrading. A script or MCP client config that passes `--server` or `--all` to a command that cannot use them, such as `inventory` or `install`, now gets an error instead of a local answer. `--all` with a command that changes a machine, such as `docker restart`, `backup` or `wake`, is refused; name one server with `--server`. And `deploy` and `upgrade` exit 1 when any server failed, which includes `upgrade` from a `dev` build. No Windows archive is published yet, so the Windows readings matter only to someone building homebutler for Windows themselves.

### ⚠️ Behavior changes

- **Commands that cannot reach another server refuse `--server` and `--all` instead of running here** (#388). The two flags are global, and only the commands built to route remotely ever looked at them, so `install jellyfin --server rpi5` installed jellyfin on this machine and `inventory scan --server rpi5 --json` answered with this machine's `server_name`. `install` and its subcommands, `inventory`, `config validate`, `alerts init`, `alerts history`, `alerts test-notify`, `notify test`, `watch`, `serve`, `mcp`, `init`, `trust`, `proxmox` and `version` now exit 1 before doing anything, naming the command and the flag: `install runs on this machine only; --server is not supported`. A script or MCP client config that passed either flag to one of them, and got a local answer, now gets that error; drop the flag. `upgrade --server` is refused too, because it upgraded every remote server while naming one; `upgrade --all` still works. `backup drill --all`, which drills every app in one archive, is drill's own flag and is unaffected. Nothing changes for the commands that already honoured the flags, or in any JSON output
- **`--all` refuses the commands it cannot summarise** (#386). `docker restart`, `docker stop`, `backup`, `restore` and `wake` with `--all` were refused by the local server and sent to every SSH server, so `docker restart nginx --all` restarted it on each Pi while printing `(parse error)` for them. `docker logs`, `docker top` and `docker inspect` went the same way, and `alerts --watch --all` hung waiting on SSH servers that never answer, because a watch never returns. They now fail before any server is asked, with the list of what `--all` runs. Name one server with `--server` instead
- **`deploy` and `upgrade` exit non-zero when any server failed** (#391). Both printed a `✗` for a server they could not reach or install on and then exited 0, so a script that deployed and went on to use the server never found out. Every server is still tried and printed, and the `--json` output is unchanged; the command then fails with `deploy failed on 1 of 2 servers: rpi5` or `upgrade failed on 1 of 3 targets: rpi5`. `upgrade` counts the local machine as a target, so `upgrade` from a `dev` build, which refuses to replace itself, now exits 1. A binary `deploy` uploaded that then failed to run on the server was printed with a `✓`; it is now a `✗` and a failure
- **`processes`, `report`, `docker stats`, `backup list` and `network scan` now answer for a `local: true` server under `--all`**, where it said `not supported with --all` (#386). `report --all` therefore saves a snapshot on the local server too, as it already did on each SSH one; `--no-save` compares without saving
- **`GET /api/ports` answers a failed read with a 500 and the reason, not a 200 with `[]`** (#384). On Windows, or on a Linux host without `ss`, the dashboard's ports card said "No open ports detected" about a machine nobody had looked at. It now shows the collector's error, as the processes card already did. A successful answer is unchanged
- **the local server's `alerts --all` reading uses the `alerts:` thresholds in the config**, as `alerts` does, rather than a fixed 90/85/90 (#386). The `threshold` in its `--json --all` entry changes for anyone who set their own. Its `ports` entry now names the `container` publishing a port, as `ports --json` does
- **`doctor --strict --all` exits non-zero when any server did not pass**, naming them, including one that could not be reached or read (#386). `--strict` is no longer sent to each server, where a warning made that server's line `remote command failed` with its JSON dumped into the error
- **`status` and everything built on it refuse a platform they cannot read** (#384). Outside Linux, macOS and Windows, `status`, `alerts`, `report`, `doctor`, `inventory`, the TUI and the dashboard's status answered with 0% CPU, 0 GB of memory and no disks; they now fail with `unsupported OS: <name>`, the error `ports` gives. No release is built for such a platform

### 🐛 Fixes

- `--all` without `--json` printed `(parse error)` for every SSH server, because the remote was asked for text and the line was read as JSON (#386). Each server is now asked for JSON whatever the user passed, and `--json --all` prints the same envelope as before
- `alerts --all` showed a `local: true` server at 0% CPU, memory and disk, because every answer was printed as if it were `status`, while each SSH server printed `(parse error)` (#386). Each command `--all` runs now has its own line — `alerts` gives the worst level and the readings beside it, `docker list` counts running and stopped containers, `report` counts what needs attention and what changed — and a reading the answer did not carry is a `-`, never `0%`
- `--all=true`, `--server=<name>` and `--config=<path>` were passed on to each SSH server, which then fanned out again from its own config or looked for a server named after itself (#386). The `=` forms are now taken off like the spaced ones
- `deploy --local <path>` with a path that does not exist connected to the server and could create `~/.local/bin` there before finding out (#391). The file is now read before the server is contacted
- `status` built for Windows printed 0.0% CPU, 0.0 / 0.0 GB of memory, no disks and an unknown uptime, and `alerts`, `report`, `doctor`, `inventory_scan` and the dashboard passed those on as a healthy, idle machine (#384). It now reads them from Windows: memory from `GlobalMemoryStatusEx`, CPU from `GetSystemTimes` over the same one-second window Linux uses, uptime from `GetTickCount64`, and each fixed drive from `GetDiskFreeSpaceEx`, reported with its root, such as `C:\`, as the mount. A `subst` letter is left out rather than listed as a second disk with the numbers of the drive it points into, which would also have alerted once per letter on one full disk. `ports` and `processes` still refuse on Windows, as they did
- a server's `key: ~\.ssh\id_ed25519` passed `config validate` on Windows and then failed to load when connecting, because only `~/` was expanded (#384)

### 📚 Documentation

- `docs/multi-server.md` says which commands take `--server` and `--all`, what `--all` runs and prints for each, and that everything else refuses them (#386, #388)
- `docs/configuration.md` says where homebutler looks for its config, keys and `known_hosts` on Windows, and how to quote a Windows path in YAML (#384)

## [1.5.0](https://github.com/Higangssh/homebutler/compare/v1.4.0...v1.5.0) - 2026-11-09

**Getting homebutler into Claude Desktop meant hand-editing its JSON config and having Node or homebutler installed first, and the dashboard container would not start until its token was written into a mounted config file or onto a command line `ps` shows; now the first is one file to open and the second is `-e HOMEBUTLER_TOKEN=…`.**

Each has an edge. The extension starts in read mode, and read mode never saves a report snapshot, so on its own it never reports a change: it compares against snapshots that `homebutler report` or cron saved outside it, or it needs **Highest tool risk** raised to `write`. There is one bundle per platform for macOS and Linux, none for Windows, and the bundles are not signed. `HOMEBUTLER_TOKEN` is the last place `serve` looks for a token, after `--token` and `web.token`, and `docker inspect` shows it. Editing settings from the dashboard still needs a mounted `config.yaml`. Inside a container, `homebutler mcp` now refuses to describe the machine it runs on rather than describing the container, and polling a remote report from Homepage no longer moves that server's baseline.

### ⚠️ Behavior changes

- **Inside a container, `homebutler mcp` refuses a local call to the tools that read the machine it runs on** (#373). `system_status`, `open_ports`, `processes`, `network_scan`, `alerts`, `inventory_scan`, `inventory_export`, `report` and `doctor`, called without `server` or with a server marked `local: true`, answered with the container's own `/proc` and sockets, and with a config mounted they put the local machine's name on those numbers. They now return an error with the sentence the dashboard already shows: `homebutler is running in a container, which cannot see the machine it is on.` An agent that relied on those calls gets the error instead of readings that were never about the host. The same calls pointed at a server reached over SSH work as before, and nothing changes outside a container. Tool names, parameters, risk classes and result fields are unchanged. The descriptions of `system_status`, `network_scan` and `inventory_export`, and of the `server` parameter on the tools that take one, now say that a local call is refused inside a container
- **The image sets `HOMEBUTLER_CONTAINER=1`** (#373). homebutler recognised a container by `/.dockerenv` or `/run/.containerenv`, and containerd-only runtimes write neither: Kubernetes without dockershim, nerdctl, some k3s. There, the image answered local MCP calls and the dashboard's status with the container's own numbers, and served the dashboard on `0.0.0.0` with no token. On those runtimes it now refuses both, as it always has under Docker and Podman, so a deployment that started without a token there stops starting until it is given one. Under Docker and Podman nothing changes
- **`serve` reads `HOMEBUTLER_TOKEN` when neither `--token` nor `web.token` is set** (#377). A `serve` that ran without a token, and whose environment happened to have the variable, now protects its dashboard with it: a browser that had it open is asked for that token, and its settings become editable with it. The variable is unset once read, so the `docker`, `systemctl` and `ssh` that `serve` runs do not inherit it. Two messages changed with it: refusing to serve from a container without a token now says to set `HOMEBUTLER_TOKEN` rather than pass `--token`, and the warning for a public bind with no token names `web.token` and `HOMEBUTLER_TOKEN`
- **`GET /api/report?server=<name>` no longer saves a snapshot on that server** (#375). It forwarded `report --json` without `--no-save`, so every poll, from a Homepage widget or anything else, saved one there and moved its baseline, and the next comparison was against a few seconds earlier. It now forwards `report --json --no-save`, as the local route has always compared without saving. A remote that was getting its snapshots only from being polled stops getting them: save one with `POST /api/report/snapshot?server=<name>`, or with `homebutler report` from cron on that machine. A remote older than 0.18.0 has no `report` at all and is answered with a 502 naming its version, as before

### ✨ Features

- each release carries a Claude Desktop extension per platform (`homebutler_<version>_darwin_arm64.mcpb` and the rest), with the binary inside, so the MCP server installs from Claude Desktop without Node or a separate homebutler (#374, #382). It installs switched on and starts as `homebutler mcp --max-risk read`, and the extension's **Highest tool risk** setting raises that to `write` or `destructive`. In read mode it never saves a report snapshot, so it reports changes only against snapshots saved outside it, by `homebutler report` or cron. The bundles are listed in `checksums.txt`. `docs/mcp-server.md` says how to install one and which `PATH` it runs with
- the dashboard container can be started with `-e HOMEBUTLER_TOKEN=…`, a compose `environment:` entry, or a masked Unraid, Portainer or TrueNAS field, and no config file on the host (#377). Until now the first run needed a hand-written `config.yaml`, chmodded to 0600 and mounted, or `--token` on the command line, where `ps` shows it. `--token` wins over `web.token`, which wins over the variable, so a variable left in a template does not replace a `web.token` written on purpose, and `serve` says on stderr when it ignores one. `HOMEBUTLER_TOKEN=` with nothing after it, as an unfilled template field leaves it, counts as unset, so the container refuses to start rather than serving with no token. The settings screen never writes the variable's value into `config.yaml`, and no API response carries it. `serve install`, `doctor` and `config validate` still count only `web.token`, because an installed systemd or launchd unit does not get the installing shell's environment. `docs/docker.md` shows the `docker run` and compose forms, and `docker exec <name> printenv HOMEBUTLER_TOKEN` reads it back

### 🐛 Fixes

- a Homepage widget reading `summary.*` from `GET /api/report?server=<name>` showed `-`, because a remote report had no `summary` (#375). It now answers with the same `summary` object as a local report, and so does `POST /api/report/snapshot?server=<name>`. A remote answer that is JSON but not an object, such as `null`, which 1.4.0 passed through with a 200, is now a 502 with `invalid response from remote server`, as an answer that is not JSON already was
- the dashboard's sign-in screen and its read-only hints named only `web.token` and `--token`, so somebody who started the container with `HOMEBUTLER_TOKEN` was sent looking for a config file they did not have (#379). The sign-in screen now names the variable and how to read it back, `docker exec <name> printenv HOMEBUTLER_TOKEN`, and the five read-only settings cards name the variable too, beside `web.token`. Neither says which of them this server used, and the API still does not tell the browser
- the SSH errors for a key that would not load, or a server with no credentials, named `key_file`, which is not a config key, and `~/.config/homebutler/config.yaml` whatever file had been loaded (#373). In the image that file is `/config/config.yaml`. They now name `key` and the file the server entry was read from

### 📚 Documentation

- the README now points at the Homepage card under Dashboards, where before the snippet was only in `docs/web-dashboard.md` (#372). The card shows needs attention, changes, containers running and containers stopped, and polls once a minute rather than Homepage's default ten seconds, because each `GET /api/report` runs a full collection. The doc says that Changes counts `skipped` lines too, so a server with no saved snapshot shows `1` until one is saved

### 🧹 Chores

- `golang.org/x/crypto` moves from 0.57.0 to 0.58.0 (#368), and the web dependencies, `goreleaser/goreleaser-action` (6 to 7) and `docker/setup-qemu-action` (3 to 4) are bumped (#369, #370, #371)

## [1.4.0](https://github.com/Higangssh/homebutler/compare/v1.3.0...v1.4.0) - 2026-10-29

**`report`, `install` and `watch` stop saying what was not so, and `docker_top` and `config validate` stop handing an agent a token from a container's command line or a webhook URL.**

Each half has an edge. `homebutler --server X docker top --json` returns full command lines until that remote is upgraded, and the table `docker top` prints on your own terminal still shows them. `config validate` cannot tell a token written where the host goes from a hostname, so it still quotes one there. `report` cannot tell an on-demand daemon that exits once idle from one started the same way that stays up, and the first report after upgrading can still call one `gone`, once. A filebrowser uninstalled by an earlier release does not get its database back by itself: the reinstall warns, and the steps to recover it are below.

### ⚠️ Behavior changes

- **`docker_top` and `homebutler docker top --json` return the kernel's name for each process in `command`, not its command line** (#356). 1.3.0 returned the line exactly as `docker top` printed it, so a container started with `--token=…` or a password as a positional argument put it in the answer, including to an agent under `--max-risk read`. `command` now holds ps's `comm`: the executable's file name, at most 15 characters, which is the name `processes` reports. `/usr/local/bin/probe serve --token=…` becomes `probe`. It is not read from the command line, because a process sets its own argv[0] and can put an argument there. `processes` leaves kernel threads out, and `docker_top` still lists every row ps returns for the container. This is a deliberate exception to [docs/compatibility.md](docs/compatibility.md). `command` is a frozen field, and its key and type stay, but what its value means narrows in this release without a deprecation period, because the old value was the disclosure. A script that read arguments out of it now gets only the name. The table `homebutler docker top` prints on your own terminal still shows the full line. On a host whose ps rejects `-o pid,user,comm,args`, the name falls back to the first word of the command line, with its directory removed. That can carry whatever a process put in its argv[0], but never more than that word. `homebutler --server X docker top --json` prints whatever the remote binary prints, so it keeps returning full command lines until that remote is upgraded. An MCP server on this release reduces a `docker_top` answer from an older remote to the first word of each line either way
- **A report taken just after something started no longer calls it new the next day** (#315). The one-minute rule that keeps a shell pipeline out of `report` also kept young processes out of the saved baseline. A first report run half a minute after a container was recreated, from an ssh session that had just logged in, or from a tmux session just opened, left those processes out, and the next report named them `new`. A saved snapshot now keeps young processes, with a new optional key on each entry in `processes`: `young` is `unconfirmed` for one not yet seen running for a minute, and `restarted` for one that had been and was young again. A process counts once a snapshot has seen it a minute old. Until then it is neither `new` nor `gone`. That keeps the report's own ssh session, shell and `| jq` out of it when they are under a minute old at each report, and a job that runs for a few seconds every so often. A shell open for longer is counted, and is `gone` once it is closed. A later run of the same short job is a new instance rather than the one the baseline saw, so a run that hangs is `new` once it has been there a minute, as in 1.3.0. It also means that something never seen running for a minute that then stops is not reported. A new optional top-level key, `processes_read_at`, records when the process list was read. A snapshot from an earlier release has neither key, which reads as every process old, and that is what those releases kept. Going back to 1.3.0 afterwards can report the young processes a newer snapshot kept as `gone`, once
- **A daemon that restarted with the same command line within a minute of a report is no longer reported `gone` and then `new`** (#315). It is the same process, as a restart with the same command line has always been everywhere else in `report`. A restart that changed the command line is still `gone`, then `new` once it has run for a minute
- **A daemon that keeps restarting is reported as `state  <name>  restarting — under a minute old at this report and the last`** (#315). The line appears when a process had restarted just before the last report, after having been seen running for longer, and has started again since. 1.3.0 said `gone` once, on the first report after the loop began, and nothing after that. It says restarting rather than crashing, because the process table cannot tell the two apart. The realistic false alarm is a daemon reloaded on a schedule shortly before every report, as logrotate does, and the line is true of that too. A crash loop that changes its command line each time is a different process each time, and shows as `gone` once rather than `restarting`. One that was already looping at the first report has never been seen running for a minute, and gets no line
- **A daemon systemd starts on demand is no longer reported `new` or `gone` depending on whether it happened to be running** (#363). `fwupd` and `packagekit` on Ubuntu are started over D-Bus when something asks them a question and exit once idle, and the soak and the demo host got `gone: fwupd` and `new fwupd` from nothing but timing. On Linux, `report` now reads each process's service from `/proc/<pid>/cgroup` and asks about all of them in one `systemctl show` call, which gets two seconds at most. A service whose unit file is `static`, that nothing wants or requires, and that a D-Bus name or a socket starts, is on demand, and its processes get no `new` or `gone` line. Nor do they get `restarting` when two reports in a row each catch one just after it was started. `udisks2`, which has a bus name but is enabled, is still reported, as is any enabled service that stops. A service a timer or a path unit starts is not on demand, so a hung `apt-daily` run is still `new`. A different command line under the same name is still `replaced`, on the report that first sees it. Whenever the service cannot be determined, the line is kept: macOS, no systemd, a process in a user session or a container, an unreadable cgroup, or a `systemctl` that fails or does not answer in time. The rule cannot tell a daemon that exits once idle from one started the same way that stays up, because systemd does not record which. `polkitd` is the one most hosts have: on a host where nothing requires `polkit.service`, it stopping is no longer reported. A saved process carries a new optional key, `on_demand: true`, written only where it is true, because a `gone` has to be judged from the older snapshot. A snapshot from an earlier release has no such key, so an on-demand daemon its baseline caught running is `gone` once on the first report after upgrading. The `--json` report shape is unchanged
- **filebrowser keeps its accounts and settings across `uninstall` and reinstall** (#327). `uninstall` said the data was preserved and answered `data_preserved: true`, and the next install started with a new database and a new admin password. The image declares `/config` and `/database` as volumes, the compose file mapped only `/srv`, and each new container got new anonymous volumes. A new install now keeps them in `~/.homebutler/apps/filebrowser/config` and `~/.homebutler/apps/filebrowser/database`, beside `data/` rather than in it, because `data/` is `/srv` and anything in it can be browsed and downloaded. The container now runs as the user who installed it, where it used to run as uid 1000 whatever the host's uid was. On a host whose uid is not 1000 it could not write its state to a directory homebutler created, and it can now. If you chowned `~/.homebutler/apps/filebrowser/data` to uid 1000 there so that uploads worked, chown it back to your own user, or filebrowser can no longer write to it. Two exceptions: under rootless Docker or Podman it runs as the container's root, which is the installing user on the host, and when homebutler runs as root (`sudo`) it runs as the image's own uid 1000 and the state directories are handed to that uid, rather than running filebrowser as root
  - **An existing install** still has its database in an anonymous volume. While its container exists, the new `uninstall`, or an install over a stopped container, stops it and copies `/config` and `/database` out into those directories before going on, and says so. A copy that fails stops it there, with the container stopped and not removed. A directory that already holds something is never overwritten. A container that was created and never ran, as a failed `up` leaves, does not count as the old one. A container still running is left alone until it is uninstalled. Upgrading homebutler changes nothing by itself. The volumes copied out of are kept by `uninstall` and removed by `purge`, which lists them with the rest
  - **An install already uninstalled by an earlier release** has no container left that names its volumes. The reinstall warns that it starts without them, and `uninstall` warns that they are not in the app directory. `install_app`, `install_uninstall` and their HTTP routes answer with the same text in a new optional `warning` field, present only then, and the dashboard's Apps card shows it. `data_preserved` keeps its meaning. The volumes are still there unless they were pruned. To bring the database back, stop the new install, find the unused volumes that hold a `filebrowser.db`, and copy the newest one in. Older ones can be from earlier reinstalls:

    ```
    homebutler install uninstall filebrowser
    for v in $(docker volume ls -q --filter dangling=true); do
      docker run --rm -v "$v":/v:ro busybox test -f /v/filebrowser.db && docker volume inspect -f '{{.CreatedAt}} {{.Name}}' "$v"
    done
    docker create --name filebrowser-recover -v <volume>:/database busybox
    rm ~/.homebutler/apps/filebrowser/database/filebrowser.db
    docker cp filebrowser-recover:/database/. ~/.homebutler/apps/filebrowser/database/
    docker rm filebrowser-recover
    homebutler install filebrowser
    ```

  - filebrowser's upstream project is archived and gets no further releases or security fixes. It stays in the catalogue, and `install list` and the README say so
- **`tools/list` carries MCP annotations, and seven `write` tools are marked destructive** (#349, #357). A client that reads the hints can now ask before calling `report`, `watch_check`, `watch_remove`, `backup_create`, `backup_drill`, `install_app` and `install_uninstall`, although their class is still `write`. A single call to any of them can delete or overwrite something. `report` prunes snapshots down to the `keep` it is given. `watch_check` prunes incidents past the retention cap. `watch_remove` deletes the entry. `backup_create` prunes archives under `backup.retention`. `backup_drill` prunes drill records past the newest 50. `install_app` rewrites an existing `docker-compose.yml`. `install_uninstall` removes the containers, and whatever an app wrote inside them rather than to its directory. No class changed and `--max-risk` offers the same tools as before
- **Stopping `watch start` waits for its monitors** (#360, #361). On SIGTERM or SIGINT it used to print `Stopping all monitors.` and exit at once. Now it exits once the monitors have stopped, which is normally immediate. A monitor that has not stopped after 10 seconds is left behind with a warning on stderr, and a second signal exits straight away. Under systemd this is well inside the default `TimeoutStopSec`

### ✨ Features

- every MCP tool now carries `readOnlyHint` and `destructiveHint` in `tools/list` (#349, #357), so a client can ask before a destructive call in its own approval prompt. A read tool is read-only and not destructive. A `destructive` tool is destructive. A `write` tool is destructive when one call can delete or overwrite something. Under `--max-risk read`, `report` is listed as a read, with a description that says it never saves a snapshot. The hints complement `--max-risk` rather than replace it: a client may ignore them, and the server still refuses anything above the ceiling. `docs/mcp-server.md` says what `destructiveHint: false` does and does not mean

### 🐛 Fixes

- a `ps` whose elapsed times could not be read made every process look as if it had just started (#315). 1.3.0 then saved no processes at all, and every report said `skipped: processes — not compared — the previous snapshot has none`, which was not the reason. An unreadable time is now unknown, and a process of unknown age is compared as an old one, as a process the invocation lookup missed already was
- `config validate` quoted a Discord, Slack or generic webhook URL in full when it had no scheme, webhook token included (#358). The URL is the credential, and pasting one without `https://` is exactly when the warning fired. `config_validate` is a read tool, so the token also reached an agent under `--max-risk read`. The warning now quotes a scheme written at the very start, if any, and the host, with `…` for the rest: `discord.com/…`, `htps://discord.com/…`. A `user:password@` becomes `…@`, and anything not shaped like a host is quoted as `…`. A token written as the host itself still shows, since nothing tells it apart from a hostname
- `watch start` warned `continuing without thresholds or rules` when only the alert rules failed to load (#342). The CPU, memory, disk and container checks read `config.yaml`'s `alerts` block, which had already loaded, and kept running. The warning now says the rules are skipped and those checks still run, in the words `config validate` uses for the same failure, and adds that the notification channels are skipped too when the failure is in a standalone alerts file
- every command, including `report`, `status` and `doctor`, waited five seconds on a terminal that does not answer a colour query (#344). The TUI library asks the terminal for its background colour as the binary starts and waits up to five seconds for an answer. On the Raspberry Pi with 1.2.0, `report --no-save` under a pty nobody answered took 6.10 s instead of 1.07 s. No homebutler style depends on the answer, so the question is no longer asked
- stopping `watch start` left its `docker events` child running, reparented to pid 1, and every restart under `nohup`, tmux or a shell `&` added one more (#360). The process exited before the child was killed. On the Raspberry Pi, three restarts left three; now none are left. systemd setups were not affected, because the child died with the service's cgroup. Stopping while an incident was being gathered also killed the child without waiting for it, and that now goes through the same cleanup as an idle stop
- `install_purge` over MCP and `POST /api/install/{app}/purge` can say that a volume was kept (#329). Since #326 the CLI lists a volume that still exists after a purge (external, or used by another container) as kept, and one Docker could not be asked about as unchecked, under `Removed, except:`. Both other surfaces answered `{status: purged, app, data_preserved: false}` either way, and the dashboard's Apps card printed `Removed, with its data.` after every purge, so an agent or an operator was told nothing was left while a volume still existed. The answer now carries `kept_volumes` and `unchecked_volumes`, each a list of volume names, present only when non-empty: a purge that removed everything answers exactly as before. The Apps card lists them under `Removed, except:`, as the CLI does. These are new optional fields on `InstallResult`, which 1.x allows. `data_preserved` is unchanged: it names the operation, `true` for uninstall and `false` for purge, not the outcome, and the two new fields are what say what is actually left

### 📚 Documentation

- `docker_top` was described as read-only while it returned every command line in a container in full, and `config_validate` was not mentioned at all, though it names the config file, servers, endpoints and backup directory (#355). The `read` class says what a call does to the machine, and several places used it as if it also said what the call discloses. The README, `docs/mcp-server.md`, `docs/compatibility.md` and the agent skill now say what a read tool returns, not only that it changes nothing. `docs/mcp-server.md` also said `docker_inspect` returns configuration that can hold a credential: it never reads environment values, and what it does return is host mount paths and container addresses

## [1.3.0](https://github.com/Higangssh/homebutler/compare/v1.2.0...v1.3.0) - 2026-10-17

**With `homebutler mcp --max-risk read`, an agent can look at your servers and change nothing through this process.**

Two boundaries come with that sentence. Read mode stops changes, not reading: `docker_logs` and `docker_inspect` show whatever a container printed or was configured with, and `network_scan` pings the whole subnet. It also covers this MCP process only, so the CLI and `homebutler serve` on the same machine are unaffected. `report` stays available in read mode and never saves a snapshot there, so an agent can still be asked what changed. Without the flag, the server offers every tool, as before.


### ✨ Features

- `homebutler mcp --max-risk read|write|destructive` sets the highest tool class the MCP server offers (#348). With `read`, an agent can look but this server changes nothing: tools above the ceiling are left out of `tools/list` and refused when called by name, with an error naming the ceiling, and `report` always runs as `no_save` against the last snapshot saved by cron or by hand. The default is `destructive`, every tool, as before. Read mode stops changes, not reading, and `docs/mcp-server.md` says which read tools ask things outside the machine (`network_scan` pings the subnet). A reduced `tools/list` is marked `cacheScope: private` so a shared cache cannot hand it to another client

## [1.2.0](https://github.com/Higangssh/homebutler/compare/v1.1.1...v1.2.0) - 2026-10-12

**Every alert `watch` sent was dated the year 1, and a container stopped on purpose had no way to stay out of them.**

Every container and threshold alert from `watch start` reached its channel stamped `0001-01-01 00:00:00`, on every provider. It turned up while checking #338 against a real webhook on the Raspberry Pi. `alerts.ignore` comes from that report, by @2lach: containers a cron job stops and starts every night paged them on each stop and each recovery. The watcher already reported each change once rather than every check, so the stops were real, and what was missing was a way to say they were intended. `install purge` now also removes the volumes of an app whose container had been recreated, which 1.1.0's purge fix still left behind. `config validate` no longer reports a working `alerts.rules` block as an unknown key with no effect.

### ⚠️ Behavior changes

- **`install purge` removes the anonymous volumes of an updated app** (#335, #336). Before this release they survived the purge whenever Compose had recreated the container, which happens on every `docker compose up` after an image update. Data that a purge used to leave behind by mistake is now deleted, as purge says it is. 1.1.0's purge fix (#326) had only been checked against freshly installed containers. Its own report gave the gap away: purging the README demo's filebrowser printed `Removed, except: kept volume … (still exists)` twice rather than `Completely removed`. Purge now also removes the volumes this app's containers used that Docker labels anonymous and that no container still uses. A named, external or in-use volume is still left, and listed

### ✨ Features

- `alerts.ignore` names containers whose stopping and starting is intended, such as one a cron job stops every night (#338). `watch start` and `alerts --watch` report neither their going down nor their recovery. Nothing else changes: every other container is still reported, once per stop and once per recovery, as before. `config validate` lists the ignored names, and saving a threshold from the dashboard keeps the list

### 🐛 Fixes

- every container and threshold alert from `watch start` reached its channel stamped `0001-01-01 00:00:00` (#341). `watch` passed the time as RFC 3339, the conversion only parsed the rules engine's layout, and the error was dropped. Both forms are read now. Found while checking #338 against a real webhook
- `config validate` warned that `alerts.rules` was an unknown key with no effect, while `watch` was acting on those rules (#338). The validator checked against a schema that has no rules field, and `watch` reads them through a different struct. It now checks each rule against the type `watch` decodes into: a misspelt key inside a rule is reported at its line, and a rule `watch` would refuse is reported as an error. A test fails if `watch` reads a key that `validate` does not accept

## [1.1.1](https://github.com/Higangssh/homebutler/compare/v1.1.0...v1.1.1) - 2026-10-11

**An idle Linux machine read `CPU 0.0%` because it was measured over a fifth of a second, which on four cores cannot show anything between 0% and about 1.2%.**

The README's new recording showed it first: the Raspberry Pi it was recorded on averages 0.65% over half a minute, and `status` read 0 five times running.


### 🐛 Fixes

- CPU usage on Linux is measured over one second instead of 200 ms (#332). A Raspberry Pi averaging 0.65% read `0.0%` every time: 200 ms on four cores is about 80 of the kernel's ticks, so the reading could only be 0% or about 1.2%, printed to two decimal places. A second gives steps of 0.25%, the same span macOS already samples over. An idle machine can still read 0.0% for a second that really was idle. `status`, the dashboard and the alerts watcher each wait 0.8 s longer for the number. `status --all` and the dashboard's server overview ask every server at once, so that is 0.8 s per call, not per server

## [1.1.0](https://github.com/Higangssh/homebutler/compare/v1.0.0...v1.1.0) - 2026-10-11

**Recreating a container is now reported once, as the container, instead of again as the processes that ran inside it — and `install purge` removes the data it says it removed.**

Both were found while recording the README's demo with 1.0.0. On a day when two containers were recreated and one of them changed image, `report` printed seven lines. Five of them repeated those two changes through the process table: each container's `containerd-shim` with its new ID, the process inside uptime-kuma that its new image renamed, and the image's entrypoint with a different command line. This release prints the two `replaced` lines. The first report after upgrading compares against a snapshot 1.0 wrote, which still holds every container's processes. If a container was recreated between that snapshot and the upgrade, its old processes are reported `gone` that one time. Clearing up the demo machine then turned up the second problem. `install purge filebrowser` had said `Completely removed` and left filebrowser's database and settings in two Docker volumes, there and on the soak machine before it.


### ⚠️ Behavior changes

- **`report` no longer compares the processes that belong to a container or to `watch`** (#315). Recreating one container used to produce seven lines where two said anything. Each container's `containerd-shim` carries the container's ID, so every recreation read as a new process, and the processes inside the container came and went with it. The container line already says the container was recreated, with its image. A process is placed by walking its parents, which `ps` gives on Linux, macOS and busybox alike. The `docker events` helper `watch start` runs is left out too, so an upgrade that changes its arguments is no longer `replaced: docker`. The `watch` process itself is still compared. What `report` gives up is a command line changing inside a container that kept running. The first report after upgrading compares against a snapshot that still holds every container's process, and those are matched and left out of it as well, except for a container recreated between the two runs, whose old processes are reported `gone` that once
- **`install purge` now removes the Docker volumes the app's containers used, and names them** (#324). It said `✅ Completely removed (containers + data)` and left filebrowser's database and settings behind. The image declares `/config` and `/database` as volumes that the compose file does not map, so Docker gave each container an anonymous volume, and `compose down` keeps those. Purge now runs `down -v` and lists each volume it removed. It says `Completely removed` only when Docker confirms every one is gone. A volume that still exists (external, or used by another container) is listed as kept under `Removed, except:`, and one Docker could not be asked about is listed as unchecked, never as removed. No catalogue app declares a named or external volume, so what it removes beyond the app directory is exactly these. `install_purge` over MCP and `POST /api/install/{app}/purge` already answered `data_preserved: false`, and now that is true. `uninstall` is unchanged and keeps them

## [1.0.0](https://github.com/Higangssh/homebutler/compare/v0.41.3...v1.0.0) - 2026-10-11

**From this release, what homebutler answers with is a promise: a tool, a field, a word an agent branches on or a route a script calls does not change before 2.0, and the build fails when something tries.** [docs/compatibility.md](docs/compatibility.md) lists what is frozen and what may still be added; `go test ./internal/contract` is the check that holds it.

Before the tag, homebutler ran on a Raspberry Pi with three apps, a watch service and a daily `report --json` for eleven days, from 2026-09-30 to 2026-10-11 — starting on 0.40.0, with each fix going back onto the same machine as 0.41.0 through 0.41.3. Most of what changed in between came from what that server showed: a `docker kill` filed as an OOM and a restart recorded that never happened (0.41.0), a quiet day reported as a comparison that could not be made and lists that came back `null` (0.41.2), and a changed image reported as a port taken over (0.41.3). The last three reports, from 0.41.3, named the image change made on purpose and a system service that had exited, then two quiet days with every list empty. Three of the 0.41 fixes changed what an answer looks like: incident start times, the keys of two answers, and lists that were `null`. They went out before the freeze for that reason. The days on 0.41.3 needed no change at all. Apart from the release workflow below, 1.0.0 is 0.41.3's code.

### ♻️ Internal

- a release checks its npm and Homebrew credentials before it builds anything (#317), and a Credentials workflow runs the same check from the Actions tab. v0.41.3 found at the last step that npm refused its token, with the binaries, the image and the tap already published, and a tag cannot be published twice. Running the Credentials workflow after replacing a secret shows whether the new one works without cutting a tag. The Credentials workflow also runs every Monday, so a token that expires fails a run that week instead of the next release (#320)

## [0.41.3](https://github.com/Higangssh/homebutler/compare/v0.41.2...v0.41.3) - 2026-10-08

**The soak's day with a deliberate image change reported the change correctly and then also told the operator that a port had been taken over by the container that had held it all along.** It was the one false line left in the 0.41.2 soak's reports, and this release removes it along with its duplicate. It also stops `upgrade` from replacing a build that is newer than the latest release with that release — the build from `make` included, which is stamped by `git describe` — in a fix contributed by @mvanhorn. And it is the first release built by `release.yml` with the v4 Docker actions, so that 1.0 is not their first run.

### 🐛 Fixes

- `upgrade` replaced a binary that was already newer than the latest GitHub release (#307, #312). It treated any version string that was not exactly that release as out of date, so a source build stamped `0.41.1-dev` was moved to `v0.41.0`, and a machine already on a newer tag was moved back while the latest release was still the previous one. A higher `MAJOR.MINOR.PATCH` is left in place, including one with a suffix, and the line for that machine says it is newer; the summary still counts it as up to date. A `make build` is stamped by `git describe`, and `v0.41.2-2-gc180322` or `v0.41.2-dirty` counts as after its tag, so it is left alone too. A real prerelease with the same numbers, such as `-rc.1`, is still upgraded once that release is out, and a local `dev` build with no numbers is still refused
- `upgrade` printed two `v`s in front of a version that already had one (#313): `already vv0.41.2` for every `make build` exactly at a tag, since `git describe` stamps the `v` itself
- `report` said a port had a new owner when only its container's image had changed (#314). A Docker container owns a port under the label `name (image)`, and the comparison used the whole label, so a container whose image tag moved — or one recreated on a new image — was reported as `port: :8082/tcp — it-tools (corentinth/it-tools:latest) → it-tools (8b8128748339)`, with a `needs_attention` item saying the port "was not" answered by it at the last report. The image change is already the `image` line, and a recreated container is `replaced`. A port now changes hands only when the process or the container's name does. Found on the 0.41.2 soak, the day after an image tag was moved deliberately
- a port reachable on both `0.0.0.0` and `[::]` that changed hands produced its `needs_attention` item and its suggested action twice (#314), once per listener. `notable_changes` already counted it once

### 📦 Distribution

- the release workflow uses `docker/setup-buildx-action` and `docker/login-action` v4 (#301, #302). They were held back because `release.yml` runs only on a tag, so CI never exercises them; this release is their first run, ahead of 1.0

## [0.41.2](https://github.com/Higangssh/homebutler/compare/v0.41.1...v0.41.2) - 2026-10-03

**On the first quiet day of the soak, `report --json` said the comparison could not be made, because "no significant changes" was filed under the kind that means exactly that.** This release makes an empty answer look empty: a comparison that found nothing returns `[]`, no list anywhere comes back as `null`, and the two answers that used Go's field names as JSON keys use snake_case like every other. All of it changes what a caller receives, which is why it ships before 1.0 rather than after: 1.0 freezes these shapes, and they would have been frozen saying the wrong thing. A test now fails on a capitalised key, and another on a list that would reach a caller as `null`, so neither can come back.

### ⚠️ Behavior changes

- **A report with nothing to say now has an empty `notable_changes`** (#308). It used to carry one `skipped` line, which by its own definition meant the comparison could not be made: "No significant changes since last report" was filed under the kind for "could not compare". The terminal still prints that sentence; `--json` and the MCP tool now return `[]`. Found on the 0.40.0 soak, whose first quiet day said `skipped`. A first run and an unreadable previous snapshot still carry their `skipped` line, because for them the comparison really was not made
- **`needs_attention` and `suggested_actions` are `[]` when there is nothing in them, not `null`** (#308), and so is `notable_changes`. `null` says the field is missing; `[]` says there is nothing in it. A caller that checked `== null` for "nothing to do" now has to check for an empty list
- **`install_list`, `GET /api/install` and a `watch` incident's `flapping` use snake_case keys** (#309). They were the only answers with capitalised keys: `Name`, `DefaultPort` and the rest for an app, `IsFlapping`, `Count` and the rest for flapping, because neither struct had JSON tags. `install_list` also no longer carries each app's whole compose template. A caller reading the old keys breaks; it breaks now because 1.0 freezes key names, and these would otherwise have been frozen as Go's. Incidents already on disk with the old flapping keys are still read
- **No list in any answer is `null`** (#310). `alerts_history` on a machine with no history answered `null` over MCP while `--json` printed `[]` for the same thing, and a list nested in an answer — `system.disks` when no disk could be read — could be `null` wherever nothing had been appended to it. MCP, the HTTP routes and `--json` now pass every answer through one function that writes an empty list or map where `null` would have been, at any depth. A field with `omitempty` and a nil pointer still mean "absent" and are left alone

### 🐛 Fixes

- the dashboard's report card showed a bare `skipped` chip on a quiet day (#308). It now says *No significant changes since last report.* when the list is empty

## [0.41.1](https://github.com/Higangssh/homebutler/compare/v0.41.0...v0.41.1) - 2026-10-02

**`deploy` had not worked since 0.10.0 for any account that cannot write `/usr/local/bin`, and the only thing it said was `Process exited with status 1`.** A shell-injection fix quoted the fallback install directory, `$HOME/.local/bin`, so that the remote shell never expanded it; the passwordless-sudo account failed separately, and in both cases scp's own reason was lost because the client never read its answers. Reported in #303 by @wardbryan3. Each fix here was checked against two containers, a plain account and one with passwordless sudo: 0.41.0 fails in both, 0.41.1 installs and runs in both.

### ⚠️ Behavior changes

- **A server's `bin` that starts with `~` or `$HOME` now takes effect** (#304). It was quoted whole, so the remote shell looked for a file literally named `~/…`, and every remote command for that server failed. A `bin` like `~/.local/bin/homebutler` now reaches the binary it names
- **A server's `bin` that uses any other variable is refused** (#304), with an error naming it, rather than quoted into a path that cannot exist. Only a leading `~` or `$HOME` is expanded

### 🐛 Fixes

- `deploy` failed on every account that could not write `/usr/local/bin`, and said only `Process exited with status 1` (#303, #304). Since 0.10.0 quoted remote paths against shell injection, the fallback `$HOME/.local/bin` reached `scp` quoted and unexpanded, and scp was told to write into a directory named `$HOME`. The directory is now read from the remote as an absolute path before anything is quoted, and a test in `internal/remote` fails when a path is quoted without going through the helper that leaves a leading `~` or `$HOME` to the remote shell. The account with passwordless sudo failed too: `deploy` chose `/usr/local/bin` for it and then uploaded there without sudo. It now uploads to a temporary file and moves it in with `sudo -n install`. Reported by @wardbryan3, with a reproduction
- an upload `scp` refused never said why (#304). The client sent the whole binary without reading scp's answers, so a refusal arrived while twelve megabytes were still being written and the channel closed with the message unread. It now waits for each answer, and `deploy` and `upgrade` report the line scp gave: `scp: /home/bob/.local/bin/homebutler: Permission denied`
- `deploy` checked the install by running whichever `homebutler` came first on `PATH` (#304), which on a machine that already had one was not necessarily the binary it had just written. It runs that binary by its path, and a shell rc file that already has the old `$HOME/.local/bin` line is not given a second one
- `upgrade` stopped at `Permission denied` on a remote binary it could not write, without saying what would (#305). Since #304 `deploy` installs through sudo where the account has it, so the binary can be root's, and `upgrade` writes as the login user. It now names the path and the user and points to `homebutler deploy --server <name>`, which replaces it through sudo — checked in a container, where it took a root-owned 0.40.0 to 0.41.0

### ♻️ Internal

- the release waits up to thirty minutes for npm to serve a version before publishing it to the MCP Registry, polling `npm view` (#306). 0.41.0 took about sixteen minutes to appear on npm after a publish npm had accepted, and the five-minute wait failed the release at its last step with every other channel already out, so the registry still lists 0.40.0. This release puts it back in step

## [0.41.0](https://github.com/Higangssh/homebutler/compare/v0.40.0...v0.41.0) - 2026-09-30

**The first day of running 0.40.0 on a real server found homebutler stating things nobody had told it: a `docker kill` filed as an OOM with high confidence, a restart recorded that never happened, and a command suggested that does not exist.** This release fixes those and adds nothing new — every change corrects something homebutler said without being told, because it is the build that runs on that server before 1.0, and 1.0 will be what it does. Each fix makes homebutler say only what the machine reported: `oom` only when Docker sent an `oom` event, a start time only when something started, and in one format whichever of Docker, systemd and pm2 it came from.

### ⚠️ Behavior changes

- **A `watch` incident that ended in exit 137 is `oom` only when the OOM killer was involved** (#295). Every 137 used to be `oom` with `high` confidence, so `docker kill`, a `docker stop` that ran out of time and `kill -9` were all filed as OOM. The Docker monitor subscribed to `die` alone and never received the `oom` event Docker sends just before an OOM death. It now subscribes to `oom` too: a die that follows its container's `oom` within ten seconds is OOM-killed, with `docker inspect` as a second source, and a 137 without that evidence is `unknown`, `low`, signal `SIGKILL`. **An agent that branched on `oom` now receives it only for an OOM.** Found on the 0.40.0 soak: a `docker kill` came back as `oom`/`high` while `docker inspect` said `OOMKilled=false`
- **An incident's `prev_started_at` and `curr_started_at` are RFC 3339 in UTC or empty, from every monitor** (#295, #297). A script that parsed the old values breaks, because each monitor wrote them in the form it received. Docker's said `died at event time 1790772824` and `(post-restart)`, the second whether or not anything had restarted; systemd's were its local text, `Wed 2026-09-30 21:46:44 KST`; pm2's were sentences, `restart_time was 0`. `prev_started_at` is now the start of the run that died and `curr_started_at` the start of the run after it, or empty when there is none. systemd is asked for `--timestamp=unix`, and on a systemd older than 248 the local text is read only when its zone is the machine's or UTC, because Go reads an unknown abbreviation as UTC and the time would come out nine hours wrong. pm2's are `pm_uptime`, checked against a real pm2 around a restart; the restart count was already in `restart_count`

### 🐛 Fixes

- `install` finished by suggesting `homebutler logs <app>`, a command that does not exist (#296). It is `homebutler docker logs`, with the container's name rather than the app's, since the two differ for pi-hole. The same kind of hint sent people to a missing `homebutler tui` in #159, so a test now finds every string that tells someone to run homebutler and resolves it against the command tree. Found on the 0.40.0 soak, which ran the hint and got `unknown command "logs"`
- `watch install` and `serve install` told you to enable lingering when it was already on, and to use sudo for it (#296). They now ask `loginctl` first and say nothing when lingering is on. When it is off, the command they give is `loginctl enable-linger` without sudo, which systemd allows for your own account by default, with sudo as the fallback
- `watch list` showed LAST CHECKED frozen at the moment a target was added while the watch service was watching it all along (#297). The column is the last `watch add` or `watch check`, and with the service running neither happens. The list now says when the service is live and since when, and what the column means. The JSON is unchanged

### 🧪 Tests

- `crash_analysis.category` and `confidence` are in the golden file (#295). They are what an agent branches on after an incident, and they were outside the freeze, which is how a wrong `oom` could have been frozen

## [0.40.0](https://github.com/Higangssh/homebutler/compare/v0.39.0...v0.40.0) - 2026-09-28

**1.0 promises that what homebutler answers with will not move under the people who build on it, and until this release most of that promise could not be checked.** The golden file read the fields of three commands and named the type of everything else, so a field renamed inside `docker_list`, a status word dropped from `install_purge`, or a snapshot an older release wrote could all change with the build still green. All of it is under the test now: every tool's answer field by field, the words a status or an argument can hold, the five Proxmox reads, and a snapshot from each release whose format changed.

Settling that turned up what would have been frozen wrong. Six numeric arguments were declared as strings or as fractional numbers, `schema_version` could not have been added after the freeze, and the Proxmox shape the guest actions read their targets from was recorded as somebody else's. It also turned up three places where homebutler reported something nobody had told it: `report` called an unreadable history a first inspection, `proxmox_node` gave a node zero cores when Proxmox had not said, and `proxmox_status` had never once shown the repository id Proxmox sends.

```bash
homebutler backup --exclude /mnt/media     # leave a bind mount out of the archive, and say so in it
```

### ⚠️ Behavior changes

- **Six numeric arguments are declared as integers instead of strings or fractional numbers** (#288). `docker_logs` `lines`, `processes` `limit`, `watch_history` `limit`, `install_app` `port`, `report` `keep` and `doctor` `backup_max_age_hours`. A call that sends `"50"` still works exactly as before, and a test holds both spellings; what changed is what the schema tells an agent to send. `keep` and `backup_max_age_hours` were `number`, and a fractional value sent to either was already cut to a whole one; the schema now says so. 1.0 freezes the schema, and an argument left as a string would have stayed one
- **The Proxmox guest actions declare `type` as `qemu` or `lxc`** (#288). Those were already the only two values accepted, so every call that worked before still works; the schema now says so instead of the description
- **`report --json`, `doctor --json` and `status --json` carry `schema_version: 1`** (#288), as do the matching MCP tools and dashboard routes. After 1.0 a new field cannot be added without a caller guessing whether its absence means an older homebutler, so the version goes in before the freeze. It is on the top-level document only: the `system` object nested inside `report` and `inventory_scan` does not carry one, because there it would read as the version of the document around it
- **`report` warns when it cannot read the previous snapshot** (#289). It used to treat an unreadable snapshot exactly like having none: the run became a baseline, and the note said *First inspection — no previous snapshot found*. So a damaged file, or a format change in an upgrade, ended the comparison history with nothing on the screen to show it. It is still a baseline, and the report is not stopped, but `warnings` now names the file and the reason, and the note says nothing was compared. A first run, with no snapshot at all, says nothing new
- **`proxmox_node` leaves out a count or flag Proxmox did not send** (#291). `cpuinfo.cores`, `cpuinfo.cpus`, `cpuinfo.user_hz` and `boot_info.secureboot` were written as `0` or `false` when Proxmox left them out, which told an agent a node had no cores or secure boot off when nobody had said so. They are now left out in that case, and written as before when Proxmox sends them, `0` and `false` included

### ✨ Features

- a bind mount can be the wrong size to archive, and there was no way to say so (#282, #283). A media server mounts a library directory and `backup` tarred it whole, every time — reported from a real Jellyfin setup where that directory is terabytes. `--exclude` leaves a path out, covering anything mounted under it on path boundaries, so `/mnt/media` covers `/mnt/media/movies` and not `/mnt/media-backup`. It applies to bind mounts only; a named volume is Docker's own directory and has no host path to match. **What was excluded is written into the archive**, and the mount stays in the manifest marked `excluded` rather than being dropped from it: somebody restoring months later has to be able to tell *this service had a media directory and it is not in here* from *this service had no media directory*. A path that matched nothing is reported, because a misspelled `--exclude` archives the terabytes it was meant to avoid and the archive size is otherwise the only place that shows. The cost was never only disk — `backup drill` boots an archive and requires it to answer a health check, and a terabyte archive cannot be drilled, so the data nobody wanted backed up was what stopped the verification from being usable on the data they did

### 🐛 Fixes

- the demo dashboard answered a Proxmox guest action with `vmid` as a string (#288). The real route sends a number. The guest action result had been written out four times, once each for the MCP tool, the CLI, the route and the demo, and only the demo's copy had drifted. There is one `proxmox.GuestActionResult` now, and all four use it

- `proxmox_status` never showed the repository id Proxmox reports (#291). Proxmox sends it as `repoid`, and the struct only knew the name it is written under, `repo_id`, so the value was dropped on the way in. The key was always declared and never appeared

### 🧪 Tests

- every tool's answer is in the golden file, not only the three commands that print JSON (#286). The outputs section named each tool's type and walked the fields of `report`, `doctor` and `status` alone, so a field renamed inside `docker_list` or `watch_list` — the answers an agent branches on most — passed. #283 added three fields to `BackupResult` and the golden did not move. `docs/compatibility.md` now freezes every tool's answer

- the words a status can hold are in the golden file, and so are the words an argument accepts (#287). The golden said a result's `status` was a string and not which strings, so `install_purge` could have stopped answering `purged`, or `watch_add` could have stopped taking `pm2`, and nothing failed. The install outcomes had been spelled separately by the MCP tool and the HTTP route. They and four other status sets are now named types with their words declared once. The JSON is unchanged

- snapshots written by 0.18.0, 0.22.0, 0.26.0 and 0.39.0 are in the repository, and a test compares a report against each one (#289). Each was written by that release's own binary on a real machine, and the snapshot format changed at the first three. A second test fails when a key any of them holds is no longer read, because renaming a key decodes without an error and compares against a zero value

- the five Proxmox reads are frozen like every other tool (#290). They were recorded as passing Proxmox's own shape through, which was not true: each one decodes into a struct of ours and writes that struct's keys, and `resources.guests` renames `maxcpu` to `max_cpu` and splits `tags` into a list. The guest actions take their `vmid`, `node` and `type` from that list, so the shape a write depends on was outside the freeze. The values still follow Proxmox; the keys do not

- a snapshot taken while Docker was down is in the repository, and a test holds that the next report skips its containers rather than calling every running one new (#292). `failed_collectors` is frozen, and none of the snapshots the releases wrote had ever made a report decode it. This one is written by hand from the v0.22.0 file, and its README says what was changed

## [0.39.0](https://github.com/Higangssh/homebutler/compare/v0.38.0...v0.39.0) - 2026-09-23

**Fourteen things homebutler can do had been waiting on a rule for what a browser must produce before it does them, and while that rule did not exist the dashboard could only look.** 0.35.1 gave it a write surface for *settings* (#154) and decided nothing about running an action, so fourteen capabilities sat in the registry pointing at an issue.

The rule is three tiers, and the question that decides them is whether the thing can be undone by doing something else. It is frozen at 1.0. The other half of the release is that the dashboard can now be running when something needs doing at all — `serve` had no supervised path, so it ran for exactly as long as somebody left a terminal open.

```bash
homebutler serve install                 # supervised, on 127.0.0.1:8080
homebutler serve install --port 9090     # somewhere else
homebutler serve installed               # what is installed, and the address it serves
homebutler serve uninstall               # stop it and remove the unit
```

### ⚠️ Behavior changes

- **A dashboard token now reaches seventeen writes, and four of them destroy something.** Until 0.38.0 the most one could do was send a magic packet, save a snapshot, or send a test notification. The same token now stops containers, restores a backup over live volumes, and deletes an app with its data. Nobody who ran `serve --token` to edit alert thresholds asked for that, and the token is typed once, lives in `localStorage`, and belongs to whoever opened the page. **Before upgrading, look again at who knows it** — or install the dashboard on `127.0.0.1`, where it answers only the machine it runs on

- **Four capabilities that recorded `no view built for it yet` now have HTTP routes.** `backup_list`, `install_list`, `install_status` and `proxmox_guests` answer `GET /api/backup`, `/api/install`, `/api/install/{app}` and `/api/proxmox/guests`. Nothing that worked stops working — they are reads, and like every other read they are registered with or without a token. Anything branching on the registry's absence list will see four fewer entries. Three of the four were added because an action beside them could not be called without them; `proxmox_guests` was not, and [docs/compatibility.md](docs/compatibility.md) says why it was kept anyway

### ✨ Features

- the dashboard can run the fourteen actions that were waiting on a rule (#242, #263). They are on three tiers, decided by one question — can this be undone by doing something else? **Ten run on the click that asks for them**: a restarted container comes back, a started guest can be shut down, an extra archive is an extra file. **`docker_stop` and `proxmox_guest_shutdown` take an explicit `confirm`**, because the service is down until somebody starts it. **`backup_restore` and `install_purge` take the target's name typed back**, because a click cannot say which thing the operator meant to lose and neither comes back. Asking twice for the first ten would buy nothing and teach people to click through confirmations, which is what the other two tiers depend on not happening

- the tiers are frozen at 1.0 and the golden file records which one each route is (#242). It used to derive protection from the difference between a tokened and an untokened server, which can only say whether a token is needed — so all three tiers rendered as `token` and a capability moving between them was invisible. It reads the declared tier now

- the dashboard ran for exactly as long as somebody left a terminal open (#261). `watch install` hands the monitor to whatever the host already supervises and `serve` had no such path, so the dashboard was never up at the moment it would have been useful. **`homebutler serve install`** writes the same kind of user-level unit — a launchd agent, a systemd user unit — on `127.0.0.1:8080` unless `--host` and `--port` say otherwise, and `serve uninstall` is named in its own help text. Reinstalling on a different port needs `--force` and stops the running service first, because overwriting the file leaves launchd serving the old address. **The token is not in the unit**: a unit file is world-readable and `--token` is in `ps` for every user on the machine, so it is read from **`web.token`** in the config file — which `serve` itself now reads too. Installing on an address other machines can reach with no token configured is refused, and says both of the two things that fix it. `serve installed` reports the address by reading it back out of the unit the supervisor runs, so it cannot name a port nothing is listening on

- the Docker card can restart and stop a container, and the two do not ask the same way (#272). #242 gave fourteen actions routes, tiers and handlers, and no screen called any of them. Restart runs on the click that asked for it — the container comes back, and a second dialog would be asking about something that undoes itself. **Stop asks once, and says what it is asking**: the container will stay stopped and the dashboard has no way to start it again, because there is no start tool. That wording is the point. "Are you sure?" is the dialog people learn to click through, and the tier below this one — where `backup_restore` and `install_purge` need the target's name typed back — depends on them not having learned that here. Without a token no action appears at all: the routes are not registered, so a button would answer 404, which the screen cannot tell apart from a feature that does not exist

- the watch list can be changed from the screen that shows it (#272). Adding a target, removing one and checking every target now are the first tier — a target removed by mistake is a target added back, and a check that was not needed costs one poll — so all three run on the click that asked for them and none of them stops to ask. Two answers that were not errors now read as what they are: `watch add` for something already on the list says so instead of reporting a save, and `watch check` says whether it found anything rather than only that it ran. Adding a target while no service is installed says the obvious thing out loud, because the list records nothing until something polls it

- two actions were reachable, correct, and impossible for anyone but our own dashboard to call (#272). `backup_restore` takes the name of an archive and no route returned one. `install_purge` takes the name of an app and no route listed them. Our dashboard would have known those values because it fetched them from somewhere; any other caller had nowhere to fetch them from, and **that was about to be frozen at 1.0**. `backup_list`, `install_list`, `install_status` and `proxmox_guests` have HTTP routes now. Every route that acts on a named thing declares where the name comes from, and a test fails when that source is not a read this API exposes — the rule being that an endpoint taking an identifier exists alongside one producing it. The other thirteen absences stay absent: the line is not whether a read has a sibling but whether the write beside it can be used without it

- the dashboard has an Apps tab, and removing an app's data asks for its name (#272). The catalogue, what each app would bind, and installing, uninstalling and purging one — the three tiers on one screen. **Installing is not a button**: the pre-flight runs first, and a port that is already taken comes back as *"port 9443 is already in use by nginx"* beside the field that fixes it, because that is an answer and not a failure. **Uninstall and purge are deliberately different.** Uninstall stops the app and leaves its data, and runs on the click. Purge deletes the data and asks for the app's name typed back, because a click cannot say which thing the operator meant to lose. A status is fetched when a row is opened rather than for all fifteen apps on every visit

- Proxmox guests can be started, rebooted and shut down from the card that lists them (#272). The last of the fourteen. Start and reboot run on the click — a started guest can be shut down and a rebooted one comes back — and shutting one down asks once, saying that it stays off until somebody starts it again. A guest is addressed explicitly and never guessed: the `vmid` goes in the path and the `node` and `type` in the body, because the same `vmid` can exist on two nodes of a cluster. A template offers nothing, because Proxmox would refuse and a button that cannot work is worse than no button

- `doctor` now notices a dashboard that has drifted into answering the network with no token (#268). `serve install` refuses to bind past loopback without one, and that is a decision made once — the config file outlives it. Remove `web.token` afterwards and a dashboard installed on `0.0.0.0` with authentication keeps running without it: nothing fails, the service is not restarted, and the write routes stop being registered rather than start refusing, so from outside it is indistinguishable from one that was always read-only. It is a **fail**, not a warning, and the hint names both ways out because which is right depends on whether it was meant to be reachable. A unit that states no address at all is reported as something homebutler could not judge rather than assumed safe. `doctor` does not ask the supervisor whether the service is up — that would mean opening a socket, and this is the command people run when something is already wrong

### 🐛 Fixes

- an app that had simply never been installed answered HTTP 500 (#272). `GET /api/install/{app}` passed `install.Status`'s error straight through, and that error is what it returns for an app with no compose file — which is the ordinary state of fourteen of the fifteen apps in the catalogue. It answers `{"installed": false}` now. The route shipped one release earlier than the screen that would have asked it, which is how nobody found out

- `config validate` would have gone on ignoring any section added to the config (#261). `topLevelKeys` says it mirrors the yaml tags on `Config`, and nothing read the other half of that sentence — it decides what `config validate` prints and what a misspelled key is suggested against, so `web` would have been a section the file can set and the report never mentions, on the screen somebody opens precisely when a setting seems to be ignored. The claim is checkable, so it is checked now

### 📚 Documentation

- tool descriptions said what a tool is for and not what calling it does (#258). Glama grades every MCP tool definition it indexes, and ours came back the same way almost across the board: 5/5 on purpose, 2/5 on behaviour transparency and on usage guidelines. The three that scored above 4.0 were the only three with a second clause. Twenty-three descriptions now have one, each written from the code rather than from the name — `docker_stop` says nothing here starts it again, because there is no start tool; `alerts_history` says an empty list means nothing was recording rather than nothing went wrong; `report` says it moves the window every later comparison is measured from. The other twenty-one were left alone: `wake` sending a magic packet is complete as it stands, and conciseness is graded too. Tool names and input schemas are frozen at 1.0 and none of them changed

### ♻️ Internal

- coverage was measured, printed into a log nobody opens, and thrown away (#254). CI ran the whole suite a second time only to produce one line of stdout, so the slowest job in the build was doubled for a number nothing recorded — and nothing could say whether a change made it worse. It is one run now, the total lands on the checks page of the pull request that changed it, and the profile goes to Coveralls, which holds the previous value so the delta arrives while the diff that caused it is still on screen. The README carries the coverage and pkg.go.dev links, which are also the two things [avelino/awesome-go](https://github.com/avelino/awesome-go)'s submission CI rejects a project for missing

- `[Unreleased]` had been written twice, and the check for exactly this could not see it. #251 added a step that fails when `[Unreleased]` repeats a section heading, because `release-notes.sh` cuts a section whole. Two `## [Unreleased]` headings slip past it: the repeated `###` headings are one in each block, so there is nothing to find. The release PR renames a heading, singular — the second block would have stayed behind, and the notes, which run from the version heading to the next `## [`, would have ended there. Cutting notes from the file as it stood publishes the Features section and drops the Documentation one. CI now counts the heading as well

## [0.38.0](https://github.com/Higangssh/homebutler/compare/v0.37.0...v0.38.0) - 2026-09-21

**Three of `doctor`'s backup findings told you to run a drill, and nothing ever checked whether you had.** A backup nobody has ever restored looked exactly like one that passed an hour ago, because the advice was written down and no part of the build ever read it back. That turned out to be the shape of most of this release.

A mistyped argument was read by nobody and the shell was told the command had worked. No tool said what it answers with, so an agent branching on the reply was branching on something nothing had written down. And `--demo`, the first thing anybody points an agent at, had spent two releases answering with sentences after the typed fields replaced them.

```
$ homebutler doctor
⚠️ [backup] The newest backup has never been drilled
   The last drill was 93d 8h before the newest archive was taken, so what passed is not what you would restore from.
   → Drill again so the verdict is about the archive you actually have.
   $ homebutler backup drill --all
```

### ⚠️ Behavior changes

- **A command that takes no arguments now rejects one instead of ignoring it.** `homebutler report not-a-thing` printed a report and exited `0`; `homebutler mcp report` did nothing and exited `0`. Cobra accepts anything by default, so 28 commands took whatever they were given and read none of it — an unknown *flag* was caught and an unknown *word* was swallowed. They say what they take now, and a mistyped argument is an error. Anything scripted around a stray word being tolerated will start failing, which is the point: the exit code is the part a machine reads, and it was the part that lied

### ✨ Features

- every tool declares what it answers with, and a test fails when one does not (#251). The capability registry froze how a tool is called — its name, its arguments, what calling it may do — and said nothing about what comes back, which is the half an agent branches on. Each of the 44 now declares either the type it returns or that the shape is somebody else's and not ours to freeze: the Proxmox reads are decoded from the API into the struct they are emitted from, so `pveversion` and `cpuinfo` are Proxmox's names and freezing them would promise their format. The golden file records which, so a tool changing its answer is a diff. Getting the classification wrong is still possible; leaving it out is not

- `doctor` can finally ask the one backup question nobody else answers (#239). Its five `backup` findings were all about the archive file — readable, present, parseable, fresh, bounded — and none knew whether any of it had ever been restored. Three of them already ended by telling the operator to run a drill, and nothing checked whether the advice was taken, so a backup nobody had ever drilled looked exactly like one that passed an hour ago. A drill now leaves a record beside the backups, capped at 50 the way `watch` caps incidents, and `doctor` reads it: **no backup has ever been drilled**, and the sharper one, **the newest backup has never been drilled** — there is a drill and it predates the newest archive, so what passed is not what you would restore from. Both are warnings: never having drilled is where every install starts, and `--strict` in cron should not go red on day one for it. `backup drill --json` carries the same timestamp as `drilled_at`

### 🐛 Fixes

- the demo dashboard reported a state `doctor` cannot produce (#253). It showed **WARN** beside a failing finding and counted nine passing checks it did not list. `overallStatus` returns `fail` whenever anything failed, and the summary is counted from the findings rather than written next to them, so neither number could have come from a real run. It is also the screen the site's screenshot is taken from, which is how the last impossible number in this file got out. The shape checks cannot see this one — `"warn"` is a string where a string belongs, and only the relationship between the values is wrong — so a test now counts the findings and derives the status the way the product does

- the demo reported a mount going from 1.6 GB to 1.7 TB as a routine disk change (#249). The unit was wrong by a factor of a thousand: the same demo describes that mount as 1740 GB of 2000, so the previous reading was 1.6 **TB**. `--demo` is what [docs/mcp-server.md](docs/mcp-server.md) offers an agent to try first and what the dashboard screenshots are taken from, so the number was not only wrong, it was the first number a lot of people saw

- demo mode answered with the shape homebutler had two releases ago (#251). `--demo` is what [docs/mcp-server.md](docs/mcp-server.md) offers an agent to try first, so it is the first thing a lot of callers ever see from us — and its `report` returned `notable_changes: ["Demo baseline created"]`, a list of sentences, after #199 and #222 replaced exactly that with typed `kind`/`target`/`detail` and the counts beside them. An agent evaluating the claim that it would not have to parse prose was handed prose. It also showed a skipped comparison without `failed_collectors`, which is the false zero this release fixed, demonstrated. Seven tools were missing fields: `report`, `doctor`, `backup_drill`, `open_ports`, `inventory_scan`, `docker_logs` and `wake` — which answered with `target` where `WakeResult` has `mac`

- `install_app` answered with two different shapes (#248). A refusal returned `{status, issues}` and a success returned `{status, app, port, path, state}`, so an agent reading `app` got nothing on the branch where something went wrong — the branch it most needs to report. Every install outcome names the app it is about now, and `data_preserved` says which of uninstall and purge happened rather than being present on one and absent on the other

- demo mode showed a `config_validate` shape the product does not produce (#248). Its findings carried a `section` key; `config.Finding` has `field`. The demo exists so a caller can meet the real shape before it has a real machine, and it was built from a map literal that nothing compared against the type it was imitating. It builds the actual types now, and the error and warning counts come from the findings rather than being written beside them

- a `doctor` finding that said to drill would have sent an agent to take another backup (#239). `homebutler backup drill` had no entry in the command-to-tool map, so it fell back to the one for `homebutler backup` and named `backup_create`. Nothing had printed that command before, which is why it surfaced only when a finding started to. The test that walks doctor's commands checks they are *classified*, not that they are classified correctly — [docs/compatibility.md](docs/compatibility.md) now says so, and the drill forms are pinned

### ♻️ Internal

- CI fails when `[Unreleased]` repeats a section heading (#251). The existing check only walks version headings, so two pull requests each adding `### 🐛 Fixes` stacked up unnoticed — and `release-notes.sh` cuts a section whole, so the release page would have shown two Fixes blocks. Until now that merge happened because somebody did it by hand while preparing the release; the step that catches it is the one that used to be a person remembering

- eight tool results were `map[string]any` literals written at the call site (#248). A map has no name, so nothing recorded what those tools answer with, a renamed key looked like a new one, and two branches of the same tool could disagree — which is how the `install_app` defect above survived. `config_validate`, `watch_add`, `watch_remove`, `install_app`, `install_status`, `install_uninstall`, `install_purge`, `proxmox_script_command` and `inventory_export`'s mermaid answer have named types now. No key changed

### 📚 Documentation

- "no daemon" was not true, and the skill said it to agents (#260). `watch install` writes a systemd user unit or a launchd agent and starts it, so something does keep running — on the machine the operator installed it on. The claim that holds is the one the README already makes and the one that separates this from the tools that put an agent on every host: **nothing runs on the machines homebutler watches.** `skills/SKILL.md` says that now instead, and its `watch` section says plainly which part stays running and where. The social preview card carried the same word and now names the true claim

- the README offered `npx -y homebutler@latest` as a way to run homebutler without installing it, and that is not what it runs (#246). The npm package publishes one command, `homebutler-mcp`, which starts the MCP server — the section already said "npm (MCP server)" and the line under it read like a way to try the CLI. It now says what it launches

- the list of what the contract mechanism does not check gains the one it could never have caught about itself (#253). `-update` records the surface as it is, not as it should be, so a defect present when somebody regenerates becomes the golden and every later run defends it. The same shape turned up outside the repository on the same day: two copies of a screenshot were byte-identical, the comparison passed, and both showed a `doctor` state the product cannot produce. The rule the list keeps is that every entry is an accident that happened, with what it got past — a list of hypotheticals would be longer and nobody would read it

- `failed_collectors` was documented as one list when it is one per surface (#250). The compatibility table named `docker`, `ports` and `processes` without saying where those apply, and `proxmox_status` reports `version`, `cluster` and `resources` in the same field — so a caller that believed the table and met `version` was given a value the table said could not arrive. The row now says the set is per surface and names both, and notes that the dashboard's own refresh uses a different key entirely. The table also says plainly that the Proxmox reads return Proxmox's shape, which is not ours to freeze, while the envelope `proxmox_status` wraps them in is

- the config page never mentioned the legacy `alerts.yaml` (#245). `alerts` warns that the file is deprecated and says to move `rules`/`notify` into `config.yaml` — and the page a reader then opens listed four search paths, none of them that file, and said nothing about where the settings should go. It now says what the fallback is, quotes the warning, and names the two sections to move into

- the Proxmox page said the dashboard was read-only, and it edits the `proxmox:` endpoints (#245). Those carry an API token, so the page where somebody decides how much privilege to give one is the worst place for that sentence to be wrong. It now says what the dashboard can edit and what it still cannot: no guest action is on the HTTP surface, and the registry records which decision that is waiting on

- running homebutler inside an LXC or a VM reports on the guest, not the node (#245). [docs/docker.md](docs/docker.md) has said the equivalent about containers since the image shipped, and somebody arriving through Proxmox does not read the Docker page. The Proxmox page now says it in three sentences and links there rather than repeating it — to see the node, attach it under `proxmox:` as an API endpoint; to see other machines, `servers:` over SSH

## [0.37.0](https://github.com/Higangssh/homebutler/compare/v0.36.1...v0.37.0) - 2026-09-20

**A failed backup drill told cron the backup was fine.** `backup drill` exists to answer one question — does this archive come back? — and the answer left only through the screen: the command exited `0` whatever the verdict. Anyone running it on a schedule was being told a backup that does not restore had restored. The same shape turned up in `report`, which called a machine empty when it had failed to count it, and the reason both survived this long is that nothing in the build was looking at either. Three of the mechanisms that were supposed to be looking have been widened.

```
$ homebutler backup drill vaultwarden; echo "exit=$?"
  🚀 Boot: ❌ container failed to start
  ❌ DRILL FAILED
exit=1
```

### ✨ Features

- `report --json` says which collectors did not answer (#240). `failed_collectors` is an array of the collectors that failed on this run — `docker`, `ports`, `processes`. The snapshot already recorded this and the report never carried it

### ⚠️ Behavior changes

- **`running_count`, `stopped_count` and `public_port_count` are `null` when the collector behind them did not answer.** They were `0`, which meant both "none" and "not counted" — so `report --json` reported a machine with containers running as having none, and the only thing saying otherwise was a sentence in `warnings`. A consumer reading these as numbers can now meet `null`: it means the count was not taken, and `failed_collectors` names which collector. A machine that really has nothing running still gets `0`. Terminal output is unchanged.

- **`backup drill` exits non-zero when a drill fails.** It exited 0 whatever the verdict, so a cron entry or a CI step reading the exit status was told a backup that does not restore had restored. If you have the drill on a schedule and have been ignoring its exit code, you will start seeing failures — that is the point of the change, and the failures were already there. With `--all`, any single app failing fails the run. `--json` is unchanged and still prints to stdout, so a caller reading `passed` is unaffected. `doctor` exit codes are untouched.

### 🐛 Fixes

- the skill sent an agent to a shell for something a tool does (#243). "What needs a shell" listed `homebutler notify test`, while `notify_test` is an MCP tool and a dashboard button behind a token — and the skill's own sentence says shell commands are for the handful of things no tool exposes. That claim is checkable, so a test reads the list against the registry now instead of trusting it. `restore` stays on the page with the reason it is there: it writes over the data an app is running on, to a path the archive chose, and over MCP it refuses the archive's bind mounts because an agent has no way to name a host path it may write to

- every capability absent from the dashboard said it was waiting on #154, which shipped (#243). #154 gave the dashboard a write surface for **settings**; it decided nothing about running an action from a browser, and a container restart is not a setting. The fourteen now split by what they are actually waiting for: ten on a rule for running an action, four — the destructive ones — on [#242](https://github.com/Higangssh/homebutler/issues/242), which is a different question because data loss is behind it. The reasons are a closed set, a test rejects one written at the call site, and the golden file records them, so `GET /api/capabilities` cannot drift from what was decided

- the contract golden could not see a field becoming optional (#241). It read the json tag's name and discarded the rest, so `omitempty` never reached the frozen surface — a field that stopped always being sent looked identical to one that had not changed, while [docs/compatibility.md](docs/compatibility.md) froze "field names and types". Recording it named **41 fields that were already optional and had never been written down**. A line now reads `name?:type` for a key that may be absent and `name:?type` for a value that may be `null`, which are different things to a caller

- `report` said a machine had no containers when it had failed to count them (#240). The comparison was careful about this — a section whose collector did not answer is reported as `skipped` rather than called unchanged — but the status lines were rendered from the same absent collection and stated it as a number. `report --json` returned `running_count: 0` for a machine with containers running, and the only thing saying otherwise was a sentence in `warnings`, which the compatibility contract tells callers not to parse. The status line now reads `Containers: not collected — Docker did not answer`, `failed_collectors` carries the same thing as a typed field, and a "containers stopped" finding is no longer raised from a collection that did not happen. A machine that really has nothing running still gets the zero

### 📚 Documentation

- [docs/compatibility.md](docs/compatibility.md) says what the golden file does **not** check (#241). Descriptions beside a frozen vocabulary, the values inside a frozen type, a field that keeps its shape and changes meaning, and behaviour at the edges such as exit codes — each one listed because it was a real defect found by a person rather than by the mechanism. A mechanism running is not the same as a mechanism being enough, and 1.0 is easier to trust with the gaps written down than with them implied

- `backup drill` had no page (#238). It is the command that separates having a backup from being able to restore one, and [docs/backup.md](docs/backup.md) — the page about backups — never mentioned it. It now has the run, what each step actually does, that the cleanup happens whether the drill passed or failed, the cron entry that makes a failure visible, and what a passing drill does **not** prove: the app answering a health check on restored data is not every row being there

- the `doctor` category table claimed a finding that does not exist. `backup` was described as covering backups "never drilled", and nothing in `doctor` tracks whether an app has ever been drilled — the word appears only in the advice attached to other findings. The row now says what the five `backup` findings actually are, and the backup page says plainly that nothing remembers this, which is why the drill belongs on a schedule

## [0.36.1](https://github.com/Higangssh/homebutler/compare/v0.35.2...v0.36.1) - 2026-09-20

**1.0 promised to freeze the tool surface and the JSON schema, and nothing said which bytes.** That promise is why several changes landed before 1.0 rather than after, and the only way to find out a field had been renamed was to notice. [docs/compatibility.md](docs/compatibility.md) now says what is frozen, what is not, and what may still be added; a golden file in `internal/contract` says the same thing to the build. A renamed tool, a retyped field, a risk class that moved or a route that stopped requiring a token now fails a pull request with the lines that moved.

```
$ go test ./internal/contract
    the frozen surface changed.

      - docker_stop risk=destructive args=[name:string server:string] required=[name]
      + docker_stop risk=write args=[name:string server:string] required=[name]
```

> v0.36.0 was tagged and published nowhere. The release failed before it built
> anything: `make build-web` ran `npm install`, which rewrote
> `web/package-lock.json`, and GoReleaser will not build from a modified tree.
> The tag stays where it is — the Go module proxy had already fetched it — and
> 0.36.1 is that release. The build now installs from the lockfile rather than
> resolving the ranges again, and both workflows fail with the diff if a build
> step writes to the tree at all.


### ✨ Features

- write down the words a `doctor` finding can carry (#232). Every finding has a `category` and a caller is invited to filter on it, with no list to filter against — so an agent matching `backup` could not know whether `storage` would appear next release. The eleven are now a table in the README beside the eight change kinds, a test reads that table rather than a copy of it, and `docs/compatibility.md` freezes the vocabulary. One was renamed on the way: `collection` described homebutler's own collectors rather than anything about the machine being diagnosed

- `report --json` carries the values its status lines are written from (#222). `status` is an array of sentences — `CPU: 4.0% (4 cores), Memory: 1.2/8.0 GB (15%)` — so an agent that wanted the memory percentage had to split a string, which is the thing #199 removed one field over. The report now emits the system status and the container and port counts as fields. They are the snapshot's own values passed through rather than a new vocabulary: a second description of a machine's state beside `system.StatusInfo` would be two things to keep in agreement. `status` is unchanged and so is the report a person reads, byte for byte

- say what 1.0 freezes, in a form that can be checked (#216). `CONTRIBUTING.md` promised that 1.0 freezes the MCP tool surface and the JSON schema without saying which bytes, and the only way to learn a field had been renamed was to notice. [docs/compatibility.md](docs/compatibility.md) now says what is frozen, what is not, what additive change stays allowed, and the four steps for changing something frozen. `internal/contract` holds the same answer as a golden file, so a renamed tool, a retyped field, a moved risk class or a route that stopped requiring a token fails the build with the lines that moved

### ⚠️ Behavior changes

- **A `doctor` finding's `category` of `collection` is now `incomplete`.** Anything filtering on the old word needs the new one. It is the finding that says a collector did not answer, so the diagnosis is partial; the old name described the part of homebutler that failed rather than what it means for the answer.

### 📚 Documentation

- replace the demo at the top of the README . The old one was a thumbnail linking to a 34-second video from before the dashboard could edit anything. The new run-through shows what changed, the same answer as JSON with the kind as a field, doctor, a backup drill, and the report on a phone — and its text is captured output rather than transcribed: the generator reads the real `report`, `doctor` and `backup drill` from a demo host and only colours them
- drop the install demo, which showed `homebutler logs`, a command that does not exist, and five available apps where there are fifteen. Real `install list` output takes its place

### 🧹 Chores

- the release build wrote to its own working tree (#236). `make build-web` ran `npm install`, which resolves the version ranges again and may rewrite `package-lock.json`; GoReleaser refuses to build from a modified tree, so the release died before producing a single artifact and named only the file, not the step. It installs from the lockfile now, and raising a dependency is `make deps-update` — a deliberate act with a diff to review. Both workflows also fail with `git status` and the diff if any build step leaves the tree modified, so the next one of these says what wrote the file

- `golang.org/x/crypto` moves from 0.48.0 to 0.57.0 (#227), nine minor versions in the library every remote command's SSH connection runs through — including the host-key handling 0.34.0 changed. Checked against a real host before merging: key auth and the first-use trust prompt recorded the same fingerprint, a second connection verified against the stored key, and a password was still refused to a host that had not been trusted

## [0.35.2](https://github.com/Higangssh/homebutler/compare/v0.35.1...v0.35.2) - 2026-09-16

**The README said nothing had to be installed on the machines homebutler watches, and that was not true.** A remote command runs the remote binary, and when that binary is older than the command being asked for, the failure now says so instead of sending you to check an install that is already there. What is true is the stronger claim anyway: nothing runs on those machines between commands — no daemon, no open port, nothing listening.

```
$ homebutler report --server pi
error: [pi] the homebutler on pi is 0.8.0, and does not have `report`
  → This one is 0.35.2. Bring them level: homebutler upgrade
```

### 🐛 Fixes

- a remote running an older homebutler said only "unknown command" (#212). A remote command runs the remote binary, and when that binary predates the command being asked for, the hint sent you to check an install that is already there while the thing that was actually wrong — four releases behind — went unmentioned. It is easy to walk into, because the commands that existed back then still work: the setup looks correct until the first one that did not. The failure now names both versions and the command that fixes it. Nothing installed at all is a different problem and keeps its own answer, `deploy`, and the version is only asked for after a command has already failed — on the connection that is already open — so nothing is added to the path where things work

### 📚 Documentation

- the skill told an agent that reads were safe to call unattended, and stopped there (#218). A read changes nothing on the machine, which is what the class means and all the file said. What comes back is hostnames, internal addresses, what is listening, what is running and log contents — so a blanket "call these whenever" is permission to sweep every machine in the config and pull the result into whatever conversation is being answered. The file now says when a read is appropriate: the machine being asked about rather than all of them, `--all` and `inventory_scan` as answers rather than openings, and a summary rather than raw logs and port tables. It also says the two things easy to miss — a remote read is an SSH round trip to somebody's server every time, and "what changed" is what `report` answers without a sweep

- the published skill installed an unpinned executable and never told the agent when to stop (#213). ClawHub's scanner marked the listing *suspicious*, on a page whose whole argument is that an agent should get a classified interface rather than a shell — a verdict that argues against the thing it is listing. The install block names a version instead of `latest`, with the release checksums and how to check them, and the file now states what the classification means for the agent rather than only that it exists: read unattended, write when it follows from the request and say what changed, destructive never on its own initiative. A test keeps the pinned version equal to the newest release and fails if it goes back to a moving tag

## [0.35.1](https://github.com/Higangssh/homebutler/compare/v0.34.0...v0.35.1) - 2026-09-16

**The dashboard showed what every other tool already shows, and not the one thing homebutler is for.** The Report tab answers what changed since the last snapshot — what needs attention first, then the changes with the kind word each one carries, then the snapshot being compared against and how old it is — with `doctor` below it. An agent gets the same thing as typed JSON rather than sentences to parse, and there is a container image now, which reaches the machines in `servers:` over SSH and says plainly that it cannot see the host it runs on.

> v0.35.0 was tagged and published nowhere: the release failed while building the container image, before anything reached GitHub, npm, Homebrew or ghcr. The tag stays where it is — the Go module proxy had already fetched it, and moving a tag it has recorded breaks `go install` at that version for good. 0.35.1 is that release, with the image build fixed.

```
── Needs Attention ───────────────────────────────────────────
   ⚠️  Port :18078/tcp is now reachable from every interface, answered by vaultwarden (vaultwarden/server:latest)

── Notable Changes ───────────────────────────────────────────
   replaced  vaultwarden  recreated, 4f2a1c → 9b7e03, vaultwarden:1.32 → vaultwarden:1.33
   skipped   processes    not compared — the process collector did not answer
```


### ✨ Features

- publish a container image (#193). homebutler installed with `curl | sh`, Homebrew, npm and `go install` — every way except the one most of this audience reaches for first. `ghcr.io/higangssh/homebutler` is multi-arch and published by the release workflow, and it is the hub rather than the probe: it runs `serve` and reaches the machines in `servers:` over SSH, the path multi-server already uses — which means homebutler has to be on those machines, put there once with `homebutler deploy`, with nothing running there between commands. A server marked `local: true` is reported as not visible from a container rather than answered with the container's own `/proc`, because numbers that look right about the wrong machine are worse than none. `serve` refuses to bind beyond localhost from a container without `--token` — the image exists to be reached from another machine, which is exactly when an unauthenticated dashboard is wrong. `docs/docker.md` has the compose block, what each mount is for, and why a first connection to an untrusted host fails rather than trusting silently. That refusal is the first thing somebody running the image meets if they leave the token out:

  ```
  error: refusing to serve 0.0.0.0 from a container without --token: this dashboard would be
  reachable from the network with nothing in front of it
    → pass --token, or bind 127.0.0.1 and put a proxy in front
  ```

- show what changed on the dashboard, which is the one thing homebutler exists to say (#192). The tab a person opens on their phone showed CPU, containers and ports — what every tool on the shelf already shows — and not the comparison nobody else makes. The Report tab leads with what needs attention, then the changes with the kind word each one carries, then the snapshot being compared against and how old it is; a comparison that could not be made says so rather than reading as an all-clear. `doctor` is on the same screen, its findings ordered by severity, each with the command to copy and whether an agent can run it. Loading the tab saves nothing: `GET /api/report` compares without writing a snapshot, so a dashboard left open cannot prune the baseline you wanted, and saving one is a button behind the token

- read the comparison from somewhere else (#192). `GET /api/report` is what a status page, a script on another machine, or a Homepage `customapi` widget reads — `docs/web-dashboard.md` has the widget, showing what moved instead of a second CPU gauge

- `report --json` gives an agent the parts of a change rather than a sentence about it (#199). The README told an agent that the kind is one of eight words and that it is the same word in `--json`, so it could branch without reading prose. It was the same word, inside a sentence: acting on a `replaced` differently from a `disk` meant splitting on `": "`, and finding the container name meant hunting through prose that also held an em dash, an address and a port. Each entry now carries `kind`, `target` and `detail` alongside the `text` the terminal prints, `needs_attention` carries what it is about, and `suggested_actions` carry the command and the `runner`/`tool` classification from #157 — so an agent knows whether it can run the fix or has to ask a person. What a person sees is unchanged, byte for byte

- edit servers and Proxmox endpoints from the dashboard (#154). The Config tab listed the machines homebutler talks to and could change none of them, so adding a server meant finding the config file. A server can now be added, renamed, moved, switched between key and password, or removed with one confirmation, and the same for a Proxmox endpoint and its two tokens. Renaming is one operation rather than a delete and an add, so everything else about the machine stays where it is, comments included

- **a saved credential does not follow a server to a new address (#154).** A password is sent to whatever answers at the address in the file, and that address is a one-field edit — so changing it while leaving the password in place would hand the password to a machine it was never given for. Changing where a server or an endpoint points now requires sending its credential again, or clearing it first. The rule is in the config writer rather than in the form, so every caller meets it. A server that signs in with a key is not covered: the private key never leaves the machine, and its new address is trusted the first time homebutler connects, which the dashboard says out loud and `serve` writes to its log

### 🐛 Fixes

- the agent skill described a homebutler that stopped existing eight releases ago (#200). `skills/SKILL.md` is what an agent reads before running anything, and it called `watch` a live terminal dashboard (that is `watch tui`), `serve` read-only (editable since 0.33.0), and `trust` always required before a first connection (password authentication only, since 0.34.0). `doctor`, Proxmox, ntfy and Gotify, the change kinds and the `runner` classification were missing entirely, and ten of the 44 MCP tools were not listed. It now leads with the MCP server rather than teaching an agent shell commands — a skill that hands an agent `homebutler backup restore` as a shell string argues against the classification the product is built on. Two tests hold it: every `homebutler …` line resolves against the command tree, and every tool in the registry is named

- a host key that could not be recorded told you to run a command that would not work (#193). With `~/.ssh` mounted read-only — which is how the container image mounts it, deliberately — registering a new host key fails, and the hint said to register it manually. The same command hits the same read-only file. It now says the thing that can actually be done: trust the host where the key lives, then restart the container. Any other write failure keeps the hint it had, because restarting a container does not fix a `known_hosts` somebody else owns

- a port opened by a container was reported as answered by "an unidentified process" (#203). A port published by Docker is held by root's `docker-proxy`, and `ss -tlnp` only names the process for sockets the caller owns — so on Linux, run as an ordinary user, every container port was anonymous, which on a homelab machine is most of them. It was the `Needs Attention` line saying it, which is the judgement half of what homebutler exists for: "a port is open to every interface and I cannot tell you what is behind it" is the least useful version of the most important sentence in the report. The container is named from the mapping `docker ps` prints, collected in the same run and needing no privilege, and `report`, `ports` and `inventory` now agree about who owns a port. A port no container claims still produces a finding, and names `sudo ss -tlnp` as what would identify it. macOS was never affected, which is why it took a Raspberry Pi to find

### ⚠️ Behavior changes

- **`report --json` returns objects where it returned strings.** `notable_changes`, `needs_attention` and `suggested_actions` were arrays of sentences; each is now an array of objects, and the sentence is the `text` field of each one. Anything reading `report --json` needs `.text` where it read the string. This lands before 1.0 on purpose: after 1.0 the shape is one every consumer would be entitled to keep.
- **Changing a server's address, port or user from the dashboard needs its password again when one is saved.** The same applies to a Proxmox endpoint's host and its tokens. An endpoint whose token is read from a file cannot have its address changed from the dashboard at all, because the credential cannot be sent again from there — that one is still an edit to the config file.

## [0.34.0](https://github.com/Higangssh/homebutler/compare/v0.33.0...v0.34.0) - 2026-09-16
**homebutler sent an SSH password to a host it had never seen before, and nothing said so — a wrong address failed in exactly the same words as a wrong password.** Reaching a server whose host key was not yet in `known_hosts` meant trusting whatever answered there and then authenticating to it. Upgrade if any server in your config signs in with a password. Wake-on-LAN devices also became editable from the dashboard, on the writer that can now edit lists rather than only settings.

```
$ homebutler status --server nas
error: [nas] this host is not in ~/.ssh/known_hosts, and this server signs in with a password (192.168.1.20:22)
  homebutler will not send a password to a host it has not been told to trust: whatever answers at that
  address would receive it, and a wrong address looks exactly like a wrong password afterwards.
  → Check that the address is the machine you mean, then: homebutler trust nas
```

### 🔒 Security

- homebutler sent an SSH password to a host it had never seen before. Reaching a server whose host key was not yet in `known_hosts` meant trusting whatever answered at that address and then authenticating to it — twice over, because the connection that reads a new host key copied the client config credentials and all, so the password went out before the key was so much as written down. Whatever was listening received it in the clear: a machine reached by a typo, by a stale DNS record, or at an address changed by anyone who could edit the config file. Nothing afterwards said so, because a wrong address fails in exactly the same words as a wrong password.

  A password now stops at an unknown host and asks for it to be trusted deliberately, and the connection that reads a host key carries no credentials at all. Key authentication still trusts on first use, because the private key never leaves the machine and the worst a stranger learns is that somebody tried to reach them.

  Every release from 0.2.0 is affected, and the earliest ones more so: 0.2.0 to 0.5.0 did not verify host keys at all. [GHSA-9m45-9jjx-ph5c](https://github.com/Higangssh/homebutler/security/advisories/GHSA-9m45-9jjx-ph5c)

### ⚠️ Behavior changes

- **A server that signs in with a password has to be trusted before the first connection.** `homebutler trust <server>` shows the host key's fingerprint and records it, as it always has; what changed is that trust-on-first-use no longer covers password authentication. Servers that authenticate with a key are unaffected, and a server already in `known_hosts` is unaffected either way.

### ✨ Features

- add and edit Wake-on-LAN devices from the dashboard (#154). The Config tab listed the machines it could wake and could not add one, so putting a new device on the list meant finding the config file — and a magic packet is fire and forget, which makes a mistyped address a machine that simply does not turn on rather than an error anyone sees. A device can now be added, have its address corrected, or be removed with one confirmation, and an address that cannot be a MAC is refused before the file is touched, in the sentence `config validate` uses for the same mistake. Nothing has to be restarted: a target works as soon as it is saved

- the config writer can edit lists, not only settings (#154). Everything it could reach until now was a key under a key — a threshold, a notification channel. The machines, the wake targets and the Proxmox endpoints are lists, which is where the rest of the config lives, and an item in one is addressed by the name its owner gave it rather than by its position, so reordering the file in an editor does not point a save at the wrong machine

## [0.33.0](https://github.com/Higangssh/homebutler/compare/v0.32.0...v0.33.0) - 2026-09-15
**The dashboard could show every setting and change none of them — and on a phone it could not even open the screen they were on.** Someone reading an alert on their phone had to get to a terminal to change the threshold that sent it, or to fix the notification channel that did not. `serve --token` now makes that screen editable: thresholds, every notification channel, and a `Send test` that sends one real message and reports each channel separately, so a setup is confirmed working rather than assumed. Saves go through a writer that edits the lines it was asked to and leaves the rest of the file — comments, key order, and keys this version does not recognise — exactly where they were.

```
$ git diff ~/.config/homebutler/config.yaml
-  cpu: 90       # deliberately high
+  cpu: 75       # deliberately high
```


### ✨ Features

- add a config writer, so a setting can be changed without rewriting the file (#153). Nothing in `internal/config` could write: the only code that produced a config was `init`, which marshals a fresh struct over the whole path, dropping comments, key order and any key the running binary does not recognise. `config.Save` takes a typed patch of the fields being changed and edits the lines they live on, so a save that changes one threshold produces a one-line diff. It refuses when the file has changed on disk since it was read, so a save from one place cannot discard an edit made in another; it writes through a symlink to the real file, which is how a config kept in a dotfiles repository survives; and it validates the result before replacing anything. No caller yet — the dashboard's editing surface is #154

- edit alert thresholds from the dashboard (#154). The Config tab showed every setting and could change none of them, so the operator watching memory sit against a threshold had to leave the page and edit YAML to change a number the page was already displaying. Saving goes through the writer from #153, so the file keeps its comments, its key order and the keys homebutler does not recognise. A save carries the revision the page was built from: if the file changed on disk meanwhile — somebody editing it in a terminal — the save is refused and the page offers to reload rather than discarding their work. Notification channels are writable through `PUT /api/config/notify` on the same terms; the screen for them follows

- set up a notification channel from the dashboard, and find out whether it arrives (#154). The Config tab listed the six channels and could change none of them, so the person whose alert never arrived had to leave the page, open YAML and guess. Each channel is now a form: fill it in and save, clear a credential deliberately, or remove the channel with one confirmation. `Send test` sends one real message through every configured channel and reports each one separately — the setup that is never tested is the one that turns out to have been broken since the day it was written. The fields come from the same provider table the CLI and the config writer read, so a new channel appears here without this screen being told about it. A channel is written beside the ones already in the file and removed without touching them, and a section left empty by removing its last channel is filled rather than written a second time

- report whether a credential is set, never a stand-in for one (#154). `/api/config` sent `••••••` for a password, which is a value shaped like a credential and therefore one a caller could send back, writing the bullets into the file as the password. It now sends `set: true` or `set: false`, and a credential can be replaced or explicitly cleared but never read. Clearing is its own action, so an untouched input box cannot delete a working token

### 🐛 Fixes

- the dashboard's tabs could not be tapped on a phone (#154). The server picker is positioned out of the flow so it can sit at the right of a wide header. On a narrow one it covered the tabs rather than pushing them aside, so tapping `Config` opened the picker — on a phone, the settings screen could not be opened at all, and had not been since the dashboard shipped in 0.6.0. The config path, which has no spaces to break at, then made that screen wider than the screen it was on

- an `/api/` path that matched no route answered with the dashboard (#154). Write endpoints are deliberately not registered when `serve` runs without a token, but the single-page fallback replied 200 with HTML to anything under `/api/`, so a caller could not tell a missing endpoint from a working one until it tried to parse the page. Unmatched API paths now answer 404

### ⚠️ Behavior changes

- **The dashboard's wake button needs `--token`.** Sending a magic packet is a write, and #154 settled that every write on the dashboard requires one: `POST /api/wake/{name}` is not registered at all when `serve` runs without a token, along with the new settings endpoints. A dashboard started without a token is read-only, which it effectively was already — except that the wake button now says so instead of working. Start `serve` with `--token` and it comes back, along with the settings that can now be edited.
- **A test notification now arrives at high priority, through both the command and the `notify_test` tool.** The two built their own events, differing in the status the priority is derived from, so the same test reached a phone quietly or loudly depending on which one sent it. They now send one event, the one a triggered alert sends: checking a channel is checking the path a real alert takes, and whether it gets through quiet hours is part of that path. Anyone who tested through the MCP tool will see the priority go up.
- **`/api/config` returns `password_set` instead of `password`.** Anything reading the old field, which held `••••••` when a password was configured, needs the boolean instead.

## [0.32.0](https://github.com/Higangssh/homebutler/compare/v0.31.0...v0.32.0) - 2026-09-15
**The two push servers homebutler's own audience already runs were the two it could not send to, and the command for checking notifications never read the file the documentation puts them in.** ntfy and Gotify each take their own shape rather than a webhook payload, so reaching a phone that already had one meant writing a translator. Meanwhile `notify test` fell through to the deprecated `alerts.yaml` and answered `no notification providers configured` for a `config.yaml` that was correct.

```
$ homebutler notify test
  ✅ ntfy: sent
  ❌ discord: request to http://127.0.0.1:1 failed: dial tcp 127.0.0.1:1: connect: connection refused
  ✅ webhook: sent
```


### ✨ Features

- add the `notify_test` MCP tool, and let `doctor` point an agent at it (#157). `doctor` reports a configured-but-untested notification setup with the command `homebutler notify test`, which no tool could run — so the finding arrived at an agent marked `runner=cli`, meaning "a person has to do this in a terminal". It now reads `runner=mcp`, and the tool reports one result per channel rather than one error for all of them, which is what #177's per-channel errors made possible. `notify test` also gained `--json`, which is how the tool reaches a remote server

- send to ntfy and Gotify (#177). The two push servers people self-host to receive exactly this kind of message were the two homebutler could not reach, so getting a notification to a phone that already runs one meant pointing `notify.webhook` at something that translated the payload. Neither accepts it as-is — ntfy wants the message as the request body with the title and priority as headers, Gotify wants `{title, message, priority}` with an application token — and both now arrive at a priority derived from the event: an alert that triggered arrives high, a recovery does not. Tokens travel in a header rather than the URL, so a failed request cannot put one in a log (#176). `docs/configuration.md` documents every channel, which it did not before

- report which channel a notification failed on (#177). `alerts test-notify` decided that by looking for the channel's name in the error text, so a Discord failure quoting a URL that contains `webhook` was counted as a webhook failure as well. `SendAll` returns errors that carry their channel and the command reads that, which is also what stops the problem growing as channels are added

### 🐛 Fixes

- read `notify:` from the config file in `notify test` (#177). The command that exists to check notification delivery never loaded `config.yaml`, so it fell through to the deprecated `~/.homebutler/alerts.yaml` and reported "no notification providers configured" for a config that was correct and in the documented place. Found while testing ntfy against a real server

- let an agent act on what `doctor` reports (#157). `doctor` hands back the command that repairs each finding, in a field called `command`, and for some of them no MCP tool could run it — so an agent's only honest answer was to ask the operator to open a terminal, which is the situation homebutler exists to remove. Every finding now says who can carry its command out: `runner` is `mcp` with `tool` naming the tool, `cli` when homebutler can do it and no tool exposes it, or `shell` when the command is not homebutler's at all. `watch_add`, `watch_remove` and `alerts_history` close most of the gap, and a test fails the build if a new finding arrives with a command in neither list

- add `watch_add`, `watch_remove` and `alerts_history` to the MCP tools (#157). "This keeps dying, watch it" had no tool, though every part of reading the result did, and `watch_history` was exposed while `alerts history` was not. `watch install` deliberately stays out: the unit it writes records the path of the binary that installed it, so an agent running homebutler through `npx` or a container would install a service pointing at a cache directory that later disappears — the service dies quietly and `doctor` reports the same finding again, with nothing to show that anything was installed

### ⚠️ Behavior changes

- **`doctor --json` findings carry two more fields, `runner` and `tool`.** Both are omitted when empty, so a consumer reading known fields is unaffected; one that rejects unknown fields will need them added before upgrading.

## [0.31.0](https://github.com/Higangssh/homebutler/compare/v0.30.0...v0.31.0) - 2026-09-13
**A dashboard with ten machines paid ten SSH round trips in series, and a notification that could not connect wrote the bot token into the log.** The overview fetched the server list and then each server's status one after another, so the wait was the sum and one slow host stalled every machine behind it in the loop. Separately, a transport failure returns the whole request URL in its message, and the URL is the credential — Telegram's bot token sits in the path, and a Slack, Discord or webhook address is the secret in full.

```
before   → notify error: request failed: Post "https://api.telegram.org/bot<token>/sendMessage": dial tcp: ...
after    → notify error: request to https://api.telegram.org failed: dial tcp: ...
```

### ✨ Features

- read every server in one request, with the age of each reading attached (#166). The overview asked for the server list and then fetched each server's status one after another, so ten machines meant ten SSH round trips in series every fifteen seconds and one slow host stalled every machine behind it in the loop. `GET /api/overview` collects them in parallel behind a four-second deadline and answers with the freshness envelope #146 settled for Proxmox: `current`, `stale` with the last reading that worked and how old it is, or `unavailable` when there has never been one. A machine that is briefly unreachable keeps showing the numbers it had, labelled, rather than going blank

### 🐛 Fixes

- keep the bot token and webhook URL out of the log when a notification cannot connect (#176). A transport failure returns `*url.Error`, whose message is the whole request URL, and `postJSON` wrapped it — so `→ notify error:` carried a Telegram bot token, or a Slack, Discord or webhook address, which is itself the secret. With `watch` installed as a service that line goes to journald or the launchd log, and into every log someone pastes when asking for help. The scheme and host survive, so which channel is unreachable stays answerable, and the path and query — where every provider keeps its secret — do not. **Rotate any token or webhook URL that has already been written to a log**

- parse older incident filenames so prune and doctor agree on what counts (#169). Filenames without the millisecond and hex suffix — the form homebutler wrote before the current layout — were skipped by `ListIncidentRefs`, so `max_incidents` never reached them and `doctor`'s incident count under-reported the directory. Both shapes are named explicitly now; a name that fits neither is still left alone

### ⚠️ Behavior changes

- **`/api/servers/{name}/status` no longer returns the SSH error.** It answered with the message written for a terminal, which names the address and port, `~/.config/homebutler/config.yaml`, `~/.ssh/known_hosts` and whatever the remote command printed. The body is now one sentence derived from a failure class — `unreachable`, `host_key`, `authentication` or `remote` — and the detail goes to the server's log. Anything parsing that body for text will need the class instead.
- **Older-format incident files are pruning candidates.** `PruneIncidents` previously only deleted names it could parse in the current layout, so April-era files like `ghostmeet-backend-1-20260410-174933.json` were immortal. After this they count toward `max_incidents` and can be removed on the next `SaveIncident` when over the limit — data the operator cannot get back. **Back up `~/.homebutler/watch/incidents` before upgrading** if the history there matters.
- **`doctor`'s `N of M incidents kept` can rise on an unchanged directory.** It now counts every parseable name, including the older form, so a `--strict` cron that was green can start warning without anyone touching the machine.

## [0.30.0](https://github.com/Higangssh/homebutler/compare/v0.29.1...v0.30.0) - 2026-09-12
**The dashboard was the least capable interface homebutler ships, and switching on authentication broke it outright.** An agent could list containers, read incident history, run a backup drill and shut down a Proxmox guest. A person with the dashboard open got six cards, no view of anything `watch` had recorded, and — if the server was started with `--token`, which is the only supported way to reach it from another machine — a page that loaded and then failed every request inside it.

```
GET /api/capabilities
  40 capabilities · 10 reachable from the dashboard · 30 carrying a recorded reason why not
```

### ✨ Features

- describe what homebutler can do in one place, and derive the dashboard's routes from it (#164). The capability registry — forty entries carrying a risk and the targets each can be pointed at — was private to `internal/mcp`, which made the MCP tool list the only place the answer existed: the dashboard had its own hand-written routes and no way to know it reached ten of the forty. It moves to `internal/capability`, every entry now records whether the dashboard reaches it and why not when it does not, and `serve` registers the exposed ones from that rather than from a second list. `GET /api/capabilities` returns the whole picture, absent half included

- show what `watch` recorded in the dashboard (#165). A new Watch tab lists the incidents on disk newest first — restart count, exit code, OOM kill, and whether the restart was classified as flapping — and opening one fetches the logs captured before the container died, which is the reason `watch` takes them before the restart rather than reading them afterwards. It also shows what is on the watch list, and says when nothing is installed to poll it, in the words `doctor` already uses for that state. Read-only, and local to the machine `serve` runs on

### 🐛 Fixes

- carry the token in the dashboard, so `--token` no longer turns it into a page of error cards (#163). `requireAuth` guards `/api/*` and the frontend sent no `Authorization` header, so a token left `/` loading and every card inside it failing — the only two states were exposed without authentication, or authenticated and broken. The dashboard now asks for the token once, keeps it in that browser, and sends it on every request. A 401 is answered by one screen instead of each card reporting a failure it cannot explain, including when the server is restarted under a different token while the page is open, and a token the server refuses is not kept

## [0.29.1](https://github.com/Higangssh/homebutler/compare/v0.29.0...v0.29.1) - 2026-09-12
**`init` sent every new user's second command to an error.** The wizard has offered `homebutler tui` since the day after the TUI was added, and no version has ever had that command — the TUI was `homebutler watch` at the time and is `homebutler watch tui` now. It survived six months because the screen appears once, on a machine being set up for the first time, and the people who saw it had no reason to assume the tool was wrong rather than themselves.

```
  Try it out:
    homebutler status
    homebutler watch tui
```

### 🐛 Fixes

- offer `watch tui` rather than `tui` after `init` (#159). The wizard has printed `homebutler tui` since it was written and that has never been a command — the TUI was `homebutler watch` at the time and is `homebutler watch tui` now. Every command the wizard offers is now checked against the command tree by a test, because this screen appears on a machine being set up for the first time and nobody runs it twice, which is how it went six months without anyone saying so

## [0.29.0](https://github.com/Higangssh/homebutler/compare/v0.28.0...v0.29.0) - 2026-09-09
**Twice homebutler answered with something the reader could not act on.** A binary built without the dashboard — `go install`, or `make build` from a checkout — still embedded the tracked `.gitkeep`, which counted as content, so `serve` answered `/` with a directory listing of one dotfile and the page written to explain exactly that could not be reached. A malformed fingerprint or an unreadable CA file left Proxmox with no failure class at all, so the dashboard, `doctor` and `watch` each decided separately what a config mistake meant.

```
$ go install github.com/Higangssh/homebutler@latest
$ homebutler serve
$ curl -s localhost:8080/
<pre>
<a href=".gitkeep">.gitkeep</a>
</pre>
```

### ✨ Features

- add `configuration` and `response` Proxmox failure classes (#149). The dashboard labels the precise class, doctor names the configuration fields to check, and watch records it

### 🐛 Fixes

- say the dashboard is missing instead of listing a directory when the binary was built without it (#152). `go install` and a plain `go build` embed `web_dist` with only its tracked `.gitkeep`, which counted as content, so `serve` answered `/` with an autoindex of one dotfile. "Built" now means `index.html` is present, and the page names the repair for each route in: the release binaries and `install.sh` ship the dashboard, a checkout gets it with `make build-all`

### ⚠️ Behavior changes

- **Malformed fingerprints and unreadable CA files now report as `configuration` rather than `tls`.** Proxmox incident history, alerts, and `/api/proxmox/status` consumers that match `tls` should also handle `configuration`.

## [0.28.0](https://github.com/Higangssh/homebutler/compare/v0.27.0...v0.28.0) - 2026-09-05
**`doctor` knew six things it never said, and the dashboard could show you yesterday's cluster without mentioning that it was yesterday's.** Nothing was installed to poll the watch list; notifications were configured and switched off; a config holding plaintext secrets was readable by everyone; a container held the Docker socket, which is host root wearing a container's clothes; an endpoint had been left accepting any certificate after a debugging session; incident history was one restart from discarding the oldest. Every one of those was already in data homebutler had.

```
⚠️ [watch] 1 target(s) on the watch list and no service installed to check them
⚠️ [notifications] Notifications are configured and switched off for watch
⚠️ [docker] portainer mounts the Docker socket
❌ [config] Config holds plaintext secrets and is readable by others (0644)
```

### ✨ Features

- report a watch list that will tell nobody (#147). Three gates stand between an incident and a message and two are closed by default — `watch.notify.enabled` is false, and `notify_on: flapping` means a single restart is not sent — while `doctor` only checked the third, whether a channel exists at all. The person that failed is the one who did the work: configured Telegram, ran `notify test`, saw it arrive, installed the service, and was covered except for a flag nobody mentioned. When notifications are on, `doctor` now also states what the current `notify_on` will and will not send, because the value alone does not tell an operator which incidents reach them
- show whether each Proxmox dashboard snapshot is current, partial, stale, unavailable, or not configured (#106). Refresh timestamps now come from the server with the data, partial collectors keep readable results visible, and a failed refresh retains the last readable snapshot with only its safe failure class
- report a running container that mounts the Docker socket (#99). A container with `/var/run/docker.sock` mounted can create containers on the host as root — it holds host root however unprivileged it looks — and homebutler installs one itself, since `install portainer` mounts the socket and nothing has mentioned it since. Costs one `docker inspect` per running container and stops at the first collector failure rather than retrying per container
- report a Proxmox endpoint left on `insecure: true` (#99). #62 settled that it should be "last and loud"; it was last, and loud nowhere — no runtime warning, no `config validate` finding, and no check. A debugging session that was never undone is what a periodic check is for
- report incident history approaching its limit (#99). #101 bounded the directory; knowing how full it is before the pruning starts discarding history someone wanted is the other half. Explicitly unlimited history is a choice and is not flagged
- tell the operator when nothing is installed to watch what they asked to be watched (#99). A watch list with entries and no supervisor is the state that makes every other monitoring feature silent — no incidents recorded, no notifications sent, nothing for `report` to compare against — and it was also the only way to never learn `watch install` exists. The finding says plainly that it checked whether a service is installed rather than whether it is running: a stopped unit is a state this cannot see, and asking systemd or launchd on every `doctor` run is a side effect the command should not grow quietly
- report a config file that holds plaintext secrets and is readable by others, in `doctor` (#99). The check already existed in `config validate` and in `Load`'s refusal; the decision now lives in one exported function that all three call rather than three copies of `perm&0o077`

### 🐛 Fixes

- redraw the report card, which had stopped matching the command it illustrates. It showed `New public port(s) detected — verify these are intentional.`, a sentence removed in #137, and had no `Needs Attention` section at all — so the picture at the top of the README showed the diff without the judgement that decides which of it matters. `TestRenderedChangeBlock` now pins every section the card shows rather than only the change block, which is why the drift went a release unnoticed

### ⚠️ Behavior changes

- **`/api/proxmox/status` reports refresh failures as HTTP 200 with a freshness body instead of HTTP 500 or 502.** API consumers should inspect `status`, `failure_class`, and the per-collector fields; readable snapshots can now be retained and returned as `stale`
- **`doctor` runs on a config the other commands refuse.** A config holding plaintext secrets with open permissions is refused by `Load`, which meant the one command whose job is to explain what is wrong was also the one that would not start. `doctor` now parses it anyway and reports the permissions as a failure; every other command refuses exactly as before

## [0.27.0](https://github.com/Higangssh/homebutler/compare/v0.26.0...v0.27.0) - 2026-09-03
**`report` learned what changed and then said nothing about which of it mattered.** `Needs Attention` was filled entirely from thresholds on the current reading — memory over 85%, a disk over 85% — so a service that stopped being local and started answering on every interface produced two ordinary lines in the section below it and nothing above. The suggested actions still compared counts, so they could not name the port or the container, and a port that changed hands without changing the count suggested nothing at all.

```
── Needs Attention ───────────────────────────────────────────
   ⚠️  Port :8080/tcp is now reachable from every interface, answered by gitea — it was not before

── Suggested Actions ─────────────────────────────────────────
   → Verify :8080/tcp should be reachable from every interface, answered by gitea.
```

### ✨ Features

- diagnose each configured Proxmox endpoint in `doctor` with read-only requests (#105). `doctor` said nothing about Proxmox before this; now every endpoint gets one finding, using the same `DefaultView` call `proxmox status` makes, so the two never disagree about what a token can reach. TLS, authentication, authorization, and transport failures stay distinguishable, and the action `doctor` prints never suggests widening a token to Administrator to make a check pass — it names the read-only PVEAuditor role instead
- require a separate credential for Proxmox guest actions (#107). `action_token_id` plus `action_token` or `action_token_file` configures a second, optional token used only for start, reboot, and shutdown; reads, the dashboard, and the read-only MCP tools keep using the existing token. `config validate` warns when the action credential is the same token as the read one, since that defeats the separation. See [Proxmox setup →](docs/proxmox.md) for creating the second token with a least-privilege ACL
- add the MCP 2026-07-28 `server/discover` RPC, per-request metadata validation, version mismatch errors, result typing, cache hints, and deterministic tool ordering
- decide what is worth acting on from what changed, not only from the current reading (#136). `Needs Attention` was filled entirely by thresholds — memory over 85%, a disk over 85%, a count of stopped containers — so a service that stopped being local and started answering on every interface produced two ordinary lines in `Notable Changes` and nothing above them. A port that became publicly reachable, a container that was recreated and did not come back, and a container that stopped since the last report are now named there. They are derived from the snapshots rather than from the rendered change lines, because the detail column is prose and nothing that decides what matters may depend on its wording
- name what to do and to what, instead of counting (#137). `New public port(s) detected — verify these are intentional` became `Verify :8080/tcp should be answering from gitea.`, and a stopped container now comes with the command to look at it. The old actions compared `PublicPortCount` and `StoppedCount`, so they could not name anything — and a port that changed hands without changing the count suggested nothing at all, which is the blind spot #58 closed one section above
- collapse the attention list when a reboot stops everything at once. Thirty stopped containers were thirty lines in the section a person reads first; they are now one line naming three and counting the rest

### 🐛 Fixes

- stop offering back the protocol version that was just refused (#133). `UnsupportedProtocolVersionError` listed every revision homebutler implements, including the legacy one the client had put in `_meta` — and the spec asks a client to pick from that list and retry, so an obedient one loops. The error now lists only what may appear in `_meta`; `server/discover` still advertises both eras, because a dual-era server genuinely can be reached either way
- keep a kernel thread's name intact so the filter can recognise it (#59). Only an absolute path is reduced to its base name now — `/usr/bin/node` still becomes `node`, and `kworker/R-rcu_g` stays whole
- report one line when one port opens. Docker publishes on both address families, so a single container starting printed `new :8099/tcp` twice with nothing to tell the two lines apart. Changes that render identically are now dropped from both the human output and `--json`; this is not the grouping rule, which collapses different changes and stays human-only
- say what happened to a replaced container rather than only which identifiers changed. `replaced nginx — 7d4a91f0aa11 → 91be0322bb22` was two hashes where a sentence belonged; it now reads `recreated, 7d4a91f0aa11 → 91be0322bb22`. The detail column is prose for a person and the identifiers are the evidence behind it — the kind is what anything reading `--json` branches on
- name the snapshot being compared against in the report header. "What changed" covered the last hour or the last three weeks depending on when `report` last ran, and nothing said which

### ⚠️ Behavior changes

- **Guest start, reboot, and shutdown fail with `no action credential configured for Proxmox endpoint "..."` until `action_token_id` and `action_token` (or `action_token_file`) are added to the endpoint.** There is no fallback to the read token and no compatibility flag — reusing it defeated the reason this credential is separate in the first place
- **`doctor` now makes outbound network calls, one per configured Proxmox endpoint.** A host that is slow to answer or unreachable makes `doctor` take noticeably longer, and `--strict` cron jobs now exit non-zero for a Proxmox host that is merely rebooting or firewalled, not only for problems on the local machine
- modern requests use stateless per-request metadata; legacy `initialize` requests continue to negotiate legacy protocol versions

## [0.26.0](https://github.com/Higangssh/homebutler/compare/v0.25.0...v0.26.0) - 2026-09-03

**`report` compared counts and remembered no processes, so a container replaced by a different container read as no change and "what started running since yesterday" had no path to an answer.** The snapshot on disk held the full container and port lists all along; the diff read four integers off it and threw the lists away. `processes` was collected, rendered, and discarded entirely.

```
── Notable Changes ───────────────────────────────────────────
   gone      vaultwarden   was running
   new       gitea         now running
   replaced  nginx         7d4a91f0aa11 → 91be0322bb22
   replaced  python3       same name, different invocation
   state     7 containers  postgres, redis, grafana, +4
   port      :8080/tcp     vaultwarden → gitea
   disk      /             +2.4 GB since last report
```

### ✨ Features

- compare containers and listeners by identity rather than by cardinality (#58). Containers are matched by name and then by container ID, image and state; listeners by bind address, port number and protocol, then by the process answering on them. The address is part of a listener's identity: without it a service moving from `127.0.0.1` to `0.0.0.0` — the change in this section with the largest consequence — reads as no change at all. The case this exists for is `replaced` — a container recreated under the same name, which leaves every count identical and was therefore invisible. `docs/report.md` is new and states what earns a line and what is deliberately suppressed: uptime strings, CPU and memory, and restart counters that moved without a state change, because a report nobody reads is worse than no report
- collapse more than five changes of one kind into a line that names three and counts the rest. Grouping and truncation happen only in the human renderer — `--json` carries every change, ungrouped, because a person needs the section readable and anything parsing the output needs all of it
- skip the comparison, and say so *in the section*, when a collector did not answer for either snapshot. Diffing against a snapshot taken while Docker was down would otherwise report every container as gone — and putting the caveat only in a trailing warning would hand anything reading `notable_changes` an all-clear the report cannot stand behind
- track processes across runs (#59). A process is identified by its executable name and a hash of its full invocation, so a name that appears, disappears, or comes back running something else is reported — `python3 /opt/old.py` becoming `python3 /opt/new.py` is a `replaced` rather than silence. Identical invocations collapse to one identity, because eight workers sharing a command line are one thing running and a pool resizing is a resource signal rather than an arrival
- ignore processes that have not been running for a minute. This threshold was measured rather than chosen: two runs thirty seconds apart on an idle machine reported `new head` and `new sed`, which was the shell pipeline reading the report. A process held back is reported on the next run, by which time it has earned the word "new"

### 🔐 Security

- keep the executable name and a twelve-character hash of the invocation, never the command line itself. Command lines carry secrets in flags and `~/.homebutler/reports/snapshots/` has never had to be handled as a credential store. `ProcessInfo.Command` is excluded from JSON, so neither the `processes` command nor its MCP tool gains the field

### ⚠️ Behavior changes

- **`notable_changes` no longer contains the count lines** `Running containers: N → M`, `Stopped containers: N → M` or `Public ports: N → M`. They are replaced by one entry per change, shaped `kind: subject — detail`. Anything matching on the old strings needs updating; the field is still `[]string` and the JSON schema is unchanged
- **The human report leads with `Notable Changes` rather than `Current Status`.** Current status is context for what moved above it, not the headline. `--json` is unaffected — field order in the document has not changed
- **Snapshots are larger.** On a desktop macOS with 639 distinct process identities a snapshot is about 50 KB, against 2 KB before; a Linux server running a few services is well under that. At the default `--keep 30` that is roughly 1.5 MB of history in the worst case measured. No cap is imposed — the measurement did not call for one — but it is worth knowing before turning `--keep` up

## [0.25.0](https://github.com/Higangssh/homebutler/compare/v0.24.0...v0.25.0) - 2026-09-02

**Every permission failure homebutler can hit printed the operator's next command last.** `backup`, `restore`, `install` and `upgrade` all led with the raw syscall error and put the one line that mattered underneath it — and the detail could not simply be dropped, because there was no way to ask for it back. This release inverts the order and adds the flag that makes dropping it safe.

```bash
$ homebutler backup --to /mnt/nas --service jellyfin
error: cannot create backup dir /mnt/nas — rerun with: sudo homebutler backup --to /mnt/nas --service jellyfin

$ homebutler backup --to /mnt/nas --service jellyfin --verbose
error: cannot create backup dir /mnt/nas: mkdir /mnt/nas/backup_20260902_143012.812/volumes: permission denied

  ⚠️  Try: sudo homebutler backup --to /mnt/nas --service jellyfin
```

### ✨ Features

- lead a permission failure with the command that fixes it, and add the global `--verbose` / `-v` flag (#45). The raw Go error came first and the hint trailed it, so the only actionable line arrived behind a syscall message nobody can act on. `HintError` carries what failed, the cause and the hint in separate fields and the display layer chooses between them, which meant every hint had to become a command that works when it is typed: `restore` names the archive the operator passed rather than a path inside the temporary directory it had already deleted, `backup` keeps `--to` and `--service` so obeying the hint does not quietly back up every service to the default location, and a registry write that fails after `docker compose up` has already gone through points at ownership instead of proposing a reinstall of something that is running. Thanks to [@lenny-ts](https://github.com/lenny-ts)

### ♻️ Refactoring

- give Proxmox failures a class the caller can branch on (#111). API errors were flat strings, so anything wanting to tell a TLS failure from an expired token had to match on message text. Nothing user-facing moves — every message is byte-identical and the token masking is untouched — but #104, #105 and #106 each independently need that distinction and would each have invented their own. The class is applied where the failure is made rather than where it is caught, which is what keeps certificate pinning typed: Go does not wrap a `VerifyPeerCertificate` callback's error, so a fingerprint mismatch is invisible to a check made downstream. Thanks to [@gsaraiva2109](https://github.com/gsaraiva2109)

### ⚠️ Behavior changes

- **Permission errors no longer print the underlying cause by default.** They lead with what failed and the command to rerun, and `--verbose` brings back the cause and the hint together. Anything parsing homebutler's stderr for the old shape needs updating
- **`--verbose` is forwarded to remote servers rather than stripped**, on the grounds that detail asked for locally should come back from the far side too. A remote host still on 0.24.0 or older answers `unknown flag: --verbose`, which surfaces as a failed remote command — upgrade the fleet together, or leave the flag off when the target is older

## [0.24.0](https://github.com/Higangssh/homebutler/compare/v0.23.1...v0.24.0) - 2026-08-31

**The largest files homebutler writes were the only ones nothing ever deleted, and the safety of restoring them belonged to a program homebutler merely invoked.** `backup` wrote an archive on every run with no retention of any kind — fine while a person types the command, and the first thing to hurt whoever puts it in cron. Restore, meanwhile, held its destination only because GNU tar and bsdtar decline dangerous member names on their own; nothing in this repository asserted it and no test covered it. Separately, the MCP server had been answering every handshake with the first protocol revision ever published.

```yaml
backup:
  dir: /mnt/nas/backups/homebutler   # the spelling the docs have always shown, now read
  retention:
    max_archives: 7
    max_bytes: 20GB
```

### ✨ Features

- bound the backup directory with `backup.retention` (#102). `backup` wrote an archive on every run and nothing ever deleted one — the largest files homebutler writes, and the only ones with no limit at all, which is fine until somebody puts the command in cron. `max_archives` caps the count and `max_bytes` caps the total, because ten archives can be 200MB or 200GB and a disk guarantee is what the cron case actually wants. Both are off by default: a pruned incident costs some history, while a pruned backup can be the last copy of data that no longer exists, so this is the one store you opt into bounding. Pruning runs only after a backup is written, never after a failed one, and names each archive it removed
- warn in `doctor` when the backup directory is large and has no retention configured. Keeping everything is only a safe default while something says when the directory has outgrown what was expected, and `doctor` checked that a backup was *recent*, which says nothing about one that has been growing since the day it was created
- negotiate the MCP protocol version instead of declaring the oldest one that exists (#85). Every `initialize` was answered with `2024-11-05`, the first revision ever published, and the client's requested version was never read at all. homebutler now implements `2025-11-25`, `2025-06-18`, `2025-03-26` and `2024-11-05`, answers with the one the client asked for when it is among them, and with the newest otherwise. Nothing was broken by the old behaviour — a server may answer with any version it supports — but it was the oldest thing it could conformantly say, and clients cap their behaviour to it

### 🐛 Fixes

- answer `ping` (#85). "The receiver **MUST** respond promptly with an empty response" — initiating a ping is optional, answering one is not, and homebutler came back with `-32601 method not found`, which a client is entitled to read as a dead connection
- name a backup down to the millisecond (#115). The name stopped at the minute, so two backups started inside the same minute resolved to the same path and the second silently replaced the first, both reporting success — `backup --service a` followed by `backup --service b` left only `b`, with nothing to show `a` had been taken. Seconds were not enough either: a small project backs up fast enough that consecutive runs land in the same second. An archive that somehow already exists is now refused rather than overwritten, and the check runs before any work so a refusal leaves nothing behind
- read `backup.dir`, the setting `docs/backup.md` has documented all along. The schema only ever had the top-level `backup_dir`, so a config copied out of the documentation parsed without complaint and then wrote to the home directory — an operator pointing backups at a NAS got neither the destination they asked for nor any sign they had not. Both spellings are read, and `backup_dir` keeps working

### 🔐 Security

- check archive member names in homebutler rather than relying on `tar` to decline them (#87). `restore` and `backup drill` extracted with `tar xzf -C <dir>`, which held the destination only because GNU tar and bsdtar strip a leading `/` and skip members containing `..` of their own accord. Nothing here asserted it and no test covered it, so a host with a different tar would have lost the property with no signal. Extraction is now done in homebutler, and a member that is absolute, that climbs out of the root, that is a hard link to a file outside the tree, or that is written through a symlink an earlier member of the same archive planted, fails the restore instead of being skipped
- drop AppleDouble sidecars instead of restoring them as files. Archiving on macOS splits a file carrying extended attributes into the file plus a `._<file>` sibling, and `bsdtar` absorbs the sibling on the way back out — so taking extraction off `tar` meant those siblings started landing in restored volumes as files that were never in the source. A member is only dropped when it actually carries the AppleDouble magic, so a real file named `._notes` still restores

### ♻️ Refactoring

- consolidate the `ss` and `lsof` parser tests into `internal/ports` and un-export the parsers (#38). The fixtures lived in `internal/inventory` on the mistaken belief that parsing lived there, which forced `ParseLinuxOutput` and `ParseDarwinOutput` to be exported purely so another package's tests could reach them. The replacement tests also stopped indexing into `ports[0]` and `ports[2]`, which was asserting parser ordering as much as parser output. Thanks to [@lenny-ts](https://github.com/lenny-ts)
- derive a mount's archive path in one place (#92). `mountHasPayload`, `restoreMount` and `backup drill` each rebuilt `volDir/sanitizeName(name).tar.gz` independently, and the first two agreeing is load-bearing: `mountHasPayload` decides whether the containment check runs at all, and `restoreMount` decides what gets written. They agreed by identical code rather than by construction

### ⚠️ Behavior changes

- **Backup archives are named `backup_<date>_<hhmmss.mmm>.tar.gz`**, where they were `backup_<date>_<hhmm>.tar.gz`. Existing archives are untouched and still list and restore; anything matching on the old name shape will need updating
- **An archive member that would be written outside its destination now fails the restore**, where `tar` skipped it and reported success. A restore that was quietly dropping members will now stop and name the member it refused. Mounts already restored before the failure stay restored — a mount target that was never permitted is still reported under `refused` and skipped, because that is an operator configuration answer; a member that lies about where it belongs is the archive being untrustworthy, and continuing to read from it is not the safe response

### 🧪 Tests

- cover the four escapes the extractor now refuses, and the behaviour it has to preserve: file modes, modification times, symlinks, ownership when running as root, and a directory stored read-only whose contents must still be written into it
- cover retention against the cases that decide whether it is safe — an unconfigured policy that deletes nothing, count and size limits together, a limit smaller than a single archive, and files in the directory that are not backups

## [0.23.1](https://github.com/Higangssh/homebutler/compare/v0.23.0...v0.23.1) - 2026-08-30

**`--allow-bind` could be walked out of by the archive it was meant to contain.** The check that a bind target sits inside a permitted root compared paths as text, and text does not follow symlinks. One archive with two bind mounts defeats it without needing anything to exist on the host beforehand: the first restores normally inside the permitted root and its payload plants a symlink there, the second names that symlink as its source, and the extraction follows it wherever it points. Upgrade if you have ever run `homebutler restore --allow-bind` on an archive from anywhere but your own machine.

```bash
brew upgrade homebutler
curl -fsSL https://raw.githubusercontent.com/Higangssh/homebutler/main/install.sh | sh
```

### 🔐 Security

- resolve symlinks before deciding a bind target is inside a permitted root (CWE-59 / CWE-22). The containment check now runs per mount, immediately before that mount is written, because the symlink that breaks it does not exist until an earlier mount in the same archive has created it — a check made once up front cannot see it. The path that was checked is the path extracted into, and a target whose real location cannot be resolved is refused rather than assumed safe. A permitted root that is itself a symlink is resolved too, so naming one keeps working

Found by [@gsaraiva2109](https://github.com/gsaraiva2109) (#91). This defeats the containment added in v0.22.1 for GHSA-v8mc-vpp8-jr4p; versions v0.22.1 through v0.23.0 are affected. Named volumes and `backup drill` were never in scope.

### ⚠️ Behavior changes

- **A bind target that resolves outside every `--allow-bind` root is now refused**, where before only its spelling had to be inside one. A restore that used to write through a symlink out of the permitted root will now list that mount under `refused` and say where it resolved to. This is the intended containment, but it is a restore that will do less than it did before

### 🧪 Tests

- cover the two-mount escape end to end through `Restore`, a bind target that is an existing symlink out of the root, and the case that must keep working: a permitted root that is a symlink, with the target inside what it points to

## [0.23.0](https://github.com/Higangssh/homebutler/compare/v0.22.1...v0.23.0) - 2026-08-30

**Two things homebutler could see but not act on, and one it could not see at all.** A Proxmox cluster was readable and nothing else — no way to start a guest, no way to shut one down, and invisible in the dashboard entirely. And monitoring ran as two processes that did not know about each other: the loop that detected a container crash had no way to act on it, while the loop that could act never saw crashes.

```bash
homebutler proxmox guest shutdown --node pve1 --type lxc --vmid 105 --confirm
homebutler watch start
```

### ✨ Features

- start, shut down and reboot QEMU and LXC guests, and look up the status of a task already submitted. `shutdown` is Proxmox's graceful operation, not its `stop`, which cuts power and can leave a filesystem behind it — and `homebutler docker stop` is already graceful, so the same verb had to keep the same meaning across the CLI. Every action takes an explicit endpoint, node, type and VMID and refuses to run without `--confirm`, which is checked before the token is read. A successful action reports the task it submitted, never that the guest finished (#90)
- show a Proxmox cluster in `homebutler serve`: nodes, unified QEMU and LXC guests, storage, quorum. A section that could not be read renders as unavailable rather than as zero, so an ACL-limited token does not look like an empty rack (#79, #95)
- print the install command for a Proxmox Community Script, pinned to one commit, with a warning that it is not reviewed by homebutler and runs as root. homebutler never fetches or runs it. The catalogue lookup and the pin are the tedious part; the trigger stays with a person (#62, #94)
- run restart detection, resource thresholds and remediation rules in one process. `watch start` is now the monitoring process rather than half of one, with a single set of notification providers (#97, #98)

### 🐛 Fixes

- refuse a container name shaped like a flag before deciding whether to run locally or on a remote host. `docker_restart` with `name: "--help"` and a `server` set used to come back with homebutler's help text, exit zero, and read as a restart result — while the same call refused locally. Validation now runs once, ahead of the routing, and `docker_logs` gets the same treatment for `lines` (#83, #88)
- act on restart incidents with the rules engine. Remediation ran in the alerts process and restart detection ran in the watch process, so #49 fixed which target kinds `restart` understands without connecting the two halves. Same process now, and the rules engine is given the incident history so a target already flapping is not restarted further into it

### ⚠️ Behavior changes

- **`proxmox status --json` and the `proxmox_status` MCP tool report `failed_collectors: ["resources"]`** where a token is ACL-limited enough that `/cluster/resources` returns no nodes, guests or storage at all. A connected cluster always has at least one node, so an entirely empty response is a permission result rather than a real one, and three empty lists were the wrong way to say so. Anything parsing `failed_collectors` should account for the widened meaning
- **`watch start` now also checks CPU, memory and disk** against the thresholds in `alerts:`, which have had defaults of 90, 85 and 90 all along. An operator who ran `watch start` and `alerts --watch` side by side can stop running the second one; `alerts --watch` is unchanged and still does thresholds on their own

### 📝 Documentation

- add Proxmox to the README, which had never mentioned it across three merged pull requests. The command block had drifted past `report`, `inventory` and `notify` as well, and `restore` gained `--allow-bind` in v0.22.1 without the flag list following (#96)
- fill in the MCP tool table, which had been missing every Proxmox tool since #78

### 📦 Distribution

- allow a CI run to be started by hand. GitHub created no workflow run at all for one pull request, and the only way to get the checks `main` requires was to close and reopen it, which leaves a pair on a contributor's timeline that reads like a rejection (#93)

## [0.22.1](https://github.com/Higangssh/homebutler/compare/v0.22.0...v0.22.1) - 2026-08-26

**`restore` wrote to filesystem paths chosen by the backup archive.** `manifest.json` lives inside the archive being restored, so every path it declares belongs to whoever built that archive. homebutler trusted them. Restoring a backup you did not create yourself could create or overwrite any file the archive named — `~/.ssh/authorized_keys` was demonstrated — and through the volume path it could do so as root. Upgrade if you have ever run `homebutler restore` on an archive from anywhere but your own machine.

```bash
brew upgrade homebutler
curl -fsSL https://raw.githubusercontent.com/Higangssh/homebutler/main/install.sh | sh
```

### 🔐 Security

- refuse filesystem targets that only the archive asked for (GHSA-v8mc-vpp8-jr4p, CWE-22 / CWE-73). `restoreMount` extracted a bind mount to `m.Source` straight from the manifest, with no check that the path had anything to do with the operator. Bind targets are now restored only under a root named with `--allow-bind`, and refusals are reported rather than dropped
- reject volume names that are really host paths. `sanitizeName` guarded the archive filename lookup while the raw `m.Name` reached `docker run -v <name>:/target`, so a manifest naming `/etc` bind-mounted the host into a container the daemon runs as root — arbitrary write as root for anyone in the `docker` group, with no `sudo` prompt to notice. Volume names must now match Docker's own grammar
- refuse every bind mount over MCP. An agent has no way to name a host path it is permitted to write to, so `backup_restore` restores named volumes only

Reported by [@0xW41th](https://github.com/0xW41th). `backup drill` was never affected: it extracts into an isolation directory under a sanitized name and never reads `m.Source`.

### ⚠️ Behavior changes

- **Restoring a bind mount now requires `--allow-bind <path>`.** A backup you created yourself restores as before once you name the path it came from; the archive can no longer choose it for you. `restore --json` gains a `refused` array, and the human output lists what was declined and why, so a restore that did less than expected says so rather than reporting fewer volumes

### 🧪 Tests

- cover the reported path, the `..` escape out of an allowed root, and the volume names that reach `docker run -v` as host paths — alongside the cases that must keep working: real volume names, and a bind target the operator named

## [0.22.0](https://github.com/Higangssh/homebutler/compare/v0.21.2...v0.22.0) - 2026-08-24

**Two guards that were never running now run.** `watch` could detect a systemd or pm2 incident and had no way to act on one, so `action: restart` on a service failed with a docker error about a container that does not exist. And `config.Load` refuses a world-readable config holding plaintext secrets, but only ever looked at `servers[].password` — a config whose only credential was a Telegram bot token or a Slack webhook was never checked at all, which is the common case rather than a rare one.

```bash
homebutler inventory show --filter exposed
homebutler watch history --limit 10 --container nginx
homebutler watch list --json
```

### ✨ Features

- restart systemd units and pm2 apps from an alert rule. A rule carries `kind: docker` (default), `systemd` or `pm2`, written on the rule rather than resolved from the watch list so that restarting a host service is something asked for in the config rather than implied by a name appearing in another file (#49)
- warn at `alerts --watch` startup when a systemd restart rule is configured and homebutler is not running as root, rather than leaving it to be discovered when the rule first fires. `systemctl` needs root or a polkit rule, and a remediation that silently no-ops is worse than one that was never configured
- expose `watch_history`, `watch_list`, `processes` and `config_validate` over MCP, closing the gap where the README's own "why did this service restart at 3 AM?" was the question an agent could not ask (#54)
- add `--json` to `watch list`, which only ever printed a table, and `--limit`, `--container` and `--logs` to `watch history`
- accept `--filter` on `inventory show`, which advertised "same as scan" while rejecting the flag (#60, thanks @lenny-ts)
- record which collector failed in `Inventory.Failed` and the report snapshot, so an empty result can be told from a missing one. The exposed filter now withholds its `(none)` line only when the port scan itself failed, rather than whenever anything did (#69)

### 🐛 Fixes

- check permissions on a config whose only credential is a notification token. `hasSecrets` now walks the config for fields declaring themselves secret instead of naming the ones it knows, so the next credential-bearing section is covered by tagging its field rather than by remembering a list somewhere else (#61)
- tag credential fields `json:"-"` so they cannot be serialized at all. Nothing serializes a config today, but that was a property of the call sites rather than of the types
- collapse the two lists of supported inventory filters into one. Adding a filter to the slice and forgetting the renderer produced `unsupported filter "listening" (supported: exposed, listening)` — an error naming the value it had just rejected (#60, thanks @lenny-ts)

### ⚠️ Behavior changes

- **A config holding a notification credential with permissions looser than `0600` is now refused on load.** Telegram, Slack, Discord and generic webhook credentials all count. This check has always existed; it simply never ran for these fields. If homebutler starts refusing a config it used to accept, `chmod 600` it — the credential was readable by every user on the machine
- **A target that is flapping is no longer restarted automatically, including Docker targets.** Restarting something already in a restart loop feeds the loop, and most systemd units carry `Restart=always`, so homebutler restarting them fights systemd's own backoff. The thresholds are the existing `watch.flapping` ones, and the skip is reported rather than counted as either success or failure
- **`homebutler inventory scan --filter exposed` prints `(none)` in cases where it previously printed nothing.** It used to withhold the line whenever any collector had failed, so a host with Docker down and a healthy port scan finding nothing exposed was told nothing at all
- `watch list` says "No targets being watched" rather than "No containers", matching the rest of the command since systemd and pm2 support landed

### 📝 Documentation

- add `SECURITY.md` and enable private vulnerability reporting. Until now, anyone finding a vulnerability had a choice between a public issue and an email address the repository does not publish
- write down in `CONTRIBUTING.md` what homebutler accepts: the two-tier bar, what a new target has to prove, and what is waiting until 1.0
- document what is deliberately not exposed over MCP — `trust`, `upgrade`, the daemons, and `deploy` — so the omissions read as decisions
- document the `kind` field, the privilege requirement and the flapping interaction in the README

### ♻️ Internal

- make the MCP capability registry decide what a tool can be pointed at. `remoteSupport` read as the gate and was not one: nothing consulted it, and the real decision lived in the argv switch. They agreed by coincidence; they now agree structurally, before 1.0 freezes the surface (#56)
- fix demo mode advertising six tools it could not run (#56)
- give `report` and `doctor` the same answer about which ports are public (#57)

### 📦 Distribution

- validate the MCP Registry manifest before anything is published. v0.21.0 and v0.21.1 each spent a tag learning one rejection, because the only thing that read `server.json` was the registry itself, in the last step of the release, after the binaries and the npm package had already gone out

## [0.21.2](https://github.com/Higangssh/homebutler/compare/v0.21.1...v0.21.2) - 2026-08-23

**Second attempt at the MCP Registry listing.** v0.21.1 cleared the description limit and was then rejected with a 403: the registry grants publish rights to `io.github.<login>/*` from the GitHub OIDC token and keeps the login's casing, while `server.json` claimed `io.github.higangssh/homebutler` against a grant for `io.github.Higangssh/*`.

```bash
npx -y homebutler@latest
```

### 🐛 Fixes

- declare the server namespace with the repository owner's actual casing, in both `server.json` and the `mcpName` the npm package carries. The registry reads `mcpName` to confirm ownership of the package, so correcting one without the other would have traded the 403 for a different rejection at the same step. Nothing else about v0.21.1 changes

### 🧪 Tests

- derive the expected namespace from `repository.url` and assert `server.json` matches it, casing included
- assert the npm package's `mcpName` and the server name agree

## [0.21.1](https://github.com/Higangssh/homebutler/compare/v0.21.0...v0.21.1) - 2026-08-23

**Patch release to complete the MCP Registry listing.** v0.21.0 published its binaries, Homebrew tap and npm package, then failed on the last step of the release: the registry rejected a `server.json` description three characters over its 100-character limit. That step shipped in v0.21.0 itself, so the rejection means homebutler has never appeared in the registry at all.

```bash
npx -y homebutler@latest
```

### 🐛 Fixes

- shorten the `server.json` description to 94 characters so the MCP Registry accepts it. Nothing else about v0.21.0 changes; the binaries, tap and npm package are identical

### 🧪 Tests

- assert in CI that the `server.json` description fits the registry limit, and that the server version and its npm package version agree. Both constraints were previously only enforced by the registry, at the end of a release that had already published everything else

## [0.21.0](https://github.com/Higangssh/homebutler/compare/v0.20.0...v0.21.0) - 2026-08-23

**Three commands were confidently answering the wrong question.** `watch check` called systemd and pm2 targets clean without inspecting them, `report` counted fewer public ports than `doctor` did on the same scan, and a failed first connection blamed the host key rather than the reason it failed.

```bash
homebutler inventory scan --filter exposed
```

### ✨ Features

- add `inventory scan --filter exposed` to answer "what is reachable from outside" without reading the whole tree, reusing the container-owner and dedupe logic the default view already has (#51, thanks @lenny-ts)
- surface collection warnings in the filtered view, so a failed port scan never renders as an authoritative empty list
- expose `watch_check` over MCP, so an agent can ask what broke and not just what changed. Classified `riskWrite` rather than `riskRead`, since it records container state and saves any incident it finds (#55)
- cap incident history with `watch.retention.max_incidents`, default 200. `SaveIncident` wrote one file per incident and nothing ever deleted them, so the watch directory grew fastest exactly when something was wrong — a service restarting every 30s wrote roughly 2,880 files a day, each carrying 100 lines of captured logs (#50)
- align and colour the `report` and `doctor` output, with colour dropped automatically when piped, redirected, or run from cron (#42)

### 🐛 Fixes

- report what `watch check` actually inspected. It only examines docker targets — systemd and pm2 need a previous poll to compare against — but the skip was silent and the count included every registered target, so a watch list holding one systemd unit printed "Checked 1 container(s). No restarts detected." having looked at nothing (#46)
- count `[::]` and empty-address binds as public in `report`, which used its own inline comparison while `doctor` and the new exposure filter used `ports.IsPublicBind`. The same scan produced two different answers
- warn when `serve` binds to any wildcard address. The check matched only `0.0.0.0`, so `--host ::` exposed the dashboard with nothing printed
- don't blame the host key when the TOFU connection fails (#44)
- name the build matrix jobs after the platform they build. All four reported as "Build ()", so a cross-compile failure gave no way to tell which platform had broken (#53)

### ⚠️ Behavior changes

- **`watch check` now reports zero for a list it cannot inspect.** A watch list holding only systemd or pm2 targets previously read as a clean bill of health. It now prints what was checked, lists what was skipped, and points at `homebutler watch start`, which does monitor them
- **`PublicPortCount` in `report --json` rises on hosts with IPv6 wildcard listeners**, and now matches `doctor`. Anything comparing the two across versions will see the corrected value
- **`serve --host ::` now prints the exposure warning** it should always have printed
- **Incident files are pruned to the newest 200.** Existing directories are trimmed on the next write. Set `watch.retention.max_incidents` to change it; a negative value keeps everything. Files that cannot be parsed are never deleted

### 📝 Documentation

- write down which contributions homebutler accepts in `CONTRIBUTING.md`: the two-tier bar, what a new target has to prove, and what is waiting until 1.0
- replace the README `report` and `doctor` blocks with hand-written SVG terminal cards, since a fenced code block cannot show the colour that does most of the visual work (#43)
- add `doctor` to the tool table in `docs/mcp-server.md`, missing since it shipped in v0.19.0
- lead the README with what homebutler actually prints, and restore the logo and mascot placement

### 📦 Distribution

- publish releases to the MCP Registry after the npm step that proves ownership, now that `modelcontextprotocol/servers` has retired its third-party list (#52)
- drop the Go Report Card badge, which rendered as "go report | retired" after the service shut down and told every visitor the project was abandoned
- add the social preview card

### ♻️ Internal

- consolidate `isPublicBind` into `internal/ports` (#47)
- move the docker-only rule for `watch check` onto `Target.CheckSupported` so callers stop duplicating it

## [0.20.0](https://github.com/Higangssh/homebutler/compare/v0.19.2...v0.20.0) - 2026-08-18

**Config that fails silently now speaks up.** This release adds `homebutler config validate` and fixes three ways configuration could be ignored without producing any error at all — including a form documented in this project's own README that never worked.

```bash
homebutler config validate
homebutler config validate --strict
homebutler config validate --json
```

### ✨ Features

- add `homebutler config validate` to check the config file without starting a server, watcher, install, or remote connection
- report which file was used and which of the four resolution rules selected it
- report what homebutler made of each top-level section, so a section the file never set reads as `not set`
- flag keys that do not match the schema, with a did-you-mean suggestion at the top level, since `yaml.Unmarshal` drops them without a word
- treat a `--config` path that does not exist as an error rather than falling back to built-in defaults
- validate server names, hosts, ports, auth modes and duplicates, wake MAC addresses, alert thresholds, incomplete notify providers, `watch.notify_on` and `cooldown`, and the case where watch notifications are enabled with no provider configured to deliver them
- support `--strict` to exit non-zero on warnings as well as errors

### 🐛 Fixes

- load the config file in `watch start`, which never called `loadConfig()` and so could never reach the notify settings in `config.yaml` (#31)
- read the flat `watch.enabled` / `watch.notify_on` / `watch.cooldown` form the README has always documented; those keys were nested under `watch.notify` in the schema and were being dropped, leaving watch notifications off for anyone who configured them from the docs
- populate `PID` in the Linux port parser, which discarded the pid that `ss` already reports while the macOS parser kept it (#36)

### ⚠️ Behavior changes

- **watch notifications may start arriving after upgrading.** A config using the flat `watch.*` keys was silently running with notifications disabled; those settings now take effect as written
- **`homebutler ports` prints `process/PID` on Linux**, matching what macOS already printed. `nginx` now reads `nginx/5678`. The `pid` field in `--json` output is populated rather than empty

### 📝 Documentation

- document `config validate` in the README and `docs/configuration.md`, including the two silent-failure cases it exists to catch
- note that both the flat and nested `watch` forms are read, and that the nested block wins when a file contains both
- remove `output: json` from `homebutler.example.yaml`; it is not a config key, and JSON is a per-command flag
- correct the backup directory key in `docs/configuration.md` from `backup:` / `dir:` to `backup_dir:`

### 🧪 Tests

- add fixture-based tests for Linux `ss` and macOS `lsof` port parsing under `internal/inventory/testdata/` (#29, thanks @lenny-ts)
- cover multi-process `ss` entries, where a socket lists several pids and the first must win
- add 27 tests for config validation, covering resolution sources, missing files, unknown keys at any depth, every value check, and both `watch` config forms

### 📦 Distribution

- mark `cobra` and `go-isatty` as direct dependencies
- fail CI lint when `go.mod` is not tidy

## [0.19.2](https://github.com/Higangssh/homebutler/compare/v0.19.1...v0.19.2) - 2026-07-07

**Patch release to complete npm distribution.** This release carries the same remote deploy asset-name fix as v0.19.1 and republishes through the full release pipeline after refreshing npm credentials.

```bash
homebutler deploy --server pve1
homebutler deploy --all
```

### 🐛 Fixes

- keep GitHub-backed deploy downloads on the versioned release asset path used by GoReleaser

### 📦 Distribution

- publish the npm wrapper for the deploy download fix after refreshing the GitHub Actions npm token

## [0.19.1](https://github.com/Higangssh/homebutler/compare/v0.19.0...v0.19.1) - 2026-07-07

**Remote deploy downloads now match published release assets.** This patch fixes `homebutler deploy` so fresh remote installs download the versioned archives produced by GoReleaser.

```bash
homebutler deploy --server pve1
homebutler deploy --all
```

### 🐛 Fixes

- resolve the latest release version before GitHub-backed deploys so versioned assets such as `homebutler_0.19.1_linux_amd64.tar.gz` are downloaded instead of missing unversioned names
- require versioned release downloads and checksum lookups to prevent regressions to `releases/latest/download/homebutler_<os>_<arch>.tar.gz`

### ♻️ Changed

- split MCP capability metadata into a dedicated registry for cleaner server wiring

### 🧪 Tests

- add release download coverage for versioned asset paths and empty-version rejection
- verify with targeted remote/cmd tests, full test suite, build, and diff checks

## [0.19.0](https://github.com/Higangssh/homebutler/compare/v0.18.1...v0.19.0) - 2026-05-10

**Doctor check for the messy middle of self-hosting.** This release adds a read-only `doctor` command that turns common homelab risks into clear findings and next commands.

```bash
homebutler doctor
homebutler doctor --strict
homebutler doctor --json
```

### ✨ Features

- add `homebutler doctor` for resource pressure, stopped containers, public listeners, backup hygiene, notification readiness, and report baseline checks
- support `--strict` for CI/cron usage and `--backup-max-age` for backup freshness policy
- expose doctor through MCP, including remote server routing and demo responses
- support `doctor --all` summary output across configured servers

### 🧪 Tests

- add doctor unit coverage for healthy output, high memory/disk, stopped containers, public listeners, backup errors, missing backups, stale backups, invalid backup timestamps, and human output
- verify doctor on macOS and Linux arm64 Raspberry Pi
- run full test suite, build, JSON smoke test, and cross-compile check

### 📝 Documentation

- document doctor in README core workflows and command list

## [0.18.1](https://github.com/Higangssh/homebutler/compare/v0.18.0...v0.18.1) - 2026-05-03

**More useful MCP operations, cleaner ClawHub identity.** This patch expands the MCP server with operational tools and renames the published OpenClaw skill from `homeserver` to `homebutler` while keeping the old slug redirected.

```bash
homebutler mcp --demo
npx clawhub install homebutler
```

### ✨ Features

- expand MCP operations with additional homelab tools for reports, inventory, installs, backup drills, and related server workflows
- add demo responses for the expanded MCP tool surface

### 📝 Documentation

- polish the README header
- refresh MCP documentation for the expanded tool set
- rename the ClawHub skill identity from `homeserver` to `homebutler`
- ignore local `requirements.md` planning files so they are not committed accidentally

## [0.18.0](https://github.com/Higangssh/homebutler/compare/v0.17.0...v0.18.0) - 2026-04-29

**Your homelab gets a butler report.** This release adds a concise `report` command that snapshots server state, compares it with the previous run, and turns system health, containers, and public ports into a readable next-action summary.

```bash
homebutler report
homebutler report --keep 7
homebutler report --no-save
homebutler report --json
```

### ✨ Features

- add `homebutler report` for a butler-style health report with current status, needs attention, notable changes, and suggested actions
- create a baseline snapshot on first run, then compare future reports against the latest previous snapshot
- store report snapshots under `~/.homebutler/reports/snapshots/`
- add retention with `--keep` (default 30, minimum 1) so snapshots do not grow forever
- add `--no-save` for preview-only report runs
- support JSON output for automation and AI workflows

### 🎨 Branding

- add the HomeButler mascot to the README while keeping the existing logo as the official mark

### 🧪 Tests

- add report coverage for baseline creation, diff output, retention pruning, no-save behavior, and minimum keep handling
- verify the report command with real local runs, full test suite, race tests, build, lint, and CI

### 📝 Documentation

- document `report`, retention, preview mode, and JSON usage in README

## [0.17.0](https://github.com/Higangssh/homebutler/compare/v0.16.1...v0.17.0) - 2026-04-26

**Map your homelab before you fix it.** This release adds an inventory/topology view that turns system status, Docker containers, and open ports into a readable CLI map or Mermaid diagram.

```bash
homebutler inventory scan
homebutler inventory export --format mermaid
homebutler --json inventory scan
```

### ✨ Features

- add `homebutler inventory scan` and `homebutler inventory show` for a human-readable server inventory
- add `homebutler inventory export --format mermaid` for topology diagrams in GitHub, Obsidian, docs, and AI workflows
- connect Docker-published host ports back to the containers that expose them
- split app ports from system ports, show public vs local bind hints, and dedupe duplicate IPv4/IPv6 listeners
- keep Docker and port collection best-effort by surfacing warnings instead of failing the whole inventory scan

### 🧪 Tests

- add focused inventory collection, rendering, Mermaid, JSON, Docker port mapping, and dedupe coverage
- verify inventory on macOS and a Linux arm64 Raspberry Pi

### 📝 Documentation

- document inventory commands, tree output, and Mermaid export in README

## [0.16.1](https://github.com/Higangssh/homebutler/compare/v0.16.0...v0.16.1) - 2026-04-17

**Safer defaults and smoother watch notifications.** This patch tightens config and secret handling, adds a clearer `notify test` entry point, and keeps the watch-first config UX intact.

```bash
homebutler notify test               # send a test notification
homebutler watch start               # monitor processes with the watch-first flow
homebutler config path               # confirm the unified config location
```

### ✨ Features

- add `homebutler notify test` as the main notification test entry point while keeping `alerts test-notify` for backward compatibility

### 🔐 Security

- tighten config and secret handling, including stricter permissions for generated config files and secret-containing files
- reject insecure config file permissions when plaintext passwords are present
- use constant-time bearer token comparison in the web server
- write backup copies of compose and `.env` files with stricter permissions

### 🐛 Fixes

- guard watch notifier config lookup to avoid nil edge cases
- keep the unified config UX centered on `~/.config/homebutler/config.yaml` with legacy fallback support and deprecation warning for old paths
- remove the abandoned `monitor` wrapper experiment in favor of the `watch`-first UX
- clean up dead code and formatting around utility/config handling

### 🧪 Tests

- align config permission coverage with the tightened secret-handling behavior
- finish staticcheck nil-guard cleanup around alert/notification code paths

### 📝 Documentation

- refresh README watch guidance and notification config examples
- refresh `llms.txt` summary and remove stale internal planning documents

## [0.16.0](https://github.com/Higangssh/homebutler/compare/v0.15.0...v0.16.0) - 2026-04-10

**Understand why your processes keep dying.** Automatic crash analysis with exit code + log pattern matching, flapping detection for repeated restarts, and opt-in notification support.

```bash
homebutler watch start                  # crash analysis runs automatically
homebutler watch history                # [FLAPPING] tag + crash category
homebutler watch show <id>              # full crash analysis + flapping status
```

### ✨ Features

- add 2-tier flapping detection: acute (10m/3x) and chronic (24h/5x) windows
- add crash analysis with exit code mapping (OOM/SIGSEGV/SIGTERM) and log pattern matching (panic, connection refused, timeout, etc.)
- add watch notification system with per-container cooldown (default: disabled for air-gapped networks)
- add watch config file support (`~/.homebutler/watch/config.json`)
- show [FLAPPING] tag and crash category in `watch history`
- show full crash analysis and flapping status in `watch show`

### 🧪 Tests

- add 39 new tests covering flapping, crash analysis, notification, and config edge cases

## [0.15.0](https://github.com/Higangssh/homebutler/compare/v0.14.1...v0.15.0) - 2026-04-10

**Know why your processes died.** `homebutler watch` now monitors Docker containers, systemd services, and PM2 apps — capturing pre-death logs the moment a crash happens.

```bash
homebutler watch add nginx                          # interactive type selection
homebutler watch add --kind systemd nginx.service
homebutler watch start                              # real-time monitoring
homebutler watch show <id>                          # see why it crashed
```

### ✨ Features

- add multi-backend watch monitors: Docker (event streaming), systemd (state polling), PM2 (restart detection)
- capture pre-death logs on container/service crash via `docker events` real-time streaming
- add interactive process type selection to `watch add` (Docker / systemd / PM2)
- extend Target with `kind`/`unit` fields for multi-backend support (backward compatible)

### 🐛 Fixes

- eliminate duplicate `system.Status()` call in TUI alert rendering
- unify sparkline and progress bar color thresholds (70%/90%)
- preserve docker cache on timeout instead of discarding
- fix `truncate` to use rune count for proper unicode support
- apply De Morgan's law to satisfy staticcheck QF1001

### 🧪 Testing

- boost `internal/watch` coverage from 49% to 86%
- add edge case tests for all three monitors (malformed input, context cancel, error paths)
- add CheckTargets tests with mixed target kinds

### 📝 Documentation

- update README with multi-backend watch and pre-death log capture

### 🧹 Chores

- remove unused demo and metadata files

## [0.14.1](https://github.com/Higangssh/homebutler/compare/v0.14.0...v0.14.1) - 2026-04-06

**Harder to misuse, easier to contribute.** This release tightens security around install and alerts, adds local contribution guardrails, and improves test coverage across the core runtime.

### 🐛 Fixes

- prevent `install --dry-run` from creating files or triggering post-install verification
- fix staticcheck warning in `playbook_test.go`
- format `install_test.go` to keep CI green

### 🔐 Security

- block path traversal in install, uninstall, purge, and related app path handling
- add timeout support for `exec` alert actions to avoid stuck watcher runs
- bind web server to `127.0.0.1` by default and add optional token auth for API access
- validate ports before shell-based checks and drain HTTP response bodies properly
- clean up partial compose output on render failure

### 🧪 Testing

- raise coverage for core internal packages:
  - `internal/mcp` → 54.2%
  - `internal/config` → 87.7%
  - `internal/network` → 85.9%
  - `internal/backup` → 50.5%
  - `internal/remote` → 51.0%
  - `internal/wake` → 86.4%

### 📝 Documentation

- add `CONTRIBUTING.md` with required local checks before PR submission
- add PR template with `gofmt`, build, and test checklist

## [0.14.0](https://github.com/Higangssh/homebutler/compare/v0.13.0...v0.14.0) - 2026-04-05

**Self-Healing — your homelab fixes itself while you sleep.** Define rules in YAML, and homebutler watches your servers and takes action automatically. Plus multi-channel notifications and an interactive setup wizard.

### 🚀 Features

- add self-healing engine with YAML-defined rules and playbook execution
- support 4 metrics: `cpu`, `memory`, `disk`, `container`
- support 3 actions: `notify`, `restart` (docker restart), `exec` (run any command)
- cooldown support to prevent alert storms
- `alerts init` is now interactive — walks you through threshold, container, and webhook setup
- confirmation step after container selection ("Correct? [Y/n]")
- input hints for container selection format
- add multi-provider notification system: Telegram, Slack, Discord, generic webhook
- `alerts test-notify` command to verify notification channels
- `alerts history` to view past events and remediation results
- `alerts --watch` for continuous self-healing daemon mode

### 📝 Documentation

- add self-healing section to README with YAML examples
- add multi-channel notification docs to README
- add homebutler.dev website link to README

### 🐛 Fixes

- fix gofmt formatting in alerts rules

## [0.13.0](https://github.com/Higangssh/homebutler/compare/v0.12.2...v0.13.0) - 2026-04-04

**Backup Drill — prove your backups actually work.** Run a restore rehearsal in an isolated Docker environment. No risk to your running services.

```bash
homebutler backup drill uptime-kuma        # verify a single app
homebutler backup drill --all               # verify all apps in the backup
homebutler backup drill --json              # machine-readable output
homebutler backup drill --archive ./file    # use a specific backup
```

### 🚀 Features

- add `backup drill` command — automated restore verification in isolated containers
- 5-stage pipeline: locate → verify → isolate → boot → prove
- health checks for 10 apps (nginx-proxy-manager, vaultwarden, uptime-kuma, pi-hole, gitea, jellyfin, plex, portainer, homepage, adguard-home)
- `--all` flag to drill every supported app in one run
- `--archive` flag to target a specific backup file
- `--json` output for automation and MCP integration
- isolated Docker network + random port per drill (zero impact on running services)
- automatic cleanup of temporary containers, networks, and volumes
- friendly error messages with recovery hints

## [0.12.2](https://github.com/Higangssh/homebutler/compare/v0.12.1...v0.12.2) - 2026-04-04

**Better `ps`, plus Plex.** Process output is clearer when CPU is idle, memory now shows real RSS sizes, and Plex joins the installable app list.

```bash
homebutler ps                 # CPU + MEM% + RSS
homebutler ps --sort mem      # top processes by memory
homebutler install plex       # install Plex Media Server
homebutler install plex --media /path/to/media
```

### 🚀 Features

- add RSS column to `ps` output with human-readable memory sizes (`K`, `M`, `G`)
- add Plex Media Server to installable apps with `--media` mount support
- add Plex post-install guidance for initial web setup

### 🐛 Fixed

- show `sorted by memory instead` notice when all processes are at `0.0%` CPU
- widen PID column in `ps` output to handle 7+ digit PIDs cleanly

## [0.12.1](https://github.com/Higangssh/homebutler/compare/v0.12.0...v0.12.1) - 2026-04-03

### 🐛 Fixed

- filter kernel threads from `ps` output (kthreadd, kworker, rcu_*, etc.)
- add secondary sort: CPU tie → sort by memory, memory tie → sort by CPU

### 📦 Other

- add `ps` command to README CLI reference

## [0.12.0](https://github.com/Higangssh/homebutler/compare/v0.11.2...v0.12.0) - 2026-04-03

**Process monitoring + better error messages.** New `ps` command shows top processes with zombie detection. Permission errors now tell you exactly what to do.

```bash
homebutler ps                # top 10 by CPU
homebutler ps --sort mem     # top 10 by memory
homebutler ps --limit 20     # top 20
homebutler ps --all           # show everything
```

### 🚀 Features

- add `processes` command with `ps` alias for quick process monitoring
- `--sort cpu|mem` flag to sort by CPU or memory usage
- `--limit N` flag to control number of displayed processes (0 = all)
- zombie process detection with ⚠️ warning and PID listing
- process count summary (total + zombie count)

### 🐛 Fixed

- add sudo hints for permission errors across all commands:
  - `upgrade`: permission denied when replacing binary
  - `install`: directory creation and registry write failures
  - `uninstall`: registry update failures
  - `backup`: backup directory creation failures
  - `restore`: bind mount directory creation failures
- add `internal/util/permissions.go` helper for consistent permission error detection

## [0.11.2](https://github.com/Higangssh/homebutler/compare/v0.11.1...v0.11.2) - 2026-04-03

**Better UX for non-root users.** `homebutler ports` now tells you when process names are missing instead of showing blank columns.

```bash
homebutler ports    # shows ⚠️ hint if process info is missing
sudo homebutler ports   # full process info
```

### 🐛 Fixed

- show sudo hint when process names are missing in `ports` command
- address critical security and error handling issues

## [0.11.1](https://github.com/Higangssh/homebutler/compare/v0.11.0...v0.11.1) - 2026-04-01

**14 installable apps.** From monitoring to media streaming, DNS ad blocking to reverse proxies — all one command away.

```bash
homebutler install list              # see all 14 apps
homebutler install pi-hole           # DNS ad blocking
homebutler install jellyfin --media /movies  # media server
homebutler install portainer         # Docker GUI
```

### 🚀 Features

- add 8 new installable apps: homepage, stirling-pdf, speedtest-tracker, mealie, pi-hole, adguard-home, portainer, nginx-proxy-manager (total 14)
- add `--media` flag for jellyfin media directory mounting
- add safety checks: DNS port 53 conflict detection, mutual DNS app exclusion, port 80/443 check
- add Docker socket warning for portainer
- add post-install guidance: DNS setup, HTTPS access, default credential warnings
- auto-detect Docker socket path (Linux, colima, Docker Desktop) for portainer
- OS-specific DNS warnings (Linux: systemd-resolved, macOS: lsof)

### 🐛 Fixed

- install list `--json` now outputs proper JSON

### 📦 Other

- add `llms.txt` for AI search optimization
- update README with 14 apps table, options, and safety checks

## [0.11.0](https://github.com/Higangssh/homebutler/compare/v0.10.2...v0.11.0) - 2026-03-28

**Cobra CLI + docker stats.** The entire CLI is now powered by cobra — auto-generated help, shell completion, and cleaner flag handling. Plus a new `docker stats` command for real-time container resource monitoring.

```bash
homebutler docker stats          # per-container CPU, memory, network, I/O
homebutler completion zsh        # shell auto-completion
homebutler docker --help         # auto-generated sub-command help
```

### 🚀 Features

- add `docker stats` command for per-container resource usage (CPU, memory, network I/O, block I/O, PIDs)
- add `docker_stats` MCP tool (15th tool) with remote server support
- add `/api/docker/stats` web dashboard API endpoint
- add shell completion support for bash, zsh, and fish
- auto-generated help for all commands and sub-commands

### ♻️ Refactored

- migrate entire CLI from manual switch/case to cobra framework
- split monolithic root.go into per-command files (18 files)
- extract shared CLI helpers to cmd/helpers.go

### 🐛 Fixed

- wrap remote docker response to match local format (#21)

### 🧪 Tests

- boost test coverage: server 49→81%, ports 8→75%, docker 47→64%, remote 7→22%
- add docker stats parsing tests (7 cases)
- add docker stats API tests (7 cases)

### 📦 Other

- add Dockerfile for Glama MCP server inspection
- add glama.json for Glama author verification
- add Glama score badge to README

## [0.10.2](https://github.com/Higangssh/homebutler/compare/v0.10.1...v0.10.2) - 2026-03-21

**5 apps now installable with one command.** filebrowser, it-tools, and gitea join the registry.

```bash
homebutler install list          # see all 5 apps
homebutler install it-tools      # developer utilities in seconds
homebutler install gitea         # your own Git server
```

### 🚀 Features

- add filebrowser to install registry (web-based file manager)
- add it-tools to install registry (developer utility collection)
- add gitea to install registry (self-hosted Git service with SSH)
- show process/container name in port conflict messages
- check Docker container ports for colima/podman environments

## [0.10.1](https://github.com/Higangssh/homebutler/compare/v0.10.0...v0.10.1) - 2026-03-20

### 🧪 Tests

- add comprehensive install tests (registry, CRUD, template rendering, port check)
- add docker utility tests (socket detection, itoa)

## [0.10.0](https://github.com/Higangssh/homebutler/compare/v0.9.0...v0.10.0) - 2026-03-20

**One-command app deployment for your homelab.** Install, manage, and remove self-hosted apps with docker compose — no manual setup needed.

```bash
homebutler install uptime-kuma          # deploy in seconds
homebutler install vaultwarden --port 9090  # custom port
homebutler install status uptime-kuma   # check health
homebutler install uninstall uptime-kuma    # stop, keep data
homebutler install purge uptime-kuma    # remove everything
```

Each app gets its own `docker-compose.yml` at `~/.homebutler/apps/<app>/` with persistent data, pre-flight checks (docker, ports, duplicates), and cross-platform support (Linux, macOS, colima, podman).

### 🚀 Features

- add `install` command — deploy self-hosted apps with docker compose
- add `install list` — list available apps
- add `install status` — check installed app status
- add `install uninstall` — stop app, keep data
- add `install purge` — stop app, delete all data
- support `--port` flag for custom host port
- app registry: uptime-kuma, vaultwarden
- cross-platform docker socket detection (default, colima, podman)
- install registry (`installed.json`) to track app locations
- PUID/PGID support for compatible apps

### 🔒 Security

- harden SSH remote execution against shell injection (ShellQuote)
- add checksum verification for upgrade downloads


## [0.9.0](https://github.com/Higangssh/homebutler/compare/v0.8.2...v0.9.0) - 2026-03-11

### 🚀 Features

- add `backup` command — one-command Docker volume backup with compose files and env
- add `backup list` — list existing backups with size and timestamp
- add `restore` command — restore volumes from backup archive
- support `--service` flag for single-service backup/restore
- support `--to` flag for custom backup destination
- configurable `backup_dir` in homebutler.yml

### 🔒 Security

- warn when config file containing passwords has open permissions (recommend chmod 600)
- fix goroutine leak in network scan — context cancellation now stops ping sweep
- `ScanWithTimeout` properly cancels goroutines on timeout (no leak)

### 📖 Documentation

- split README into focused docs: `docs/backup.md`, `docs/configuration.md`, `docs/multi-server.md`, `docs/mcp-server.md`, `docs/web-dashboard.md`
- README slimmed from 719 to 386 lines with links to detailed docs
- add detailed backup documentation with how-it-works guide and security notes

### 🐛 Bug Fixes

- fix ineffective `break` in pingSweep `select` statement (staticcheck SA4011)
- handle empty config path gracefully (no panic on `Load("")`)
- log warning on backup temp directory cleanup failure

### 🧹 Chores

- rename `skill/` to `skills/` (convention)
- remove stale media files from git, update .gitignore
- add OpenClaw agent skill to repo

## [0.8.2](https://github.com/Higangssh/homebutler/compare/v0.8.1...v0.8.2) - 2026-03-02

### 🚀 Features

- add `alerts --watch` continuous monitoring mode
- configurable interval (`--interval`) and custom thresholds (`--config`)
- event deduplication (same alert won't repeat until recovered)
- aligned output formatting with fixed-width columns

## [0.8.1](https://github.com/Higangssh/homebutler/compare/v0.8.0...v0.8.1) - 2026-02-28

### ♻️ Refactor

- split cmd/root.go into deploy, upgrade, multiserver

### 🐛 Bug Fixes

- restore skills directory in git, only ignore skill symlink

### 🚀 Features

- add read-only config tab to web dashboard
- dynamic version in web dashboard + demo video
- implement graceful shutdown for http server (#12)
## [0.8.0](https://github.com/Higangssh/homebutler/compare/v0.7.1...v0.8.0) - 2026-02-27

### 🐛 Bug Fixes

- npm wrapper uses GitHub latest release, lazy install on first run

### 🔒 Security

- harden web server defaults

### 🚀 Features

- add upgrade command for self + remote server updates
- unify npm package name to homebutler
- add npm wrapper for zero-install MCP setup (npx homebutler-mcp)
- add MCP demo mode and Claude Code screenshots to README
- add Agent Skills support for Claude Code, Cursor, and more
## [0.7.1](https://github.com/Higangssh/homebutler/compare/v0.6.1...v0.7.1) - 2026-02-26

### 🐛 Bug Fixes

- use latest golangci-lint for Go 1.25+ compat
- use golangci-lint-action v7 for lint v2 support

### 🚀 Features

- add -v and --version aliases to version command
- wire server dropdown to switch all dashboard cards
## [0.6.1](https://github.com/Higangssh/homebutler/compare/v0.6.0...v0.6.1) - 2026-02-26

### 🐛 Bug Fixes

- remove goreleaser before hook (web built in CI step)
- build web frontend in CI before go build
## [0.6.0](https://github.com/Higangssh/homebutler/compare/v0.5.1...v0.6.0) - 2026-02-26

### 🐛 Bug Fixes

- update demo server count in test
- expand remote PATH for homebrew, snap, and go install
- hide empty wake array in generated config

### 🚀 Features

- add web dashboard with serve command
- add Dockerfile for MCP server (Glama registry)
## [0.5.1](https://github.com/Higangssh/homebutler/compare/v0.5.0...v0.5.1) - 2026-02-26

### ♻️ Refactor

- remove unused output config field

### 🐛 Bug Fixes

- improve SSH error messages with clear diagnostics and actions
- show 0% immediately on TUI start instead of waiting for data

### 🚀 Features

- redesign interactive init wizard
- add 'homebutler init' interactive setup wizard
- add project logo with rounded corners and update README header
- TOFU for SSH — auto-register unknown hosts, reject only on key change
- SSH known_hosts verification and instant CPU measurement
## [0.5.0](https://github.com/Higangssh/homebutler/compare/v0.4.0...v0.5.0) - 2026-02-26

### 🐛 Bug Fixes

- reorder demo GIF — TUI first, clear, then CLI commands
- reorder demo GIF (CLI first, TUI last) and reduce height
- widen demo GIF to prevent status output wrapping
- improve TUI layout and sparkline alignment

### 🚀 Features

- redesign TUI layout with History section and unified panels
- add sparkline history graphs and top processes panel
## [0.4.0](https://github.com/Higangssh/homebutler/compare/v0.3.0...v0.4.0) - 2026-02-25

### ♻️ Refactor

- simplify watch command, remove unused --all/--server flags

### 🐛 Bug Fixes

- reorder demo GIF to show TUI first, then CLI commands
- prevent goroutine leak in docker fetch
- preserve docker state when system data refreshes
- fetch docker data asynchronously in TUI
- improve tab bar label for clarity
- set DockerStatus for remote servers in TUI
- resolve TUI dashboard data loading issues

### 🚀 Features

- unified demo GIF with CLI commands + TUI dashboard
- add TUI demo GIF with dummy data renderer
- improve tab bar with numbered labels and server count
- improve footer keybinding hints in TUI
- show server name in system panel title
- show Docker status in TUI dashboard
- add TUI dashboard with 'watch' command
## [0.3.0](https://github.com/Higangssh/homebutler/compare/v0.2.1...v0.3.0) - 2026-02-24

### 🚀 Features

- add MCP server for AI tool integration
## [0.2.1](https://github.com/Higangssh/homebutler/compare/v0.2.0...v0.2.1) - 2026-02-24

### 🐛 Bug Fixes

- resolve go vet self-assignment in test
- validate docker logs line count and remove unused files

### 🚀 Features

- human-readable default output and GitHub Actions CI/CD
- add install script and improve PATH handling for deploy
## [0.2.0](https://github.com/Higangssh/homebutler/compare/v0.1.0...v0.2.0) - 2026-02-23

### 🚀 Features

- add deploy command for remote binary installation
- add multi-server support via SSH
- add config file auto-discovery with XDG support
## [0.1.0](https://github.com/Higangssh/homebutler/compare/...v0.1.0) - 2026-02-23

### 🐛 Bug Fixes

- filter incomplete ARP entries on Linux and return empty array for docker list

### 🚀 Features

- add OpenClaw skill wrapper for AI integration
- add demo GIF with sample data
- add build tooling, improve docker errors, and enhance README
- add alerts, config file loading, and WOL name support
- add network scan and filter multicast addresses
- initial project setup with core commands
