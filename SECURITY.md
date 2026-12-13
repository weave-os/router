Created: 2026-12-04
Last edited: 2026-12-08

# Security policy

## Reporting a vulnerability

Please **do not** open a public issue for a security vulnerability.

Use GitHub's private vulnerability reporting for this repository:

<https://github.com/weave-os/router/security/advisories/new>

You can also open the repository's **Security** tab and choose
**Report a vulnerability**. Only the maintainers can read the report.

Please include:

- the affected version, commit or release, and the surface (proxy,
  translator, installer, admin API, billing, …);
- the smallest reproduction you can share, with any secrets redacted;
- the impact you observed, and whether the issue is already public; and
- any fix or mitigation you have in mind.

Maintainers will acknowledge the report privately, confirm scope and
severity, and coordinate a fix, release and disclosure with you. Please
leave public discussion, including details or reproducers, until that
coordination is complete.

## Scope

This policy covers the router, its proxy and translation paths, the
installer and local configuration helpers, the admin and public APIs in
this repository, and the published npm packaging.

Reports about third-party providers, models or hosted services should go
to that provider's own security channel.

## Supported versions

Security fixes land on `main` and ship in the next published release.
Older releases do not receive backports unless a maintainer says
otherwise in the advisory.
