# music-playlisting

This repository contains a lightweight utility that reads from the BeatPort top 100 charts and creates and updates Apple Music playlists with their content. The user is tired of BeatPort playlists only existing on Spotify and not Apple Music

Backend: A GCP Cloud Run Service running a Golang binary

## How it works

```text
Cloud Scheduler ──OIDC──▶ Cloud Run  POST /sync
                              │
                              ├─▶ Beatport v4 API   GET /catalog/.../top/100/   (OAuth2 client credentials)
                              ├─▶ Firestore         playlist IDs + track match cache
                              └─▶ Apple Music API   ISRC lookup → search fallback → create/append playlist
```

1. Fetch each configured Beatport Top 100 chart.
2. Match each track to the Apple Music catalog, by ISRC first, then by a strict title, artist and mix search. Results are cached in Firestore. Misses are retried after 7 days.
3. Create the playlist on the first run. After that, append the tracks it is missing.

### Apple Music limitation

The Apple Music API can **create** library playlists and **append** tracks. It has no documented endpoint to remove or reorder tracks, or to delete a playlist. Two modes cover this (`SYNC_MODE`):

| Mode | Behavior |
| --- | --- |
| `append` (default) | One playlist per chart. New chart entries are appended. Tracks that drop off the chart stay. |
| `snapshot` | A new dated playlist on each run, exactly matching the chart. You delete old ones by hand. |

## Layout

```text
cmd/server/          entrypoint (HTTP server, or -once for a single sync)
internal/beatport/   Beatport v4 client (OAuth2 client credentials)
internal/applemusic/ developer-token JWT, catalog lookup, library playlists
internal/syncer/     matching + sync orchestration
internal/store/      Firestore (prod) / in-memory (local) state
internal/web/        /sync, /healthz, /auth (MusicKit JS token page)
deploy/deploy.sh     gcloud provisioning + deploy + scheduler
```

## Credentials

**Beatport.** You need an OAuth application (client ID and secret) issued by Beatport. API v4 docs: <https://api.beatport.com/v4/docs/>. The token endpoint is `https://api.beatport.com/v4/auth/o/token/`.

**Apple Music** (requires an Apple Developer Program membership):

1. In Certificates, Identifiers & Profiles, create a **Media ID** and a **MusicKit key**. Download the `.p8` file and note the Key ID and your Team ID.
2. Get a **Music-User-Token** once, in a browser:

   ```sh
   export APPLE_TEAM_ID=... APPLE_KEY_ID=... APPLE_PRIVATE_KEY="$(cat AuthKey_XXXX.p8)"
   export BEATPORT_CLIENT_ID=... BEATPORT_CLIENT_SECRET=...
   STORE=memory ENABLE_AUTH_PAGE=true go run ./cmd/server
   open http://localhost:8080/auth
   ```

   Sign in and copy the token. It lasts about 6 months. When it expires, `/sync` returns errors mentioning `unauthorized`, and you repeat this step.

## Run locally

```sh
export APPLE_MUSIC_USER_TOKEN=...
STORE=memory BEATPORT_CHARTS="0:Global,6:Techno (Peak Time / Driving)" go run ./cmd/server -once
go test ./...
```

`BEATPORT_CHARTS` is a list of `<genreID>:<name>` entries. ID `0` is the global Top 100. Genre IDs come from Beatport URLs, for example `beatport.com/genre/techno-peak-time-driving/6/top-100` has ID 6.

## Deploy to GCP

```sh
for s in beatport-client-id beatport-client-secret apple-team-id apple-key-id apple-music-user-token; do
  read -rsp "$s: " v; echo; printf %s "$v" | gcloud secrets create "$s" --data-file=-
done
gcloud secrets create apple-private-key --data-file=AuthKey_XXXX.p8

PROJECT_ID=my-project REGION=us-central1 BEATPORT_CHARTS="0:Global" ./deploy/deploy.sh
```

This creates a private Cloud Run service (max 1 instance), a Firestore database, a runtime service account with Firestore and secret access, and a daily Cloud Scheduler job that calls `POST /sync` with OIDC. To rotate the user token, run `gcloud secrets versions add apple-music-user-token --data-file=-` and redeploy (or restart) so the new value is picked up.

| Env var | Default | |
| --- | --- | --- |
| `BEATPORT_CHARTS` | `0:Global` | charts to mirror |
| `SYNC_MODE` | `append` | `append` or `snapshot` |
| `APPLE_STOREFRONT` | `us` | catalog storefront |
| `PLAYLIST_PREFIX` | `Beatport Top 100` | playlist name prefix |
| `STORE` | Firestore | `memory` for local runs |
| `ENABLE_AUTH_PAGE` | off | serve `/auth`; local use only |
