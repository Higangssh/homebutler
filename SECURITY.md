# Security policy

## Reporting a vulnerability

Use [Report a vulnerability](https://github.com/Higangssh/homebutler/security/advisories/new)
on the Security tab. That opens a private thread visible only to you and the
maintainer.

Please do not open a public issue for a suspected vulnerability. Public issues
are how everyone else finds out before there is a fix.

Published advisories are listed on the
[Security tab](https://github.com/Higangssh/homebutler/security/advisories).

## What to expect

You will get a first response **within seven days**. That is a deliberate number:
homebutler has one maintainer in one timezone, and a promise of twenty-four hours
would be one I could not keep during a bad week.

After that, expect updates as the report is confirmed, fixed, and released. If a
fix is going to take a while, you will hear why rather than nothing.

## Supported versions

| Version | Supported |
| --- | --- |
| Latest release | Yes |
| Everything else | No |

homebutler has no branch other than `main`, and security fixes ship in the
next 1.x release. Nothing is backported. Upgrading within 1.x is promised not
to break anything that [docs/compatibility.md](docs/compatibility.md) freezes,
so the latest release is always one you can move to, and a support window that
one maintainer could not honour would be worse than saying so.

## What counts as a vulnerability

Most of what homebutler does is run commands you could run yourself, so it is
worth being specific about where the line is.

In scope:

- **Credentials reaching somewhere they should not.** Config holds SSH
  passwords, API tokens and notification credentials. Anything that leaks them
  into command output, `--json`, the report snapshots written under
  `~/.homebutler/`, or MCP responses.
- **The web dashboard** (`homebutler serve`): authentication bypass, unsafe token
  comparison, binding wider than the user asked for.
- **The MCP server**: an agent being able to do more than the tool surface says
  it can, or reaching a target it was not pointed at. With phone approval on, a
  `write` or `destructive` call that runs through `homebutler mcp` without the
  approver's press, or as something other than what they were shown.
- **Remote execution** (`internal/remote`): host key handling, anything that
  would let a connection be redirected or trusted when it should not be.
- **`homebutler install`**: anything that runs code the catalogue did not intend
  to run.
- Privilege escalation, or a lower-privileged local user influencing what
  homebutler does.

Out of scope:

- homebutler run as root can do what root can do. That is the tool, not a
  finding.
- Findings that require an already-compromised host, or an attacker who can
  already edit your config file.
- An agent with a shell as the same user, or with write access to the config,
  getting around phone approval. It limits what goes through `homebutler mcp`,
  and [its page](https://docs.homebutler.dev/agents/phone-approval) says so
  first.
- A public port being reported as public. `doctor` and `inventory scan --filter
  exposed` are supposed to tell you that.
- Missing hardening in a dependency without a demonstrated path through
  homebutler.

If you are unsure which side something falls on, report it. A short conversation
costs less than a missed vulnerability.

## Credit

Reporters are credited by default: in the published advisory, in the CHANGELOG
entry for the release that carries the fix, and in the CVE record if one is
issued. Tell me if you would rather not be named and you will not be.

There is no bug bounty. homebutler is an unfunded side project, and paying for
reports is not something it can honestly offer. Credit is what there is.
