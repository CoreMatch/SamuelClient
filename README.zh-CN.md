<div align="center">
  <img src="https://raw.githubusercontent.com/SamuelCheston/ha-assets/main/brand/samuel.svg" alt="SamuelClient" width="160">
  <h1>SamuelClient</h1>
  <p><strong>管好 Minecraft 实例，从容迎接下一场对局。</strong></p>
  <p><a href="./README.md">English</a></p>
</div>

SamuelClient 是一款 Minecraft 启动器，面向需要管理原版、Fabric 与 Forge 实例的玩家，在同一个桌面工作区中整合账号、模组、整合包、Java 运行时与 MatchCore 对局交接。

## 为什么选择 SamuelClient

- **整合包随行。** 搜索 Modrinth 整合包、导入本地 `.mrpack`，并在启动前修复缺失文件。
- **按你的方式管模组。** 导入本地 JAR，或为已安装的 Fabric、Forge 配置发现 CurseForge 与 Modrinth 模组。
- **选对 Java。** 跟踪已安装运行时，并为每个配置单独选择默认版本。
- **使用你的账号。** 离线与 Armorial 登录流程，支持不同的游戏方式。
- **验证后再更新。** 签名 OTA 清单与 SHA-256 下载校验共同保障更新来源。
- **顺畅进入 MatchCore。** 接收 Arena 交接，并使用所选账号启动指定对局。

## 进一步了解

- [v0.3.2 发布版](https://github.com/CoreMatch/SamuelClient/releases/tag/v0.3.2) — 已发布的 Linux 与 Windows 构建
- [Armorial Wiki](https://wiki.mcnb.dev/) — 生态文档
- [MatchCoreArena Client](https://github.com/CoreMatch/MatchCoreArena-Client) — 桌面匹配搭档
- [Armorial](https://auth.mcnb.dev/) — 账号服务

## 从源码构建

使用 [go.mod](go.mod) 指定的 Go 工具链、[CI](.github/workflows/ci.yml) 使用的 Node.js 22，以及检出版本固定的 Wails。安装前端依赖前先初始化共享设计系统子模块。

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

Go 接口变更后，重新生成绑定以更新 JavaScript 桥接层。打包桌面应用时安装[构建工作流](.github/workflows/ci.yml)列出的平台依赖，再运行 `wails build`。

## 兼容性与限制

0.3.2 版仅提供 Linux amd64 与 Windows amd64 构建；不支持 macOS、NeoForge、Quilt 与 CurseForge 整合包。

## 许可证与来源

依据 [AGPL-3.0](LICENSE) 授权；视觉素材为 [ha-assets](https://github.com/SamuelCheston/ha-assets) 中现有的 Samuel 品牌素材。
