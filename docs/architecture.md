# Architecture

```mermaid
flowchart LR
    forge -- webhook --> coordinator
    coordinator -- commit statuses --> forge
    runner[gitlab-runner] -- poll / trace / update --> coordinator
    runner --> docker
    coordinator --> ui[web UI]
```

## Flow of a push

1. The forge POSTs to `/hooks/{forge}`. The forge implementation verifies the signature and returns a neutral `forge.Event` (repo, branch, sha, credential scope), or nil to ignore it.
2. The coordinator reads the pipeline file at that sha through the forge: `gciwog/pipeline.yml`, then `gciwog/pipeline.yaml`, then `.gitlab-ci.yml`; the first one found wins and a warning is logged when `.gitlab-ci.yml` exists too. No file means no pipeline. A parse error creates a failed pipeline and a `gciwog` status with the error.
3. Jobs are queued and a `pending` status is sent for each one. Only then is the pipeline marked ready, so statuses never arrive out of order.
4. Each `gitlab-runner` polls `/api/v4/jobs/request` and receives the next job it may run: any job of the earliest unfinished stages whose tags it has (see the README for the rules). Its clone URL is made at that moment, with a fresh short-lived forge token, so it is never stored.
5. The runner streams the log to `/api/v4/jobs/{id}/trace` and reports the result to `/api/v4/jobs/{id}`. Each change is sent to the forge as a commit status that links to the job page in the UI.

## Persistence

Pipelines, jobs, logs and runners are saved through GORM (`internal/store`), in SQLite or PostgreSQL depending on the `database` setting; tables are created and migrated on start. Times are stored as Unix milliseconds, 0 when unset. Log bytes are stored as append-only chunks keyed by offset, matching the runner's `PATCH /trace` calls. On start the server loads everything back, so pending jobs still run and running jobs keep reporting to the same job IDs and tokens. A background task deletes runner job logs older than `retention.runner_log_days` once an hour.

## Runner protocol

The coordinator implements the subset of the GitLab API that `gitlab-runner` calls, as read from `network/gitlab.go` in the runner source:

| Endpoint | Purpose | Responses |
|---|---|---|
| `POST /api/v4/runners/verify` | Check the token at `register`; returns the runner `id` | 200, 403 |
| `DELETE /api/v4/runners` | `unregister`; the runner stays until deleted in the UI | 204 |
| `DELETE /api/v4/runners/managers` | Runner manager cleanup; nothing to do | 204 |
| `POST /api/v4/jobs/request` | Take a job (`spec.Job` JSON) | 201 job, 204 none, 403 |
| `PATCH /api/v4/jobs/{id}/trace` | Append log bytes (`Content-Range: start-end`) | 202 with `Range: 0-size`, 416 on offset mismatch |
| `PUT /api/v4/jobs/{id}` | Final state (`success`/`failed`) | 200 |

Runners authenticate with their `glrt-` token in the body for the runner endpoints, looked up by its sha256 hash, and with the per-job `JOB-TOKEN` header for the rest. Its log uses `section_start:<unix>:<name>` / `section_end` markers, which the UI turns into steps.

This API is internal to GitLab and can change between runner versions, so pin the runner version (tested with v19.6.2).

## Adding a forge

Implement `forge.Forge` in a new package under `internal/forge/`. `internal/forge/github` is the reference implementation.

```go
type Forge interface {
	ParseWebhook(r *http.Request) (*Event, error)         // verify and decode a delivery; nil to ignore it
	ReadFile(ev Event, path string) ([]byte, error)       // a file at ev.Sha, or ErrNotFound
	ChangedFiles(ev Event, base string) ([]string, error) // files changed since base, for rules:changes
	Resolve(ev Event) (Event, error)                      // fill in Sha and DefaultBranch, for trigger:project
	OpenMergeRequests(ev Event) ([]int, error)            // open requests from ev.Ref, for CI_OPEN_MERGE_REQUESTS
	ListFiles(ev Event) ([]string, error)                 // every file at ev.Sha, for rules:exists
	CloneURL(ev Event) (string, error)                    // credentials included
	SetStatus(ev Event, st Status) error                  // report a job or pipeline on the commit
}
```

`ParseWebhook` turns pushes, tags and pull requests into an `Event`. It verifies the delivery itself, usually with an HMAC signature, and fills in `Author` with who triggered it. A pull request also fills in `MergeRequest`, which sets the `CI_MERGE_REQUEST_*` variables. Put whatever the forge needs to authenticate later calls for the event, such as GitHub's installation ID, in `Event.Scope`.

Commit statuses exist on GitHub, GitLab, Gitea, Forgejo and Bitbucket. That is why the interface uses them instead of vendor features such as GitHub Checks.

A forge can also implement two optional interfaces:

- **`forge.Releaser`** publishes the `release` keyword. A forge without it never creates a release.
- **`forge.Login`** signs people in with OAuth and returns their access to each repository: `Read` to see pipelines and `Write` to run, retry and cancel jobs. Without it, gciwog runs in local mode.

Then:

1. Register the forge in `cmd/gciwog/main.go` under a name, configured from environment variables. Its webhook URL becomes `/hooks/<name>`.
2. Map that name to an icon in `forgeIcon` in `web/src/format.ts`.
3. Test it the way `internal/forge/github` does, with sample webhook payloads and a fake API server.

## Known limits

See the wiki's [Feature support](https://github.com/cl8dep/gciwog/wiki/Feature-support).
