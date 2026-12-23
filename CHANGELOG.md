# Changelog

## Unreleased — security stabilisation (Phase 0)

### C2 relay (`c2-server`)
- Restored the operator auth guard: every route except device ingestion (`/checkin`, `/upload`, `/tunnel-poll`, `/tunnel-response`), `/login`, static `/c2/*` login assets and `/healthz` now requires a valid `access_token` JWT (browser navigations redirect to `/login`, APIs return `401`).
- Vault downloads (`/c2/downloads/*`) are operator-only.
- Removed the universal `AUTH_OK_1337` token from receiver auth; `c2_auth_token` is now derived from the operator passcode (`sha256(C2_PASSWORD + "|relay-agent")[:32]`) so Android and desktop agents built with the same passcode keep working in relay mode.
- Stored XSS fixed: all device/vault fields are HTML-escaped and inline handler arguments are JSON-encoded + attribute-escaped. Restored CSP, pinned CORS to `FRONTEND_URL` (or same-host when unset).
- Added rate limits for `/checkin` (300/min) and `/upload` (60/min), a 30 MB upload cap, and `/healthz`.
- Production fails closed when `ACCESS_SECRET`, `REFRESH_SECRET` or `C2_PASSWORD` are missing or left at their defaults; login uses a real dummy bcrypt hash and constant-time passcode comparison.
- Relay routing cookie renamed to `labrats_route` (HttpOnly) and relay-only cookies are stripped before forwarding to agents. Agent `Set-Cookie` headers are appended instead of replacing the routing cookie.
- Pending tunnel timeouts and long-poll timers are cleared when a response/command is delivered.
- Added `node --test` regression suite (`c2-server/test/security.test.js`).

### Desktop agent (`desktop-agent`)
- Tunnel auth now requires an exact `c2_session` value, an exact relay-derived `c2_auth_token`, or the per-request `?key=` passcode. Routing cookies (`c2_target_device`, `labrats_route`) and empty `c2_auth_token` cookies no longer authenticate.
- `c2_session` is only issued (HttpOnly) on authenticated responses — the login page no longer hands out a valid session cookie.
- `/self-destruct`, `/restart-server`, `/terminal/exec`, `/files/*`, `/ghost/frame` and `/camera/frame` are behind the login gate; only header images stay public.
- Fixed Windows click / right-click PowerShell templates (`%%d` → `%d`); `go vet` is clean.
- TLS verification enabled for relay traffic (system roots, minimum TLS 1.2).
- Added Go tests (`desktop-agent/main_test.go`) covering the auth matrix, public assets and the cross-language token vector.

### Android agent (`app/`)
- Removed the universal `AUTH_OK_1337` session token; relay logins use the passcode-derived token, direct logins keep the existing per-install session token.
- Trust-all TLS is now scoped to API < 26 (Android 8+ uses the system trust store).

### APK builder (`apk-builder/`)
- Web GUI binds to `127.0.0.1` by default (override with `LABRATS_BUILDER_HOST`).
- All subprocesses use argument lists (no `shell=True`), eliminating shell injection through webhook/param/target APK/app name.
- Keystore and `keystore.properties` are regenerated whenever alias or password change.
- Builder UI escapes dynamic output before writing to `innerHTML`.
- Added `apk-builder/tests/test_builder_safety.py`.

### Repository
- Added GitHub Actions CI (`.github/workflows/ci.yml`): Node checks + tests, Go fmt/vet/test + cross-compiles, Python compile + tests.
- Updated `c2-server/.env.example` and `docs/04-Device_HTTP-API.md` to match the new auth model.
