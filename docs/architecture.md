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
2. The coordinator reads `.gitlab-ci.yml` at that sha through the forge. No file means no pipeline. A parse error creates a failed pipeline and a `gciwog` status with the error.
3. Jobs are queued and a `pending` status is sent for each one. Only then is the pipeline marked ready, so statuses never arrive out of order.
4. Each `gitlab-runner` polls `/api/v4/jobs/request` and receives the next job it may run: any job of the earliest unfinished stages whose tags it has (see the README for the rules). Its clone URL is made at that moment, with a fresh short-lived forge token, so it is never stored.
5. The runner streams the log to `/api/v4/jobs/{id}/trace` and reports the result to `/api/v4/jobs/{id}`. Each change is sent to the forge as a commit status that links to the job page in the UI.

## Persistence

Pipelines, jobs, logs and runners are saved through GORM (`internal/store`), in SQLite or PostgreSQL depending on the `database` setting; tables are created and migrated on start. Times are stored as Unix milliseconds, 0 when unset. Log bytes are stored as append-only chunks keyed by offset, matching the runner's `PATCH /trace` calls. On start the server loads everything back, so pending jobs still run and running jobs keep reporting to the same job IDs and tokens. A background task deletes logs older than `retention.logs_days` once an hour.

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

Implement `forge.Forge` in a new package under `internal/forge/`:

```go
type Forge interface {
	ParseWebhook(r *http.Request) (*Event, error) // verify, decode, nil to ignore
	ReadFile(ev Event, path string) ([]byte, error) // ErrNotFound if missing
	CloneURL(ev Event) (string, error)              // credentials included
	SetStatus(ev Event, st Status) error
}
```

Register it in `cmd/gciwog/main.go` under a name; its webhook URL becomes `/hooks/<name>`. Commit statuses exist on GitHub, GitLab, Gitea/Forgejo and Bitbucket, which is why the interface uses them instead of vendor features such as GitHub Checks. Put whatever the forge needs to authenticate per event in `Event.Scope`.

## Known limits

See the wiki's [Known limitations](https://github.com/cl8dep/gciwog/wiki/Known-limitations).
