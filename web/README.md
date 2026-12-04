# UI assets

The UI uses GitLab's own front-end assets so it looks like GitLab's CI pages. Only the logo and product name differ.

`node build.mjs` writes `internal/ui/static/vendor/`, which is committed, so the Go binary needs no Node at build or run time.

| Output | Source | License |
|---|---|---|
| `app.css` | GitLab CE stylesheets copied in `gitlab-ce/`, `@gitlab/ui` styles and tokens, Tailwind with the `@gitlab/ui` preset | MIT |
| `icons.svg` | `@gitlab/svgs` | MIT |
| `gitlab-sans/`, `gitlab-mono/` | `@gitlab/fonts` | OFL 1.1 |

## Rebuild

```sh
cd web && npm ci && node build.mjs
```

Rebuild after changing the classes used in `internal/ui/templates`: Tailwind only emits the utilities it finds there.

- `src/app.scss` picks the CE stylesheets: the framework, the layouts and the CI page bundles.
- `src/_overrides.scss` holds the only local styles: the product logo and the job log scrolling in its own box.

## GitLab CE stylesheets

`gitlab-ce/` holds the 81 stylesheets from `gitlab-org/gitlab` (`app/assets/stylesheets`) that `src/app.scss` loads, with GitLab's `LICENSE` and the commit they came from in `REVISION`. None come from `ee/` or `jh/`.

To update them, or after adding an import to `src/app.scss`, sync from a checkout and rebuild:

```sh
git clone --depth 1 --filter=blob:none --sparse https://gitlab.com/gitlab-org/gitlab.git /path/to/gitlab
git -C /path/to/gitlab sparse-checkout set app/assets/stylesheets
GITLAB_CE=/path/to/gitlab node sync-ce.mjs && node build.mjs
```
