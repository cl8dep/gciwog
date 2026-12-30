# gciwog

**GitLab CI without GitLab.** gciwog runs your `.gitlab-ci.yml` pipelines for repositories hosted elsewhere, on the official, unmodified [`gitlab-runner`](https://gitlab.com/gitlab-org/gitlab-runner), with a web UI that looks and works like GitLab's CI pages.

> gciwog is not affiliated with or endorsed by GitLab Inc. "GitLab" is a trademark of GitLab Inc.; it is used here only to say which configuration format and runner gciwog works with.

## Screenshots

<table>
<tr>
<td><a href="docs/screenshots/01-pipeline-list.png"><img src="docs/screenshots/01-pipeline-list.png" alt="Pipeline list showing multiple repositories and statuses"></a><br><sub>Pipeline list across multiple repos</sub></td>
<td><a href="docs/screenshots/02-pipeline-detail-running.png"><img src="docs/screenshots/02-pipeline-detail-running.png" alt="Pipeline graph with parallel matrix jobs"></a><br><sub>Pipeline graph with parallel matrix</sub></td>
</tr>
<tr>
<td><a href="docs/screenshots/03-job-log-running.png"><img src="docs/screenshots/03-job-log-running.png" alt="Job log viewer with syntax highlighting"></a><br><sub>Job log viewer</sub></td>
<td><a href="docs/screenshots/06-runners.png"><img src="docs/screenshots/06-runners.png" alt="Runners admin page"></a><br><sub>Runner management</sub></td>
</tr>
<tr>
<td colspan="2"><a href="docs/screenshots/05-forgejo-commit-status.png"><img src="docs/screenshots/05-forgejo-commit-status.png" alt="Forgejo commit list showing CI status badges from gciwog"></a><br><sub>Commit statuses reported to Forgejo</sub></td>
</tr>
</table>

## See it in action

This repository's own CI runs on gciwog at **[gciwog.araelespinosa.dev](https://gciwog.araelespinosa.dev)**, and it is the only CI for pull requests and main (releases are built by a tag-triggered GitHub workflow). The instance is [read-only](https://github.com/cl8dep/gciwog/wiki/Configuration#read-only-mode): anyone can browse the pipelines, jobs and logs without signing in.

> It runs on a small free-tier test VM with no uptime guarantee. It may be slow, down or reset at any time, and its history is not kept. Do not rely on it for anything but a look.

## Motivation

GitLab CI is one of the most capable CI systems around: stages and DAGs with `needs`, `rules`, `include` and `extends`, child and multi-project pipelines, parallel matrices, artifacts and caches, all in one readable file, executed by a runner you can put on any machine. But it comes attached to GitLab. To use it, your code has to live on GitLab or be mirrored there.

gciwog keeps the part of GitLab you wanted, the CI, and drops the rest. Your `.gitlab-ci.yml` stays as it is, your runners stay `gitlab-runner`, and your code stays where it is — on GitHub, Forgejo, Gitea, Gogs, or Bitbucket Cloud.

See [Why gciwog exists](https://github.com/cl8dep/gciwog/wiki/Why-gciwog) in the wiki for the full story.

<p align="center"><img src="docs/images/meme.jpg" alt="Meme: have you checked gciwog? Why should I? It has features GitHub Actions don't have" width="420"></p>

## What it is

A single Go binary that:

- receives webhooks from the forge (pushes, tags and pull requests);
- reads `.gitlab-ci.yml`, or `gciwog/pipeline.yml` (same keywords, and it wins when both exist), from the repository and composes it the way GitLab does, with includes, templates, `extends`, `!reference`, `rules` and `spec:inputs`;
- hands the jobs to `gitlab-runner` through the same job API GitLab uses, so any executor works (Docker, shell, Kubernetes, ...);
- reports a commit status per job to the forge, so results show on commits and pull requests;
- serves a web UI with pipelines, the pipeline graph, jobs, steps, logs, artifacts, and test, security, license, coverage and Terraform reports, with GitLab's own look;
- keeps everything in SQLite or PostgreSQL.

## Forge support

| Forge | Status |
|-------|--------|
| <img src="https://github.githubassets.com/favicons/favicon.svg" width="16" alt=""> **GitHub** | ✅ Supported |
| <img src="https://forgejo.org/favicon.ico" width="16" alt=""> **Forgejo** | ✅ Supported |
| <img src="https://gitea.com/favicon.ico" width="16" alt=""> **Gitea** | ✅ Supported |
| <img src="https://gogs.io/mintlify-assets/_mintlify/favicons/unknwon/QW55vOu9whFz9uXZ/_generated/favicon-dark/android-chrome-192x192.png" width="16" alt=""> **Gogs** | ✅ Supported |
| <img src="https://bitbucket.org/favicon.ico" width="16" alt=""> **Bitbucket Cloud** | ✅ Supported |

> The logos and names GitHub, Forgejo, Gitea, Gogs, and Bitbucket belong to their respective owners and are used here only for identification. Their use does not imply endorsement.

## What it solves

- **Keep your pipelines when your code is not on GitLab.** A `.gitlab-ci.yml` written for GitLab runs unchanged, GitLab's bundled CI templates are included (SAST, Secret Detection, ...); see the wiki's Feature support page for which reports gciwog renders.
- **Run CI on your own machines.** Jobs run on your `gitlab-runner` instances; nothing leaves your infrastructure except the commit statuses.
- **One CI language across forges.** The same `.gitlab-ci.yml` runs on GitHub, Forgejo, Gitea, Gogs and Bitbucket Cloud, and you can connect several of them to one instance.

## Features

Pipelines, composition, downstream pipelines, artifacts and caches, releases, pull requests, cloud credentials with `id_tokens` and runners are covered in the [wiki](https://github.com/cl8dep/gciwog/wiki), with the full list of supported syntax in [Feature support](https://github.com/cl8dep/gciwog/wiki/Feature-support).

## Install

gciwog is one static binary, also published as a `FROM scratch` Docker image:

- **Docker:** `docker pull ghcr.io/cl8dep/gciwog:latest`
- **Binary:** download it for Linux or macOS from the [releases page](https://github.com/cl8dep/gciwog/releases).
- **Source:** with Go 1.27 or newer, Node 24 and pnpm, build the web app with `pnpm install && pnpm build` in `web/`, then `CGO_ENABLED=0 go build -o bin/gciwog ./cmd/gciwog`. The binary embeds the app.

The [installation guide](https://github.com/cl8dep/gciwog/wiki/Installation) covers both in detail.

## Getting started

See the **[Installation guide](https://github.com/cl8dep/gciwog/wiki/Installation)** in the wiki. It covers the binary and Docker image, runner setup, and connecting each supported forge. The **[Configuration reference](https://github.com/cl8dep/gciwog/wiki/Configuration)** lists every environment variable and setting.

## Documentation

- [Wiki](https://github.com/cl8dep/gciwog/wiki): installation, configuration, runners, pipeline syntax and known limitations. Its source is in [`docs/wiki`](docs/wiki).
- [Architecture](docs/architecture.md): how a push becomes a running job, the runner protocol, and how to add a forge.

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening an issue or a pull request. To report a vulnerability, follow [SECURITY.md](SECURITY.md) instead of opening a public issue.

## License

gciwog is released under the [MIT License](LICENSE).

It bundles third-party files under their own licenses: GitLab's CI templates ([`internal/pipeline/templates`](internal/pipeline/templates), MIT), and the UI's stylesheets and icons from GitLab (MIT) and fonts from `@gitlab/fonts` (SIL OFL 1.1), as listed in [`web/README.md`](web/README.md).
