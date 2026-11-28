# Postline

A local-first Reddit writing and scheduling studio. Go backend, React + Vite interface, Astryx components, official Reddit OAuth, and optional OpenCode drafting.

## Launch

Run `start.bat` in this folder, or `go build -o bin/postline.exe .` and run the exe. The app
opens at `http://127.0.0.1:4142` and schedules only while it is running.

## First-time Reddit setup

1. Open [Reddit's app preferences](https://www.reddit.com/prefs/apps) and create a **web app**.
2. Set its redirect URI to `http://127.0.0.1:4142/api/auth/reddit/callback`.
3. In Postline, enter the client ID, client secret, and your own Reddit username. The username is used in Reddit's required descriptive user agent.
4. Click **Connect Reddit account** and approve the `identity`, `read`, and `submit` scopes.
5. Enter a community name, load its rules, and confirm them before scheduling.

Postline supports one authorized account. It does not create accounts, use temporary email, automate browser logins, or rotate profiles.

## Writing and scheduling

- **Manual:** write up to 25 unique text or link drafts, or let OpenCode fill editable draft cards.
- **Autonomous:** provide one brief and OpenCode writes and schedules the series without a review step.
- Pick the first posting time and any gap from 0 minutes upward. Zero means the posts are due together; Reddit can still impose a backoff.
- Watch scheduled, publishing, posted, failed, and cancelled states in the queue.
- Retry a failed post only after checking that it is not already on Reddit.

Rate limiting follows Reddit's `X-Ratelimit-*`, `Retry-After`, and submission `RATELIMIT` responses. An interrupted or unclear submission is never automatically replayed.

## OpenCode drafting

Install OpenCode on `PATH` and make sure `opencode run` works with a valid model configuration. Postline calls `opencode run --format json --pure` with a two-minute timeout. The writer receives the brief and rules, never Reddit credentials.

## Local data

`data/state.json` holds the app configuration, OAuth tokens, and schedules. It is excluded from git; do not share it. Published and cancelled draft content is removed from local storage, leaving status metadata and any Reddit link. This is a single-user local app, not a hosted multi-user service.

Optional environment variables:

- `ADDR` — listen address, default `127.0.0.1:4142`. If changed, update `REDDIT_REDIRECT_URI` and the Reddit app's callback too.
- `REDDIT_REDIRECT_URI` — exact OAuth callback registered with Reddit.
- `DATA_FILE` — state file path, default `data/state.json`.

## Checks and development

```powershell
go test ./...
go vet ./...
npm test
npm run build
go build -o bin/postline.exe .
npx astryx doctor --built .
```

For frontend development, `npm run dev` starts Vite and proxies `/api` to the Go server on port 4142.

## Verification boundary

Backend behavior, UI flows, production builds, desktop and narrow-screen rendering are tested with local fixtures and a fake Reddit server. No real Reddit post is created during development. Live publishing still requires your valid Reddit app and OAuth account. OpenCode's live generation is blocked until the configuration issue above is fixed.
