# GitHub App setup

## 1. Expose the server

GitHub must reach the webhook. For local work, a Cloudflare quick tunnel:

```sh
cloudflared tunnel --url http://localhost:8080
```

Note the `https://<random>.trycloudflare.com` URL. It changes on every run, so update the App's webhook and callback URLs when it does.

## 2. Create the App

On GitHub: Settings → Developer settings → GitHub Apps → New GitHub App.

- **Webhook URL**: `<tunnel URL>/hooks/github`
- **Webhook secret**: a random string, e.g. `openssl rand -hex 32`
- **Repository permissions**: Contents: Read and write (Read-only if no pipeline uses `release`), Commit statuses: Read and write, Metadata: Read-only, Pull requests: Read-only
- **Subscribe to events**: Push, Pull request
- **Callback URL**: `<tunnel URL>/auth/callback`, for signing in to the UI
- **Expire user authorization tokens**: on
- **Where can this App be installed**: Only on this account

After creating it, note the **App ID** and the **Client ID**, generate a **private key** (`.pem`) and a **client secret**. Keep the key out of the repo; `*.pem` is git-ignored.

## 3. Install it

From the App page → Install App → choose the test repositories.

## 4. Run

```sh
PUBLIC_URL=https://<random>.trycloudflare.com \
GITHUB_APP_ID=<app id> \
GITHUB_APP_KEY=/path/to/app.private-key.pem \
GITHUB_WEBHOOK_SECRET=<secret> \
GITHUB_CLIENT_ID=<client id> \
GITHUB_CLIENT_SECRET=<client secret> \
./bin/gciwog
```

Put your GitHub login under `admins` in `gciwog.yaml` (as `github:<login>`; a bare login works only while GitHub is the single forge with sign in) to manage runners once signed in. Start the runner as in the README, add a `.gitlab-ci.yml` to an installed repo (see [`examples/.gitlab-ci.yml`](../examples/.gitlab-ci.yml)) and push. Each job appears as a `gciwog/<job>` commit status whose Details link opens the job in the UI.
