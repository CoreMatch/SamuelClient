# ADR-0003: Zero Contract Coverage in MC-Contract

> Historical decision. For current authentication, storage and handoff behavior see desktop.go::DesktopLogin and internal/session/store.go::Store and the unified launcher spec in MC-Contract.

- **Status**: accepted

## Context

MC-Contract is the documentation center and single source of truth for the HA
ecosystem's outward behavior (API standards, OpenAPI specs, dev guides). A
question for maintainers is whether SamuelClient's behavior is governed by any
contract there.

## Decision

This is a statement of current fact rather than a chosen design: **MC-Contract
does not cover SamuelClient**. The launcher's outward behavior is not defined
by any contract in that repository.

## Consequences

- SamuelClient's external behavior (its auth calls) is currently defined only
  by its own code and this knowledge base, not by a shared contract. The Wails
  binding surface is internal to the application, not an outward API.
- If MC-Contract later adds coverage for the launcher and an entry here
  conflicts with it, the contract wins and this entry must be fixed (see the
  Order of Authority in the index).
- Cost/limitation: there is no contract gate preventing drift between the
  launcher and the auth services it calls; changes to the HRPAuth endpoints (Yggdrasil protocol)
  it depends on are only caught at runtime/integration.

## Evidence

- MC-Contract positions itself as the ecosystem's contract center and lists its
  covered projects; SamuelClient is not among them: MC-Contract
  `/home/lnb/Desktop/HA/MC-Contract/README.md`
  (Project Structure lists HRPAuth, HRPAuth-Yggdrasil-API, HASkinLib,
  WinnerProxy, HASkinProxy, Cascade, Armorial-WebUI).
- The historical MC-Contract search found a name match in the Rusted Warfare
  documentation. The [Cascade integration overview](https://github.com/CoreMatch/MC-Contract/blob/main/docs/dev/Cascade/README.md) now identifies Avalon as its backend, which is separate from the Minecraft launcher.
  [xref] MC-Contract/docs/dev/Cascade/README.md.
- External protocol references (authlib-injector/CSL) are kept as immutable
  external standards in MC-Contract
  `/home/lnb/Desktop/HA/MC-Contract/docs/references/`, not as launcher
  behavior contracts.
- Not verified: none — this is a negative finding based on exhaustive grep of
  the MC-Contract working tree at its current `main`.
