<div align="center">
  <img src="https://raw.githubusercontent.com/SamuelCheston/ha-assets/main/brand/samuel.svg" alt="SamuelClient" width="160">
  <h1>SamuelClient</h1>
  <p><strong>Your Minecraft instances, ready for the next match.</strong></p>
  <p><a href="./README.zh-CN.md">简体中文</a></p>
</div>

SamuelClient is a Minecraft launcher for players managing vanilla, Fabric, and Forge instances. It brings accounts, mods, modpacks, Java runtimes, and MatchCore handoff into one desktop workspace.

## Why SamuelClient

- **Bring a pack along.** Search Modrinth packs, import local `.mrpack` files, and repair missing pack files before launch.
- **Manage mods your way.** Import local JARs or discover CurseForge and Modrinth mods for installed Fabric and Forge profiles.
- **Choose the right Java.** Track installed runtimes and select a default for each profile.
- **Use your account.** Offline and Armorial login flows support different ways to play.
- **Update with verification.** Signed OTA manifests and SHA-256-verified downloads keep updates trustworthy.
- **Continue into MatchCore.** Receive the Arena handoff and launch the assigned match with your selected account.

## Learn more

- [v0.3.2 release](https://github.com/CoreMatch/SamuelClient/releases/tag/v0.3.2) — published Linux and Windows builds
- [Armorial Wiki](https://wiki.mcnb.dev/) — ecosystem documentation
- [MatchCoreArena Client](https://github.com/CoreMatch/MatchCoreArena-Client) — desktop matchmaking companion
- [Armorial](https://auth.mcnb.dev/) — account services

## Build from source

Use the Go toolchain in [go.mod](go.mod), Node.js 22 as in [CI](.github/workflows/ci.yml), and the Wails version pinned by the checkout. Initialize the shared design-system submodule before installing frontend dependencies.

```bash
git submodule update --init --recursive
wails_version="$(go list -m -f '{{.Version}}' github.com/wailsapp/wails/v2)"
go install "github.com/wailsapp/wails/v2/cmd/wails@$wails_version"
mkdir -p frontend/dist
touch frontend/dist/.gitkeep
wails generate module
(cd ha-ui && npm ci)
(cd frontend && npm ci && npm run build && npm test)
go test ./...
```

The binding generation step refreshes the JavaScript bridge after Go API changes. For native packaging, install the platform dependencies listed in the [build workflow](.github/workflows/ci.yml) and run `wails build`.

## Compatibility and limits

Version 0.3.2 provides Linux amd64 and Windows amd64 builds only. macOS, NeoForge, Quilt, and CurseForge modpacks are not supported.

## License and provenance

Licensed under [AGPL-3.0](LICENSE). The visual is the existing Samuel brand asset from [ha-assets](https://github.com/SamuelCheston/ha-assets).
