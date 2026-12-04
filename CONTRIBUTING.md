# Contributing to gciwog

Thanks for helping. This page says how to report problems, propose changes and send code.

## Reporting a bug

Open a [bug report](https://github.com/cl8dep/gciwog/issues/new?template=bug_report.yml). Include the smallest `.gitlab-ci.yml` that shows the problem, what you expected, what happened, and the gciwog version (`gciwog -version`) and `gitlab-runner` version.

A vulnerability is not a bug report: follow [SECURITY.md](SECURITY.md) and keep it private.

## Proposing a feature

Open a [feature request](https://github.com/cl8dep/gciwog/issues/new?template=feature_request.yml) before writing code for anything larger than a small fix, so we can agree on the approach first.

For `.gitlab-ci.yml` keywords, the goal is GitLab's behavior, not a variation of it. Link the GitLab documentation for the keyword and say where gciwog differs today.

## Sending a pull request

1. Fork the repository and branch from `main`.
2. Make the change, with tests for new behavior.
3. Run the checks below.
4. Open a pull request and fill in the template. Link the issue it closes.

Keep pull requests focused: one change per pull request is easier to review and to revert.

### Checks

```sh
gofmt -l .        # must print nothing
go vet ./...
go test ./...
```

A pre-commit hook runs `gofmt` and `go vet` on staged Go code, and the type check and tests of the web app when `web/src` changes. Turn it on once per clone:

```sh
git config core.hooksPath .githooks
```

The coordinator tests also run against PostgreSQL when `GCIWOG_TEST_DATABASE` holds a connection URL.

### UI changes

The UI is a Vue app in `web/` that reads everything from the API under `/api/v1`. Work on it with `pnpm dev` in `web/`, which proxies the API to gciwog on `:8080`, and run `pnpm test` for the log parser. See [web/README.md](web/README.md).

After changing a handler's annotations in `internal/api`, regenerate the API spec with `go generate ./internal/api`.

### Code style

- Readable and simple beats clever. Prefer the standard library.
- Comments explain why, not what.
- No dead code: delete what is no longer used.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org): `type: action`, one line in English, in the imperative, for example `feat: add retry for lost jobs`. Types: `feat`, `fix`, `perf`, `refactor`, `docs`, `test`, `build`, `ci`, `chore`. Mark a breaking change with `!`, as in `feat!: rename the database setting`.
- Pull request titles use the same format.

### Documentation

Diagrams in the wiki and in `docs/` are written in [Mermaid](https://mermaid.js.org), never as ASCII art or images, so they stay editable and render on GitHub.

## Labels

Maintainers label every pull request. The labels decide the section of the release notes the change lands in; see [`.github/release.yml`](.github/release.yml).

## Contact

For anything that does not fit an issue, write to contact@araelespinosa.dev.

## License

By contributing, you agree that your contributions are licensed under the [MIT License](LICENSE).
