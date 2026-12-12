# AGENTS.md

Guidance for AI coding agents working in this repository. The human-facing
docs are in Russian (`README.md`, `CONTRIBUTING.md`, `docs/`); this file is an
agent-oriented distillation plus the non-obvious gotchas.

## Project overview

**musik** is a self-hosted server for a personal music library (MP3/FLAC/…).
A folder on disk becomes a stream: web player, search, favorites, personal
radio, mixes shelf. It never downloads or sells music. Single shared password
by default; multi-account mode (invites + OIDC + device tokens) is opt-in.

Two processes share one database:

| Process | Code | Port | Role |
|---------|------|------|------|
| **Go player** | `player/` | **8787** (public) | HTTP API, auth, streaming, Web UI, radio/recommendations, share-radio (ffmpeg) |
| **Python worker** | `src/musik/` | **8790** (localhost/internal only) | scan, CLAP embeddings, clusters, mix_pack, background jobs. **Owns all DB migrations.** |

Stack: Python (scan/CLAP/jobs) + Go (API/UI/recs) + SQLite by default /
PostgreSQL via `MUSIK_DATABASE_URL`. Go module `github.com/torwin-job/musik/player`
(Go version in `player/go.mod`); Python package `musik`, requires >=3.11 (CI uses 3.12).

## Repository layout

```
player/            Go: API + Web UI + playback + db  (entrypoint cmd/musik-player)
  internal/api/      HTTP routes, JSON, auth, CSRF  (one route table, see below)
  internal/playback/ sessions, radio, fixed queues, events, mixes.json shelf
  internal/db/       SQLite + PostgreSQL Store (one Store = one profile)
  internal/static/   embedded Web UI: js/ modules + app.js boot (see "Web frontend")
  internal/apitest/  Go HTTP/integration tests
  internal/testdb/   test schema.sql
src/musik/         Python worker: scanner, embed, clusters, jobs, worker, db
  db/alembic/        the shared Alembic head (SQLite + PostgreSQL)
docs/              API.md, openapi.yaml, DEPLOY.md, CONFIG.md, UPGRADE.md, ROADMAP.md, …
tests/             pytest suite (+ golden/)
sdk/plugin/v1/     local plugin protocol (library.import_url / library.search)
mobile/SirinMusic/ Android client (Kotlin + Jetpack Compose), separate Gradle build
scripts/ tools/     ops + one-off library utilities
themes/            installable theme packs (theme.json + theme.css)
```


## Verify results (build & test)

Never report a change as done without running it. On Windows the agent
terminal is an isolated shell: `make` may be unavailable, the session PATH
lacks the toolchains, and `USERPROFILE`/`APPDATA`/`LOCALAPPDATA` may be
unset. Derive the home directory from `%TEMP%` (it points at
`<HOME>\AppData\Local\Temp`), then export per session (Go/Node locations —
see gotcha 5), replacing `<HOME>` with the real profile path:

```bat
set "PATH=C:\Program Files\Go\bin;<HOME>\AppData\Roaming\fnm\aliases\default;%PATH%"
set "GOPATH=<HOME>\go"
set "LOCALAPPDATA=<HOME>\AppData\Local"
set "GOCACHE=<HOME>\AppData\Local\go-build"
```

Without `GOPATH`/`GOCACHE` Go fails with "module cache not found" /
"GOCACHE is not defined". Use literal paths (as above), not `%USERPROFILE%`
references: cmd expands `%vars%` when the whole command line is parsed, so a
variable set earlier in the same chained command is not visible to the rest
of it. On non-Windows/CI machines plain `make test-go` / `make test-python`
works and none of this is needed.

Then, from the repo root:

```bat
go -C player build ./...                   # compile check
go -C player test ./internal/<pkg>/       # targeted package first (fast feedback)
go -C player test ./...                   # full Go suite (= make test-go)
python -m pytest                          # Python suite (activate .venv first)
```

**Known local-only failures (Windows; CI on Linux is green):**

- `library.TestSaveArchiveZipKeepsColonNamesAndSkipsOtherFiles` — `:` is
  illegal in Windows filenames.
- All `apitest` `TestPlugin*` — plugin executables are `#!/usr/bin/env python3`
  scripts; Windows cannot exec shebang files.
- `apitest.TestPlayerAndPageStayFreeOfSiteDownloaders` — scans the repo tree;
  the gitignored local `tools-cache/` (downloaded go/node zips) trips it.
  Delete `tools-cache/` or discount this failure locally.

Everything else failing locally is a real regression — fix it, don't explain
it away.

### Mobile app (`mobile/SirinMusic` — Android, Kotlin + Jetpack Compose)

The Android client is a **separate Gradle build** (own `settings.gradle.kts`,
not covered by the root `make` targets). Stack: Kotlin 2.4 + Compose Material 3,
Navigation Compose, Media3/ExoPlayer, OkHttp + kotlinx.serialization (no
Retrofit). The server API client is `data/MusikApi.kt` — plain OkHttp calls
mirroring `docs/API.md`; playback state lives in `playback/PlaybackController`
+ `playback/PlayerUi`.

