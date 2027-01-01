# Agent guidance for gciwog

## Source of truth

GitLab CE is the reference implementation. Match its behavior exactly. When a deviation is intentional, add it to the wiki's known-limitations page.

## Extensible feature sets

Some features come in families. When you implement **one member** of a family, open a GitHub issue for **every other member** that is not yet tracked. Use `gh issue create` with label `enhancement` and title pattern matching the existing issues.

Known families:

| Family | Implemented | Issues to track the rest |
|--------|-------------|--------------------------|
| `artifacts:reports:<type>` | `junit` (#35), `coverage_report`/`cobertura`/`jacoco` (#40, #46), `dependency_scanning` (#47), `container_scanning` (#48), `secret_detection` (#50), `sast` (#39), `dast` (#49), `performance` (#52), `terraform` (#55), `requirements`/`requirements_v2` (#57) | `license_scanning` (#51, removed by GitLab), `load_performance` (#53), `accessibility` (#54), `cyclonedx` (#56), `codequality` (#104), `dotenv` (#105), `annotations` (#106), `metrics` (#108), `sarif` (#109), fuzzing (#110), and future types |
| Forge integrations | GitHub, Forgejo/Gogs | #6 (Bitbucket DC), #8 (Azure DevOps), and any new forge |

Before opening a PR that implements one member, check that all siblings have an open issue. If any are missing, create them in the same commit/PR cycle, not after.

## Pull requests

### Labels

Every PR needs at least one label. The canonical list with descriptions is in [`.github/labels.yml`](.github/labels.yml) — read it rather than guessing. Labels also drive the auto-generated release notes grouped in [`.github/release.yml`](.github/release.yml); a PR with no label lands in "Other changes".

### Opening

```
gh pr create --title "<verb>: <what>" --body "$(cat .github/PULL_REQUEST_TEMPLATE.md)" --label "<label>"
```

- Title verb: `feat` for new features, `fix` for bugs, `chore` for housekeeping, `docs` for docs-only.
- Base branch is always `main`.
- Fill the PR template: **What** (one sentence + closes #issue), **How it was tested**, and tick the checklist.
- Never merge your own PR.

### After opening

The repository's CI is gciwog itself, run from `.gitlab-ci.yml`; there are no GitHub Actions checks on pull requests. Watch the `gciwog-mr/...` commit statuses on the pull request and fix failures before asking for review.

## Releases

Releases are created by pushing a version tag — the CI workflow does the rest (builds binaries for all 4 platforms, pushes the Docker image to `ghcr.io/cl8dep/gciwog`, generates release notes grouped by label).

```bash
git tag v0.X.0 && git push origin v0.X.0
```

- Use [semver](https://semver.org/): `v0.X.0` for new features, `v0.X.Y` for bug-fix-only releases.
- Release notes are auto-generated from PR labels via `.github/release.yml`. Accurate labels = accurate changelog.
- Do not create GitHub releases manually; the tag push triggers the workflow.

## UI changes

- Run the dev server and do a browser QA pass before marking done.
- Match GitLab's layout, icons, tooltips, and toolbar order. Use `v-gl-tooltip` for tooltips.
- Virtual scroll is used for the job log — DOM may not contain all rows; account for this in search and scroll logic.

## PR checklist (beyond the template)

- `gofmt -l .` prints nothing, `go vet ./...` and `go test ./...` pass.
- For a new `artifacts:reports` type: a sibling issue exists for every other GitLab-documented type.
- Log viewer changes: test search highlighting, scroll-to-failure, and fullscreen.
