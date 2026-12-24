# Contributing to homebutler

Thanks for your interest in contributing!

## What homebutler is

homebutler operates a homelab server through one structured surface that both
people and AI agents use. It answers "what changed?" rather than "what is the
state right now?"

That sentence settles most scope questions. If you are unsure whether an idea
fits, open an issue before writing code — we would rather talk it through early
than turn down finished work.

## What we accept

### App catalogue additions

Adding an app to `homebutler install` is the easiest place to start, and the bar
is mechanical:

- Official or first-party image
- Pinned tag, not `:latest`
- Default ports that do not collide with the existing catalogue
- Volume and data paths following the existing convention
- A smoke test that passes: install, start, health check
- Every service in the compose file stays running. `install status` reads an
  app as `running` only when all of its services are, so a one-shot service
  that exits by design (an init or migration step others wait on with
  `service_completed_successfully`) makes a healthy install read
  `<service> exited`. Do that work in the main service's entrypoint, or as a
  setup step the docs tell people to run, instead
- The app list in `docs/docs/apps/install-apps.mdx` updated

We do not debate whether an app belongs in a homelab. If the checklist passes,
it goes in.

### Everything else

Four questions, in order. A "no" is not a verdict on the idea — it tells you what
the PR is still missing.

1. **Which target?** homebutler covers `docker`, `systemd`, `pm2`, `ports`,
   `network`, and `system`. A *new* target is a larger commitment: open an issue
   first, and expect to answer questions 2 through 4 for the whole target.
2. **Does it emit JSON?** Human-readable output is not enough. Anything a person
   can ask for, an agent should be able to parse — including on the `--json` path.
3. **Which question does it answer?** The README lists the ones homebutler exists
   for: what is running, which container owns this port, why did this restart at
   3 AM, is the backup restorable, what is reachable from outside. A new question
   needs a case for why operators ask it.
4. **If it detects a problem, can something act on it?** Either remediation
   arrives with the detection, or an issue is open committing to it. A read-only
   first phase is fine when a second phase is named. Reporting state — `docker
   top`, `docker inspect` — is not detection and this question does not apply.

## Priorities

Depth before breadth. Covering the existing targets thoroughly comes before
adding new ones.