**Toolchain on this machine** (nothing is on the agent shell PATH):

- JDK 21 (Corretto): `<HOME>\.jdks\corretto-21` — required for the Gradle
  daemon (`gradle/gradle-daemon-jvm.properties` pins toolchainVersion=21).
- JDK 17 (Corretto): `<HOME>\.jdks\corretto-17` — required for the Kotlin
  toolchain (`jvmToolchain(17)`); toolchain auto-download is disabled in
  `gradle.properties`. Android Studio's JBR (25) alone is NOT enough.
- Android SDK: `%LOCALAPPDATA%\Android\Sdk` (platform android-37.0; AGP pulls
  build-tools 37.0.0 itself).
- `mobile/SirinMusic/local.properties` must exist with `sdk.dir=…` (gitignored).
  Write it with a literal escaped path and **no trailing space** — cmd
  `echo …>file` silently appends one and AGP fails with "Trailing char".

**Build & check** (the exact task set CI runs, `.github/workflows/android-ci.yml`):

```bat
set "JAVA_HOME=<HOME>\.jdks\corretto-21"
rem fast compile check (minutes, deps cached):
mobile\SirinMusic\gradlew.bat -p mobile\SirinMusic :app:compileDebugKotlin --no-daemon
rem full CI set (unit tests + lint + debug APK):
mobile\SirinMusic\gradlew.bat -p mobile\SirinMusic :app:testDebugUnitTest :app:lintDebug :app:assembleDebug --no-daemon
```

Use the **absolute** path to `gradlew.bat` plus `-p <dir>` when launching from
an isolated/background terminal — a bare `gradlew.bat` after `cd` is not found
there. Lint report: `mobile/SirinMusic/app/build/reports/lint-results-debug.html`.

**APK:** `:app:assembleDebug` produces
`mobile/SirinMusic/app/build/outputs/apk/debug/app-debug.apk` (~27 MB,
debug-signed). Install on a device: `%LOCALAPPDATA%\Android\Sdk\platform-tools\adb.exe install -r <apk>`.
Release builds (`:app:assembleRelease`) are signed **only in CI**
(`android-ci.yml`/`android-release.yml` pull the keystore from GitHub secrets),
so locally treat the debug APK as the distributable artifact for testing.

**Mobile-specific pitfalls:**

- Kotlin 2.4 elevates some deprecations to **errors** (compile fails with
  `Kotlin compiler: DEPRECATION_ERROR`): `MutableList.sort(comparison)` →
  `sortedWith(Comparator { … })`; `Locale("ru")` → `Locale.forLanguageTag("ru")`.
- Navigation 2.10 has **no** `navigate(route, Bundle)` overload — pass values
  via declared route arguments and URI-encoded segments (see
  `encodeRouteSegment`/`decodeRouteSegment` in `MainActivity.kt`).
- Adding a method to a repository interface (e.g. `PlaylistRepository`)
  breaks unit-test fakes in `app/src/test/…` — update them in the same change.
- All UI text lives in `res/values/strings.xml` (EN) **and**
  `res/values-ru/strings.xml` (RU), accessed via `strings(R.string.…)` /
  `trackCount()`/`albumCount()` plurals. Both files must gain every new key.
- In the isolated agent terminal `curl`/`wget` are blocked — download files
  with Python `urllib` instead (Adoptium API returned 403; use
  `https://corretto.aws/downloads/latest/amazon-corretto-<ver>-x64-windows-jdk.zip`).
- GitHub Actions on a fresh fork may fail resolving plugins with "was not
  found in any of the following sources" — that is transient (the marker
  exists on Central/Portal); re-run the workflow before changing versions.

## Architecture notes

- **Routing** is one table in `player/internal/api/server.go`. Every route has a
  scope: `public`, `user`, `profile`, `admin`. Middleware enforces auth/CSRF by
  scope (`multiUserMiddleware`).
- **Migrations are Python-only.** Alembic (`src/musik/db/alembic/`) is the single
  owner of schema changes; both apps verify the migration head at startup and
  **never migrate on start**. The Go player startup is read-only w.r.t. schema.
  Adding a column/table = new numbered Python migration + test fresh and legacy
  DBs + bump the exact supported schema version in Go.
- **Profiles**: the shared catalog (tracks) is global; taste, history, favorites
  and playlists are per-profile. One Go `Store` == one profile on a shared pool.
- **Auth**: single-owner mode uses a cookie after `MUSIK_PASSWORD` or Bearer
  `MUSIK_API_TOKEN`. Multi-user mode disables the shared password/token; login is
  username + password, invitation, or OIDC; phones get device tokens.

## Web frontend (`player/internal/static`)

