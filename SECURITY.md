# Security policy

## Reporting a vulnerability

Please report security issues **privately**. Do not open a public issue, PR,
or discussion thread for anything that looks like a vulnerability.

Two ways to reach the maintainer:

1. **GitHub private vulnerability reporting** (preferred): on the repo, click
   **Security → Report a vulnerability**. This opens a private advisory only
   the maintainer can see.
2. **Email**: <TaraTheStar@proton.me>. PGP is not offered; if you need
   encrypted transport, say so in a first email and we'll arrange a key
   exchange.

Please include what happens and what it allows, how to reproduce it, the
output of `gabija --version`, and whether you would like credit.

## Scope

gabija runs as root and installs programs that face a network, so what
matters most is who can steer what it does.

In scope:

- Anything that has gabija run a command, or write or delete a file, as root
  on behalf of somebody who is not: one of the service accounts, a channel's
  settings, a file it downloads.
- Installing something other than what was published: the checks on releases
  and the pinned images.
- One account reaching what another holds: the model server's key, what
  people have said to fintan, the DNS keys in `/etc/gabija/reach.env`.
- A service reachable from further away than the documentation says it is.

Out of scope:

- Issues that need root on the box already.
- Faults in the programs gabija installs. Report those to their own
  projects; fintan has a policy of its own.
- A channel you chose to follow recommending a model or an image you would
  not want. Following one is trusting whoever writes it.

## Disclosure

We aim to acknowledge reports within 7 days and to ship a fix or a plan
within 30 days for confirmed issues. Timelines are negotiable for complex
ones; please say so in your report.
