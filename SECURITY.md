# Security policy

gciwog runs code from repositories and holds credentials for the forge, so security reports matter. Please report vulnerabilities privately, never in a public issue, pull request or discussion.

## Reporting a vulnerability

Use one of these channels:

1. **GitHub private vulnerability reporting** (preferred): [report a vulnerability](https://github.com/cl8dep/gciwog/security/advisories/new).
2. **Email**: contact@araelespinosa.dev, with `[gciwog security]` in the subject.

Include:

- what an attacker can do, and what they need first (an account, a repository, network access, ...);
- steps to reproduce, or a proof of concept;
- the gciwog version (`gciwog -version`) and how it is deployed.

## What happens next

- You get an acknowledgment within 3 business days.
- We confirm the issue, agree with you on its severity and work on a fix.
- When a fix is released, we publish a GitHub security advisory and credit you, unless you prefer not to be named.

Please give us 90 days from your report, or until a fix is released if that comes first, before disclosing the issue publicly.

## Supported versions

Only the latest release gets security fixes.

## Scope

In scope: the gciwog server, its web UI, the runner API and the forge integrations in this repository.

Out of scope: vulnerabilities in `gitlab-runner`, in GitLab's CI templates or in the forges themselves; report those to their owners. Jobs that run code from a repository do what that code says: a pipeline that misuses its own runner is not a gciwog vulnerability, but a way to run jobs or read data in a repository you have no access to is.