Comparing identities rather than counts (#58) and tracking processes and
network rather than only observing them (#59) landed before 1.0, because they
changed the shape of what `report` returns and 1.0 froze that shape.

A new target is additive, so 1.0 does not stand in its way, but it is still a
larger commitment than a change inside an existing one: open an issue before
starting. Work already discussed and agreed in an issue keeps the terms it was
given.

## Before submitting a PR

Please run these checks locally before pushing:

```bash
# Format code
gofmt -w .

# Run linter
golangci-lint run

# Run tests
go test ./...

# Build
go build ./...
```

All four must pass. CI will reject PRs that fail any of these.

If you touched anything under `web/`, there are two more. The component tests
are quick:

```bash
npm --prefix web test
```

The end-to-end suite drives a browser against a real `homebutler serve --demo`,
so it needs Chromium once:

```bash
npx --prefix web playwright install chromium
npm --prefix web run e2e
```

It starts both servers itself and covers the states that are otherwise only
reached by accident — a dashboard asking for its token, an endpoint returning
500, an incident opened to read the logs captured before the container died. CI
runs it in a job of its own, so a frontend change that builds and still breaks
in a browser fails there rather than on someone's dashboard.

If the change is visible to someone using homebutler — new output, a new flag, a
different default, a message that reads differently — add an entry to
`CHANGELOG.md` under `## [Unreleased]` in the same PR. Something that used to
work and now does not goes under `⚠️ Behavior changes`, which is the section
people read before upgrading. An internal change with no user-visible effect
does not need one. If you are unsure, write the line and let the review decide.

### Linting with what CI lints with

CI pins golangci-lint rather than taking the newest, because a linter that
upgrades itself breaks the build on a day nobody touched the repository. Match
it locally or you will pass here and fail there:

```bash
golangci-lint --version                                  # compare with .github/workflows/ci.yml
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.2
```

Dependabot raises the actions and the dependencies, not those pinned tool
versions — they are inputs to an action rather than a version of one. Raising
them is a pull request of its own, which is the point: CI runs the new linter
against the whole tree before it can fail a release.

### Checking that a check works

A test that has never failed has not been shown to do anything. The habit here
is to break the thing on purpose and watch the test name it — several of the
guards in this repository were written that way, and the comment above each one
says what it was checked against.

That habit has one failure mode worth knowing before you meet it. **In an
experiment where you expect a failure, "it passed" has two meanings: the check
is useless, or your edit never landed.** Confirm the second before believing
the first.

Both of these happened here on the same afternoon:

- `gofmt` had aligned a field as `Args:    cobra.NoArgs,`, and a
  search-and-replace written with a single space matched nothing. The guard
  looked broken; it was not.
- The same string appeared twice in one file, so a replace-once hit the wrong
  one. The conclusion drawn from it — that two tests both missed a defect —
  was wrong about one of them.

So check the edit took before running anything: count the occurrences first,
print how many were replaced, or delete by line number rather than by text.

There is a second failure mode, and it is quieter, because it looks like
success. **A check passing is an answer to the question the check asks, which
is not always the question you meant to ask.**

`CHANGELOG.md` had two `## [Unreleased]` headings. The CI step that exists for
exactly this fails when `[Unreleased]` repeats a *section* heading — and with
two blocks, each section heading appears once in each, so there was no
duplicate to find and the step passed. The check was not broken. It was asking
"is anything repeated inside this block" when the thing to ask was "is there
one block".

Nothing would have said so. `release-notes.sh` cuts from a version heading to
the next `## [`, so the release page would have carried the first block and
silently dropped the second. It was found by renaming the heading the way a
release PR renames it and running the script:

```bash
$ scripts/release-notes.sh 0.39.0 CHANGELOG.probe.md | grep '^### '
### ✨ Features
```

One section, where the file has two. Run the thing that consumes the output,
on the input it will really get, and read what comes out — a green check is
evidence about the check, and that is all it is.

And read all of it. **A filter over the output is not the output.** An
experiment on `--exclude` was piped through `grep -E "FAIL|excluded a mount" |
head -3`, the three lines that fitted were a different assertion, and the
conclusion drawn was that the check had not fired. It had — on the fourth
line. The same `head` that keeps a log readable is what turns a failure into a
silence, and the reading was wrong in the direction that ends an experiment
early.

Both of the habits above exist because the answer looked like the one you
wanted. This one is the version where you never see the answer at all.

### Changing something other people build on

Tool names, JSON fields, risk classes, `doctor`'s exit codes, documented config
keys and the HTTP routes are frozen at 1.0, and
[docs/compatibility.md](docs/compatibility.md) says exactly which of them and
what is still allowed to change. `go test ./internal/contract` fails when any
of it moves, with the diff and the command to regenerate the golden file. If
the change is deliberate, regenerate, commit the golden file alongside it, and
write the ⚠️ Behavior changes line.

### Describing homebutler somewhere else

Some of homebutler's description lives in other people's repositories, where no
test here can reach it. [docs/listings.md](docs/listings.md) lists the places
and what a good entry says. Walk it when the one-sentence answer to "what is
homebutler" changes — those copies keep introducing the old answer until
somebody opens a PR against them.

### A route lands with something that calls it

**An endpoint nobody calls has only ever answered the questions a test
imagined.** Register the route in the same release as the screen or command
that uses it, or leave it recorded as absent in the registry until then.

Two defects in one release came from the other order. `GET /api/install/{app}`
returned HTTP 500 for an app that had never been installed — the ordinary
state of fourteen of the fifteen apps in the catalogue — because the handler
passed `install.Status`'s error through and nothing had yet asked about an app
that was not there. And two actions took the name of a thing no route
returned, which was invisible for as long as the only caller was a dashboard
that already had the value in hand.

Both were found the same way: by building the screen and watching it ask.

### Cutting a release

The version in `skills/SKILL.md` is pinned, because a skill that tells an agent
to install whatever is newest gives it something it cannot account for
afterwards. So the release PR that moves `## [Unreleased]` to a version number
also updates that pin — a test compares the two and fails the build if they
drift apart, which is the reminder.

Nothing reminds you about ClawHub. When a release changed `skills/SKILL.md`,
publish it after the tag is pushed, with `<next>` as the next ClawHub version
(it has its own numbering, separate from homebutler's) and `<sha>` as the
tagged commit:

```bash
clawhub publish "$PWD/skills" --slug homebutler --name Homebutler --version <next> --changelog "..." --source-repo Higangssh/homebutler --source-commit <sha> --source-path skills
```

Keep `--name`. The 2.5.0 publish went out without it, and the listing has been
titled "Skill V120.EHnt" since.

## Code style

- Follow standard Go conventions
- Run `gofmt` on all `.go` files
- No unused variables or imports
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/) (e.g. `feat:`, `fix:`, `docs:`)

## PR guidelines

- One feature/fix per PR
- Include tests for new functionality
- Update the pages under `docs/docs` if adding user-facing features, and say
  "From" with the version. The README stays short: it links there
- Keep PRs small and focused
