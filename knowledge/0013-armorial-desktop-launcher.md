# ADR-0013 — Samuel as the Armorial desktop launcher

**Status** Accepted as product direction on 2026-12-19. Released as SamuelClient v0.4.0 and MatchCore Arena Client v0.1.0 on 2026-12-20.

## Context

Samuel inherited Minecraft's instance library as its home. The navigation placed an entire RW workspace beside individual Minecraft tools. The shell also displayed a Minecraft identity where players expected a shared account. A common installer and browser session left those differences visible.

The owner wants Samuel to serve the Armorial ecosystem. Standalone launchers already serve players seeking offline play. Maintaining a separate offline account system here duplicates that work and leaves players uncertain which identity is active.

## Decision

Give Minecraft and RW equal standing in the shell. Select a game before interpreting Play, profile or game settings. Keep the account, updates, downloads, process status and diagnostics in the host. Preserve the instance library and row actions inside Minecraft. Keep Steam discovery and injector checks inside RW. Games may differ in tools and artwork.

Keep both game entries visible. On first use open the sole installed title, or let the player choose if installation state gives no preference. Restore the last deliberately visited game on later opens. Signed-out users retain local browsing and management.

Minecraft supports Armorial and independent Microsoft online play. RW requires Armorial online authorization through Gyllir for every launch. Remove Original launch from Samuel. Microsoft sessions stay independent of Armorial and cannot serve Arena or disconnected play.

The owner clarified that the ban covers dedicated offline entry points and arbitrary identities. During a confirmed Armorial Core connection outage, the same Minecraft Armorial Play action uses the selected profile’s last verified local snapshot. Keep the name, model and bound textures. Show one notice at launch and resume online authorization automatically on the next connected launch. Do not offer a separate mode or prompt on startup.

Go enforces the same rules for every entry point. Require the original owner’s retained active login and matching snapshot. Sign-out invalidates eligibility immediately, including when remote revocation must wait. Never interpret an authorization denial as an outage. BedWars, rejoin and other online requests always require live authorization.

## Consequences

Minecraft can remain playable during a service outage without a second identity system. This requires a complete, owner-scoped appearance cache and tests inside the disconnected game. A snapshot carries no online authority. An unavailable service can prevent RW from starting. Preserve installed games, worlds and instance configuration through upgrade. Service failures need explicit recovery. Existing running games retain their launch identity. The decision does not impose restrictions on in-game menus or other clients.

The positioning in ADR-0001 and the shell landing page in 0012 are superseded. Wails and the instance-management capabilities remain. Use the unified spec for current release requirements.

## Evidence

At SamuelClient `83bdc99` before implementation:

- `frontend/src/App.tsx:58-63 @ 83bdc99` and `frontend/src/App.tsx:87 @ 83bdc99` show the mixed navigation and landing view.
- `bindings.go:1034-1052 @ 83bdc99` and `internal/games/rw/workspace.go:153-176 @ 83bdc99` show the pre-decision launch branches.
- `app.go:32-51 @ 83bdc99` shows the host's direct Minecraft dependencies.
- Owner clarification on 2026-12-19, recorded in MC-Contract `6032ce9`.
- [Unified launcher and Arena desktop session](https://github.com/CoreMatch/MC-Contract/blob/main/docs/dev/SamuelClient/Unified-Launcher-and-Arena-Session.md) [xref]
- Release acceptance record for v0.4.0 and v0.1.0 in [MC-Contract `2de8513`](https://github.com/CoreMatch/MC-Contract/commit/2de8513)
