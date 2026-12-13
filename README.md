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
<td><a href="docs/screenshots/07-pipeline-manual-job.png"><img src="docs/screenshots/07-pipeline-manual-job.png" alt="4-stage pipeline DAG with manual deploy job"></a><br><sub>DAG with needs and manual deploy</sub></td>
<td><a href="docs/screenshots/03-job-log-running.png"><img src="docs/screenshots/03-job-log-running.png" alt="Job log viewer with syntax highlighting"></a><br><sub>Job log viewer</sub></td>
</tr>
<tr>
<td><a href="docs/screenshots/04-jobs-list.png"><img src="docs/screenshots/04-jobs-list.png" alt="Global jobs list with pagination"></a><br><sub>Jobs list with pagination</sub></td>
<td><a href="docs/screenshots/05-forgejo-commit-status.png"><img src="docs/screenshots/05-forgejo-commit-status.png" alt="Forgejo commit list showing CI status badges from gciwog"></a><br><sub>Commit statuses reported to Forgejo</sub></td>
</tr>
<tr>
<td><a href="docs/screenshots/06-runners.png"><img src="docs/screenshots/06-runners.png" alt="Runners admin page"></a><br><sub>Runner management</sub></td>
<td><a href="docs/screenshots/08-job-log-large.png"><img src="docs/screenshots/08-job-log-large.png" alt="Large job log with virtual scroll"></a><br><sub>Large log with virtual scroll</sub></td>
</tr>
</table>

## Motivation

GitLab CI is one of the most capable CI systems around: stages and DAGs with `needs`, `rules`, `include` and `extends`, child and multi-project pipelines, parallel matrices, artifacts and caches, all in one readable file, executed by a runner you can put on any machine. But it comes attached to GitLab. To use it, your code has to live on GitLab or be mirrored there.

gciwog keeps the part of GitLab you wanted, the CI, and drops the rest. Your `.gitlab-ci.yml` stays as it is, your runners stay `gitlab-runner`, and your code stays where it is — on GitHub, Forgejo, Gogs, or Bitbucket Cloud.

See [Why gciwog exists](https://github.com/cl8dep/gciwog/wiki/Why-gciwog) in the wiki for the full story.

## What it is

A single Go binary that:

- receives webhooks from the forge (pushes, tags and pull requests);
- reads `.gitlab-ci.yml` from the repository and composes it the way GitLab does, with includes, templates, `extends`, `!reference`, `rules` and `spec:inputs`;
- hands the jobs to `gitlab-runner` through the same job API GitLab uses, so any executor works (Docker, shell, Kubernetes, ...);
- reports a commit status per job to the forge, so results show on commits and pull requests;
- serves a web UI with pipelines, the pipeline graph, jobs, steps, logs and artifacts, with GitLab's own look;
- keeps everything in SQLite or PostgreSQL.

## Forge support

| Forge | Status |
|-------|--------|
| <img src="https://github.githubassets.com/favicons/favicon.svg" width="16" alt=""> **GitHub** | ✅ Supported |
| <img src="https://forgejo.org/favicon.ico" width="16" alt=""> **Forgejo** | ✅ Supported |
| <img src="https://about.gitea.com/favicon.ico" width="16" alt=""> **Gitea** | ✅ Supported |
| <img src="https://gogs.io/img/favicon.png" width="16" alt=""> **Gogs** | ✅ Supported |
| <img src="https://bitbucket.org/favicon.ico" width="16" alt=""> **Bitbucket Cloud** | ✅ Supported |

> The logos and names GitHub, Forgejo, Gitea, Gogs, and Bitbucket belong to their respective owners and are used here only for identification. Their use does not imply endorsement.

## What it solves

- **Keep your pipelines when your code is not on GitLab.** A `.gitlab-ci.yml` written for GitLab runs unchanged, GitLab's bundled CI templates included (SAST, Secret Detection, ...).
- **Run CI on your own machines.** Jobs run on your `gitlab-runner` instances; nothing leaves your infrastructure except the commit statuses.
- **One CI language across forges.** The forge is behind an interface; GitHub is first, others can follow.

## Features

- **Pipelines:** stages with `.pre` and `.post`, `needs` (DAG), `rules` (`if`, `changes`, `exists`), `only`/`except`, `when` (`manual`, `on_failure`, `always`, `never`), `allow_failure` with exit codes, `parallel` and `parallel:matrix`, `retry`, `timeout`, `interruptible`, `workflow` (`rules`, `name`, `auto_cancel`).
- **Composition:** `include` (`local`, `template`, `remote`, `project`), GitLab's CI templates bundled, `extends`, `!reference`, YAML anchors, `default`, `inherit`, `spec:inputs`.
- **Downstream pipelines:** child pipelines (`trigger:include`, also from artifacts) and multi-project pipelines, with `strategy: depend`.
- **Artifacts and caches:** artifacts passed between jobs and downloadable from the UI, reports, `cache` with `key:files`.
- **Tags and releases:** tag pipelines with `CI_COMMIT_TAG`, and `release` publishes a GitHub Release.
- **Pull requests:** merge request pipelines with GitLab's `CI_MERGE_REQUEST_*` variables and `CI_OPEN_MERGE_REQUESTS`, so the usual `workflow:rules` work.
- **Control:** play manual jobs, retry jobs, cancel jobs or pipelines, and auto-cancel of redundant pipelines.
- **Access:** sign in with the forge; people see the pipelines of the repositories they can read and act on those they can write to.
- **Runners:** any number of `gitlab-runner` instances, each with its own token and tags, managed from the UI.
- **Statuses:** a commit status per job on GitHub, linking to the job in the UI.

The [wiki](https://github.com/cl8dep/gciwog/wiki) has the full list of supported syntax and the [known limitations](https://github.com/cl8dep/gciwog/wiki/Known-limitations).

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
