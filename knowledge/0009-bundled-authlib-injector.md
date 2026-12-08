# ADR-0009: authlib-injector Agent Bundled in the Binary

- **Status**: accepted

## Context

The launch chain has always been able to inject authlib-injector
(`BuildLaunchCommand` emits `-javaagent:<jar>=<HRPAuthBaseURL>` plus the
prefetched-metadata define), but nothing ever provisioned the jar: the
frontend read a localStorage key (`authlib_jar_path`) that no code path
wrote, the settings UI sent `authlib_jar` empty, and the backend had no
download or bundling mechanism. In practice the `-javaagent` flag never
fired, so HRPAuth sessions could not authenticate in-game on online
servers.

Product decisions recorded with the owner (2026-11-15):

- Scope stays **HRPAuth-only** (ADR-0002 stands): no third-party
  Yggdrasil servers, no generic auth-server entry point.
- The agent jar is **bundled at build time**, not downloaded at runtime
  and not user-selected.
- Match handoff remains limited to built-in account types; legacy
  third-party accounts stay inert (no migration change).

## Decision

- The official authlib-injector **1.2.8** (build 56) jar is committed at
  `internal/services/assets/authlib-injector.jar` and embedded into the
  Go binary (`//go:embed`, `internal/services/authlib_jar.go`).
  SHA-256 verified against the official artifact index:
  `9c7f4343e6c82034958ffb48c14a2cb0c85928be7283103ce17da00c6d5a7b10`.
- `-javaagent` needs a real file, so `EnsureAuthlibInjectorJar`
  materializes the embedded bytes to `<data dir>/authlib-injector.jar`
  (the launcher data directory beside the executable, shared with the
  SQLite database; ADR-0010).
  An identical on-disk copy is left untouched; a missing or outdated copy
  is replaced atomically (temp file + rename).
- `LauncherService.LaunchGame` defaults `config.AuthlibJar` to the
  extracted path for HRPAuth accounts. Extraction failure aborts the
  launch with a clear error — without the agent the game could never
  join an online server. An explicitly configured jar
  (`LauncherConfig.AuthlibJar`, request field `authlib_jar`) still wins
  and is used verbatim; the frontend now always sends it empty.
- Updating the agent is a build-time action: fetch the new jar from the
  official artifact index, verify its SHA-256, replace the asset, and
  bump `AuthlibInjectorVersion` (a test cross-checks the constant
  against the jar manifest's `Implementation-Version`).

## Consequences

- Launching needs no network access for the agent and no user setup;
  the injection path is exercised end-to-end by the smoke test.
- The agent only updates with an app release; a server-side protocol
  break requires a launcher update (accepted trade-off of bundling).
- The binary grows by ~342 KB (the embedded jar).
- The first launch (or the first launch after an update) writes the jar
  into the data directory; concurrent launches are safe because the
  replacement is atomic and content-identical.
- The frontend no longer reads `authlib_jar_path`; the key is dead and
  any value a user may have planted there is ignored.

## Evidence

- Bundling + extraction: `internal/services/authlib_jar.go:17 fp=0fcbee8e`
  (`go:embed`), `:22` (`AuthlibInjectorVersion`), `:28`
  (`EnsureAuthlibInjectorJar`); data directory from
  `internal/database/database.go:58 fp=dd81ab77` (`DefaultConfig`, portable data dir
  per ADR-0010).
- Launch defaulting: `internal/services/mc_services.go:2140-2150 fp=c6522ce8`
  (`LaunchGame`); injection site at
  `internal/services/mc_services.go:1999-2003 fp=6f697a64` (`BuildLaunchCommand`).
- Binding override semantics: `bindings.go:670-672 fp=acc7aca0`
  (`LaunchGameRequest.AuthlibJar`).
- Frontend dead-read removal: `frontend/src/components/HomeView.tsx:301 fp=4990059f`,
  `frontend/src/App.tsx:197 fp=599c9012` (both now send `authlib_jar: ''`).
- Tests: `internal/services/authlib_jar_test.go` (extraction,
  idempotence, corrupt-copy replacement, manifest/version cross-check),
  `internal/services/mc_services_test.go:1845 fp=3a1581e5`
  (`TestLaunchGameBundledAuthlibJar`: default, override, non-HRPAuth),
  `smoke_test.go:270 fp=8f576052` (end-to-end `-javaagent` assertion).
- Artifact index `https://authlib-injector.yushi.moe/artifact/latest.json`
  (fetched 2026-11-15): version 1.2.8, build 56, download URL
  `/artifact/56/authlib-injector-1.2.8.jar`, SHA-256 as above; the
  committed jar's checksum was verified to match.