# Knowledge Base

## What This Is

This knowledge base is **SamuelClient's memo to itself**. It serves self-hosting
and maintenance of this repository: what the launcher is, how it authenticates
against the Armorial ecosystem, and where it is (and is not) covered by external
contracts. It is maintained alongside the code and is not meant to make external
projects accommodate this one.

## Order of Authority

This knowledge base **does not define outward behavior**. Outward behavior of
the Armorial ecosystem is defined by
[Armorial Contract](https://github.com/CoreMatch/MC-Contract). The [unified launcher spec](https://github.com/CoreMatch/MC-Contract/blob/main/docs/dev/SamuelClient/Unified-Launcher-and-Arena-Session.md)
governs desktop behavior. Entry 0003 describes the historical coverage gap.
Follow the contract when an older memo conflicts with it.

## Format

Each entry is one page in ADR style:

- **Status** (`accepted` / `superseded` / ...)
- **Context** — the problem and constraints
- **Decision** — what was chosen
- **Consequences** — including costs and limitations
- **Evidence** — `file:line`, protocol entries, commit hashes. Every piece of
  evidence must have been actually checked; anything that could not be verified
  is marked "not verified". Do not fabricate.

## Entries

| # | Title | Status |
|---|-------|--------|
| [0001](0001-wails-minecraft-launcher-positioning.md) | Wails-based Cross-Platform Minecraft Launcher | positioning superseded by 0013 |
| [0002](0002-hrpauth-authentication-flow.md) | Authentication Is HRPAuth-only via authlib-injector | accepted |
| [0003](0003-zero-contract-coverage.md) | Zero Contract Coverage in MC-Contract | historical |
| [0004](0004-local-http-boundary.md) | Local HTTP Boundary: Retire Direct Frontend→Gin HTTP in Favor of Wails Bindings | accepted |
| [0005](0005-frontend-test-framework-evaluation.md) | Frontend Test Framework: Vitest + React Testing Library | accepted |
| [0006](0006-match-handoff-boundary.md) | Match Handoff Boundary: Loopback Interop Listener Beside the Wails Binding Surface | accepted |
| [0007](0007-microsoft-login-and-ha-account-binding-design.md) | Microsoft Login Mapped onto HA Accounts — Design (Implementation Gated on Azure Approval) | proposed |
| [0008](0008-ha-only-auth-prep.md) | HA-only Auth Prep: Offline Entry Removed, Tokens in the OS Keychain, Product Disclaimer | accepted |
| [0009](0009-bundled-authlib-injector.md) | authlib-injector Agent Bundled in the Binary | accepted |
| [0010](0010-portable-data-dir-and-token-fallback.md) | Portable Data Directory and Automatic Keychain-to-File Token Fallback | accepted |
| [0011](0011-installed-page-loader-management.md) | Manage Game Loaders from Installed Versions | accepted |
| [0012](0012-instance-library-ten-hour-plan.md) | Instance Library and Installation Experience, Ten-Hour Execution Spec | executed (A/B1/B2/E/F, 2026-12-09; C/D deferred), landing page superseded by 0013 |
| [0013](0013-armorial-desktop-launcher.md) | Samuel as the Armorial desktop launcher | accepted; released 2026-12-20 |
