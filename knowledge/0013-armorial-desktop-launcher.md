# ADR-0013 — Samuel as the Armorial desktop launcher

**Status** Accepted as product direction on 2026-12-19. Implementation and release acceptance remain open.

## Context

Samuel inherited Minecraft's instance library as its home. The navigation placed an entire RW workspace beside individual Minecraft tools. The shell also displayed a Minecraft identity where players expected a shared account. A common installer and browser session left those differences visible.

The owner wants Samuel to serve the Armorial ecosystem. Standalone launchers already serve players seeking offline play. Maintaining an offline path here duplicates that work and leaves players uncertain which identity is active.

## Decision

Give Minecraft and RW equal standing in the shell. Select a game before interpreting Play, profile or game settings. Keep the account, updates, downloads, process status and diagnostics in the host. Preserve the instance library and row actions inside Minecraft. Keep Steam discovery and injector checks inside RW. Games may differ in tools and artwork.

Remove offline launch throughout Samuel. Enforce this in the Go launch path as well as the UI. Old selections, shortcuts, retries and handoffs must all respect the same rule.

## Consequences

A player without online authorization cannot start a new game through Samuel. Preserve installed games, worlds and instance configuration through upgrade. Service failures need explicit recovery. Existing running games retain their launch identity. The decision does not impose restrictions on in-game menus or other clients.

The positioning in ADR-0001 and the shell landing page in 0012 are superseded. Wails and the instance-management capabilities remain. Use the unified spec for current release requirements.

## Evidence

At SamuelClient `83bdc99` before implementation:

- `frontend/src/App.tsx:58-63 @ 83bdc99` and `frontend/src/App.tsx:87 @ 83bdc99` show the mixed navigation and landing view.
- `bindings.go:1034-1052 @ 83bdc99` and `internal/games/rw/workspace.go:153-176 @ 83bdc99` show the pre-decision launch branches.
- `app.go:32-51 @ 83bdc99` shows the host's direct Minecraft dependencies.

- [Unified launcher and Arena desktop session](https://github.com/CoreMatch/MC-Contract/blob/main/docs/dev/SamuelClient/Unified-Launcher-and-Arena-Session.md) [xref]