Single-page app, **no router**: views are `<section class="view">` elements
shown/hidden by `setView()` (`js/03-nav.js`); navigation history is managed
manually via the History API. Three editions — `index.html` (original),
`mozgolika.html`, `rainedev.html` — share one set of ordered `js/*.js`
modules (classic `<script>` tags, no bundler, no `import`) plus `app.js`
(boot, loads last); modules share the global scope, so a module may use only
what **earlier** modules declare — never reorder tags or move declarations
without checking dependencies. Adding a module: create `js/NN-name.js` in
dependency order, add a `<script>` tag to **all three** HTML pages, and add
the file to the `sw.js` shell list (bump `CACHE`). **Any HTML/UI-template
change must be applied to all three pages** (`index.html`, `mozgolika.html`,
`rainedev.html`) — markup, ids, views and script/link tags are duplicated per
edition; updating only one leaves the other two broken or out of sync.
CSS layers: `style.css` shared base, edition stylesheets on top, theme tokens (`--bg`, `--fg`,
`--accent`, …) in `themes/`. Static files are `go:embed`-ed (gotcha 1);
mutating requests need `X-CSRF-Token` — the `api()` helper adds it from the
`musik_csrf` cookie, raw `fetch` must add `...csrfHeaders()` itself or gets
`403 {code:"csrf"}`. UI dev loop: set `MUSIK_STATIC_DIR=player/internal/static`
to serve the UI from disk (edits show on reload, no rebuild); without it the
embedded copy is served and you must rebuild.

## Testing

- **Go**: unit tests beside code (`player/internal/<pkg>/*_test.go`); HTTP and
  integration tests in `player/internal/apitest/`. Test DB schema is
  `player/internal/testdb/schema.sql`. Run with `make test-go`.
- **Python**: `tests/*.py` (pytest) + `sdk/plugin/v1/python/tests`.
  Run with `make test-python`. Fixtures must use **synthetic metadata**.
- **CI** (`.github/workflows/ci.yml`) runs: `gitleaks` secret scan, then Python
  and Go suites **each on SQLite and on PostgreSQL** (`MUSIK_TEST_BACKEND=postgres`),
  plus a Go build. PostgreSQL credentials come from `MUSIK_TEST_POSTGRES_URL`.
- Add tests for bug fixes and API contract changes (CONTRIBUTING requirement).


## Gotchas & pitfalls (learned the hard way)

1. **`go:embed` is an explicit file list.** `player/internal/static/embed.go`
   enumerates every bundled file/pattern. Adding a new static file (e.g. a
   service worker) **without** updating the `//go:embed` line makes the Docker/CI
   build fail with `pattern <file>: no matching files found`. Update the directive.
2. **`git commit -a` does not stage untracked new files.** Always `git add` new
   files (this is how a needed `sw.js` got left out of a commit and broke CI).
3. **The "Избранное" playlist is a static snapshot**, created by
   `POST /api/playlists/from-favorites` (copies current favorites into
   `playlist_tracks`). It does **not** track live favorites — that's what the
   library "favorites" tab and the home shelf do (client-side filter by ids).
   Each click creates a new playlist (no dedupe by name).
4. **Track shapes differ by source.** The now-playing `current` track comes from
   `trackJSON` (has `artist` + optional `album_artist`, **no** `artists` array);
   library rows (`/api/library`) also carry the parsed `artists` array.
   `primaryArtist`/`albumOwner`/`trackArtists` in `js/05-catalog.js` normalize both.
5. **Toolchains: Go and Node are installed, but agent shells need a PATH
   fix.** Go `1.27.4 windows/amd64` lives at `C:\Program Files\Go\bin`
   (system PATH includes it, so a fresh PowerShell finds `go`). Node is
   managed by **fnm**: `node v26.15.0` / `npm 11.21.3` live under
   `<HOME>\AppData\Roaming\fnm\node-versions\…\installation` (alias dir
   `<HOME>\AppData\Roaming\fnm\aliases\default`). fnm activates via a
   shell-profile hook, so it is **not** in the system/user PATH registry —
   only in shells that ran `fnm env`. An already-running agent terminal
   session also keeps a stale environment snapshot. Fix per session: see the
   env block in "Verify results" above (or call the binaries by full path;
   `npm.cmd` may need node on PATH). `powershell` is blocked in the agent
   terminal for safety. The real gate is CI (`make test-go` / `test-python`).
6. **The Go `Store` is profile-scoped.** Queries filter by `profile_id`; a row
   written under one profile is invisible to another. Profile mismatches are a
   common cause of "data exists but UI shows nothing".

## Pointers

- HTTP API: `docs/API.md` / `docs/openapi.yaml` (== `GET /api/openapi.json`).
- Deploy/HTTPS/share: `docs/DEPLOY.md`. All `.env` vars: `docs/CONFIG.md`.
- Upgrade/migration: `docs/UPGRADE.md`. Recommendation history: `docs/ROADMAP.md`.
- Plugins: `sdk/plugin/v1/README.md`. Mobile/Flutter: `docs/MOBILE.md`.
