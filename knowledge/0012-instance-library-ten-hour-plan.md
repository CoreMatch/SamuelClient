# SamuelClient 实例库与安装体验 · 十小时无人值守实施规格

状态：2026-12-09 已对齐产品范围，同日完成实施——A/B1/B2/E/F 经分支 `feat/ten-hour-instance-library` 合入 main（merge 提交 `7f33fb9`）。C（详情视图）与 D（修复工具）按计划未纳入本轮；§9 的 7.5h/8h 降级点与 §8 排除项维持未做属正常。本文保留作实施记录与后续 C/D 立项参考。

## 1. 本轮交付

目标用户经常切换原版、带加载器的模组配置和整合包。十小时交付三条完整路径，再加一条轻量诊断路径。

| 顺序 | 玩家路径 | 完成的含义 |
| --- | --- | --- |
| A | 打开启动器 → 在实例库找到正确的版本和目录 → 行内启动 | 实例库成为首页。相同版本的两个目录同时可见，启动命中所选目录。找回登录后仍停在原目标。 |
| B | 创建或复制 → 准备隔离目录 → 注册 → 回到实例库启动 | 新建支持原版、Fabric、Forge。整合包入口走既有导入。复制可以选择五类玩家文件，受管副本保留原包清单。 |
| E | 查看进度 → 取消或重试；或者选中实例 → 补全文件 → 复查结果 | 下载中心保留本次应用会话的任务，安全重试。可以补缺，且能替换有可靠哈希依据的损坏游戏二进制文件。 |
| F | 启动失败或退出 → 查到阶段与退出码 → 复制脱敏摘要 | 提供定位所需的最小信息。进程、启动请求和实例之间能够准确对应。 |

交付到 SamuelClient 任务分支，并生成 Linux amd64 与 Windows amd64 候选包、校验文件和验收清单。两端先做自动化验收，真实 BedWars 联调单列。允许调整首页、侧栏与主导航，使用现有 HA UI、双语词表和 Samuel 视觉。公开 Release、稳定 OTA、生产环境与其他仓库写操作在本轮范围之外。账号产品化、整套实例备份/交换格式、在线内容市场扩张和每实例 Java/内存策略另立规格。

## 2. 项目现状与验证证据

SamuelClient v0.3.2 is the latest public GitHub release observed on 2026-12-09. It has Linux amd64 and Windows amd64 portable assets. The source baseline is `3ea0b51fb76e9ff3cb9a50ecfcc38032b4c77a57` on `main`. The release tag resolves to `81737e50ad3bb06dea306bd7ce91dab69aae285c`. The source baseline includes brand assets, Fedora RPM packaging and BedWars v2 handoff commits added after that tag. [GitHub release](https://github.com/CoreMatch/SamuelClient/releases/tag/v0.3.2)

| 模块 | 当前行为与代码入口 | 对本轮的影响 |
| --- | --- | --- |
| Desktop shell | Go 1.26, Wails v2.15, React 19, TypeScript, Vite, local `ha-ui` submodule at `713bcc3e693afb2fb1ff0a82c95cd70f72a6918c`. `App.tsx` owns navigation, account, selection and the app-wide download feed. | Reuse existing components, bound methods and event lifecycle. Regenerate ignored `frontend/wailsjs` after any binding change. |
| Directory and profile | `internal/services/gamedir.go` stores registered roots and the default destination in launcher settings. `bindings.go:GetInstalledVersions` scans all registered roots, preserves same-version entries across roots and detects managed modpacks. `frontend/src/types.ts:versionKey` identifies a local selection by version and directory. | Several profiles can share one directory. Files such as saves, mods and settings belong to the directory. Distinguish shared directories from isolated instances in both storage and UI. |
| Existing interaction | `VersionManager` has install, modpack and installed tabs with nicknames and loader management. `HomeView` owns regular launch, global memory settings, selected Java and the live game log. `ModManager` operates on a registered game directory. | Use existing installation and launch paths. Count a feature only when it adds a user flow beyond selection, nickname or existing content installation. |
| Install and repair | Vanilla, Fabric and Forge have cancellable bindings, stage events and whole-operation retries. Java runtime installation verifies its archive hash before publication. Modpacks already support Modrinth search, local mrpack preview/import and receipt-based missing-file repair during launch. | Keep managed modpack repair ownership rules. The existing download queue is in-memory and keyed only by version ID. |
| Reliability gaps | `DownloadFile` opens the final name, ignores write and close errors and does not enforce expected size. The library cache skips by existence. Natives can suppress transfer/extraction errors and report success. `beginInstall` cancels the previous operation and immediately starts another under the same ID. | Reproduce each selected failure with a synthetic fixture or observable evidence before changing semantics. |
| Log handling | `launchGame` writes the launch command including a session credential to its local log. `TestSmokeLoginInstallLaunch` checks for the synthetic credential. | Redact before writing new logs and revise the assertion if the scope includes launch diagnostics. Keep the credential passed to Minecraft intact. |
| Arena | Samuel main includes v2. Arena's observed BedWars sender checkout was `0b9f7d7d7a84953088e4106cf334cc3bedbb704d` on `origin/brand/matchcore-arena-v1`. Linux has deep-link registration and tracked-process reconnect. Windows currently has a warm loopback path and manual fallback when disconnect cannot be confirmed. | Keep automatic regressions separate from real-game verification. The workspace's 2026-12-07 historical Linux test evidence does not certify a new candidate. |
| Packaging | The published workflow takes a tag and uploads GitHub Release assets. The Fedora RPM workflow uploads an Actions artifact with RPM OTA disabled at runtime. Stable OTA is managed separately by SamuelClient-releaser. | Use candidate-only jobs or local output as allowed by the run. |

本地基线通过 `go test ./...`, `go vet ./...`, `go test -race ./internal/interop ./internal/services .`, 前端生产构建、20 个文件共 143 个前端测试以及知识锚点校验（95 个）。前端 lint 为零错误，现有 hook 依赖警告一条，位于 `HomeView.tsx`。远端 main 已通过 [CI](https://github.com/CoreMatch/SamuelClient/actions/runs/47841955431), [RPM build](https://github.com/CoreMatch/SamuelClient/actions/runs/47841955954), and [knowledge anchors](https://github.com/CoreMatch/SamuelClient/actions/runs/47841955073). Windows 原生运行与桌面烟测需单独核验。

## 3. 竞品观察与取舍

| 启动器 | 核实的工作流 | Samuel 可借鉴的做法 |
| --- | --- | --- |
| Prism | Create an instance through Minecraft version and mod loader selection. Copy UI offers separate saves, options, resource packs, screenshots, shaders, servers and mods. | Prioritize how players choose a target directory and the files affected by the action. Existing shared Samuel roots require explicit boundaries. [Create instance](https://www.prismlauncher.org/wiki/getting-started/create-instance/) · [Instance copy](https://prismlauncher.org/wiki/help-pages/instance-copy/) |
| Modrinth App | Instance installs and content operations appear in a download manager, with detailed install stages, reasons for failure and a retry action. | Bring tasks, provenance, retryability and outcomes together where players already see Samuel downloads. [Modrinth App changelog](https://modrinth.com/news/changelog/?filter=app) |
| ATLauncher | The instance content view groups mods, resource packs and shaders and exposes installed-content operations. | Apply operations to a selected game directory and distinguish resource type, source and compatibility before any write. [Managing installed content](https://wiki.atlauncher.com/getting-started/managing-content/) |
| HMCL | Version isolation changes the game's working directory while retaining shared dependencies where possible. Its settings explain how this affects access to logs and user files. | Make the selected game's directory visible and make new instance boundaries explicit. Samuel can reuse its registered-root model without introducing a shared-dependency directory in this run. [HMCL settings guide](https://docs.hmcl.net/launcher/set-item-details.html#版本隔离) |
| PCL | Its version settings expose missing-file completion and its support workflow uses an exported error report. | Put repair beside the selected version or instance. Offer a small shareable diagnostic that excludes credentials and private paths. [PCL support and troubleshooting](https://github.com/PCL-Community/PCL2-1930/blob/form/README.md) |

本轮优先参考 HMCL 的目录隔离、PCL 的版本入口和补全文件、错误报告。Prism 只用于比较复制选项，Modrinth App 只用于比较任务阶段与重试。ATLauncher 的资源管理独立页面留作后续参考。

## 4. 页面、状态与数据的共同约定

- 主导航建议使用「实例库」「下载」「设置」，账号入口留在现有侧栏底部。「创建实例」是实例库的主操作，提供「游戏版本」和「整合包」两个入口。保留原设置、账号、加载器管理、模组管理、下载源设置、更新对话框和全局交接提示的可达路径。未直接移植竞品页面布局。
- 实例库使用 `GetInstalledVersions` 及已注册目录。行 ID 使用稳定的 `version_id + game_dir` 组合，沿用 `versionKey` 表达。后端目录匹配走同一套绝对路径清理和 Windows 大小写语义。保留前端从旧组合键读取昵称和最近选择的兼容入口。磁盘发现为准，旧本地列表按现有兼容逻辑参与展示，遇到歧义要求玩家确认目录。外部根目录由用户既有设置管理。
- 行显示自定义名或版本名、版本与加载器、目录及「共享目录」「隔离实例」「受管整合包」状态。共享提示按同一物理根内多条配置计算，发现软链接或路径别名时优先规范化现有根。两条配置共用目录时，复制对话框说明配置、模组和存档来自该目录。未完成配置可作为带解释的「需修复」行出现，缺少可信配方时修复按钮禁用并说明原因。受管包已有的启动前修复仍然可用。
- 已有注册路径、默认目录、版本昵称、账号选择、迁移和快捷启动数据继续可读。新建的显示名保存在由应用管理的根目录元数据，路径由后端分配随机稳定 ID，显示名允许重复。避免为已有外部目录写入标记。用现有 settings 能力或本地元数据存储实现，采用小范围向后兼容字段，无需删除旧数据或更换 SQLite schema。
- 共享产品状态由 App 层持有，页面切换保留下载和启动事件订阅。先读取账号、实例及安装中状态，再启用相应操作。空列表显示「创建实例」和既有添加目录路径。加载失败可重试，并与真正的空列表区分。确认和报错均有键盘可达、清楚标签和焦点恢复。新增用户可见文案覆盖 en 和 zh-CN。
- 公共业务 API 按 MC-Contract 解释。新能力走本地 Wails bindings。重用现有 `LaunchGame`、下载设置、`AddGameDir`、安装器、渲染组件和进程管理。修改 bindings 后生成 Wails JS/TS，并通过真实 frontend build 检查。局部重构仅服务本规格中的入口。

## 5. A · 实例库与行内启动

1. 将实例库接到 `App.tsx` 首页和默认导航。用 `VersionManager` 已有磁盘加载、昵称与加载器操作恢复现有能力。保留 `HomeView` 常规启动中请求组装、Java 选择、全局启动参数及会话检查的单一实现。实例行把目标直接传给这个方法，避免在 React 设置状态后马上读取旧选择。
2. 最近成功启动排前。成功定义为本地 `LaunchGame` 返回进程已启动；秒退由诊断处理。失败、未登录、仅选中均不更新顺序。剩下各行按名称、版本 ID、目录稳定排序。按行 ID 持久化最后启动时间，损坏的本地存储回落到稳定排序。手动普通启动更新对应行，Arena 保持自身授权流程。
3. 点击「启动」捕获当前行。若登录缺失，记住本次目标并打开现有登录；成功后还原并聚焦那一行，玩家再次明确点击可启动。退出或切换账号清理过期的待操作状态。只有仍存在且匹配同一路径的目标可以恢复。若进程启动在途，阻止同一次行内请求连点；同时保留正常的启动结果和全局交接。
4. 在库中提供「打开目录」作为低成本补充，仅允许打开已注册、现存、可解析的游戏根。通过系统文件管理器传入独立参数。Linux 或 Windows 后端不可用时保留可复制路径和可读错误。任何版本安装或修复成功后重新扫描目标根，并从后端返回值选择新行。
5. 验收 A1–A5。A1 两个目录的同一 ID 产生两行，启动请求精确命中所点击的根。A2 同根两个版本显示共享提示，已有昵称和活动选择迁移。A3 失败不提升排序，成功提升且重开仍保留。A4 无账号登录返回原行，行中目标消失时不会启动其他配置。A5 整合包、模组管理、加载器设置、账号、更新和 handoff 均可到达，打开目录不会解析 shell 字符。

## 6. B · 隔离创建与实例复制

### B1. 创建

- 从「创建实例」选择「游戏版本」。先填名称，再选 Minecraft 版本及原版/Fabric/Forge，Loader 可选列表沿用已有接口和兼容过滤。显示安装目标由 Samuel 管理、现有实例不会被移动。名称去除首尾空白，限制 1–80 个字符，拒绝控制字符。名称只做展示，不参与文件路径。缺版本、缺 Loader、硬盘不可写或缺必要 Java 时留在表单并给出行动提示。
- 在 `DataDir()/instances` 下为任务创建独占同盘 staging，使用现有 vanilla → loader 服务操作。使用同一 job 与取消上下文覆盖整个流程，避免取消正好发生在阶段转换时还开始下一步。新建最终目录形如 `instance-<opaque-id>`。安装器产出实际 Loader ID 时用它写入元数据和结果，避免通过猜测 Forge ID 找到旧配置。
- 注册前验证版本 JSON、预期客户端 JAR 或继承的 JAR、实际 Loader 配置及现有可启动判定。完整后写标记、关闭文件、检查取消、原子移动 staging、调用 `AddGameDir`。发布和注册构成完成点。若注册失败，只回收当前操作刚创建的目标。晚到取消与成功交错时以已注册状态为准。仅在注册成功后展示行并可启动。
- 从同一个创建入口选择「整合包」时接回现有 Modrinth 搜索或本地 `.mrpack` 预览/可选内容/安装流程，沿用原始受管包的 staging、凭据和收据。安装完成返回实例库并选中真实路径。原默认下载目标不变。
- B1 验收。原版、Fabric、Forge fixture 均建立独立可扫描行。相同名称及版本也产生两个根。下载或 Loader 失败、取消、注册失败时都没有可启动的半成品，原实例字节不变。取消后重试才发布一次。真实源不可访问时使用受控 fixtures，分别报告各 Loader 真实环境是否验证。

### B2. 复制

- 任何已识别且具有可解析版本配方的行可以复制，包括共享根、隔离根和受管整合包。缺关键版本元数据时显示「先修复实例」而非生成空副本。使用新名称及新目录，保留源逻辑版本和 Loader。对话框显示源路径及五个独立选项。默认勾选「配置」「模组」，其余三项默认关闭。
- 选项精确映射。「配置」为 `config/`、`defaultconfigs/`、`options.txt`。「模组」为 `mods/`，保留已有启用/禁用文件名。「资源包」为 `resourcepacks/`。「光影」为 `shaderpacks/`。「存档」为 `saves/`。空目录和缺项允许。共享根读到的文件属于整个目录，明确提示。启动器数据库、账号、日志、截图、服务器地址文件、任意根目录文件和其他版本的运行文件不在用户复制清单。
- 可启动副本需包括所选版本的必要运行文件及继承链。对已识别的跨 Loader 或历史游戏根，复用现有的安装器、配置读取和启动校验。优先复用可验证的本地必要文件，其余走已有下载/安装路径。不要盲复制整个旧根。复制过程始终写 staging，拒绝源与目标重叠、符号链接/重解析路径、特殊文件和路径越界。发现无法安全复制的选中项或运行依赖时保留源数据、清理 staging 并报告精确相对路径。Windows 用户正在使用文件时报告占用，以免出现静默跳过。
- 受管整合包副本保留原始 `.mrpack` 和校验收据，新的根单独注册。将用户未选类别记录为副本本地的省略规则，原始收据保持可读且不改写源。自动和显式修复均遵守副本规则，既能修复缺失运行文件与已选类别中的原包文件，也不会私自恢复没选的用户内容。例如未选模组时启动前不会用原清单偷偷补回这些模组。已存在但有用户改动的配置或仓库文件保留。报告可启动校验与「某模组未复制可能影响整合包是否能运行」是两回事。缺失或无效的受管清单须报出，禁止静默降为普通副本。
- 副本发布沿用 B1 的同盘 staging/注册顺序。取消后移除操作私有的 staging，不影响源及之前副本。内容复制可检查上下文并以文件数显示进度。最小版允许缩小视觉细节和进度粒度，保留独立路径、五类选项、源保护及整合包规则。
- B2 验收。由各类别唯一内容的 fixture 验证五个开关互不串扰。覆盖同根别名、跨根同版本、源被占用/失踪、取消中途、目标注册失败、Windows Unicode 名称和受管包省略后的修复。需要对源文件和目标中应保留文件做字节对比。对已注册副本修改配置或破坏测试文件后，再运行修复，确认源不变。

## 7. E · 下载中心、重试与补全文件

### E1. 会话内任务中心

- 从 `App.tsx` 保留一个 `download:progress` 订阅，复用 `DownloadQueue` 和 `downloadQueue.ts`，让下载成为独立页面而非随页面卸载的对话框。侧栏用活动数量作为入口状态。任务显示操作、实例名或版本、当前阶段、确定或不确定的进度、最终结果和可执行的下一步。成功、失败和取消分别显示。保留现有五条已结束记录的限制即可。
- 入口跟踪原版、Fabric、Forge、Temurin、整合包及现有启动修复。有可靠请求描述的独立任务支持直接重试。创建、复制和显式修复这三个新入口必须提供重试。既有调用若缺少安全的重试参数，给出回到原入口的操作。整合包指纹变化时强制重新预览，已注册实例禁止被重试成两个。重试参数保存在本次会话，用经过校验的结构记录，排除口令、令牌和完整认证请求。应用重启无需恢复任务。
- `version_id` 继续兼容现有观察者。在事件中增加标识操作的 `task_id` 和标识重试的 `attempt`，明确发出初始事件及一个终态事件。旧事件的回退只用于原有调用。下载队列和局部进度组件按任务匹配，忽略已结束尝试的晚到事件。重试产生新尝试，具体目录由已绑定的请求给出，不能受默认目录切换影响。取消请求针对任务及其当前尝试。同一目标正在修改时显示忙，保留第一笔任务。不同根可分别进度和取消。
- 复用当前 `installMu` 和取消传递。对相同根的创建、复制、安装/加载器写入和修复设置互斥边界，覆盖 Forge 的共享文件变更。锁在服务返回、文件关闭及清理完成后释放。避免为了取消另一个同名版本而触及其目录。取消期间显示「正在取消」，终态由操作返回决定，终态后才开放重试。暂不提供并行任务调度器或落盘任务队列。
- 确认失败原因和重试策略时使用实际错误。瞬态网络类可沿用有限次数与可取消的退避。校验不符、永久 HTTP 状态、目标忙或参数问题应明确提示。外层循环与已有资产请求重试不叠加扩大次数。可恢复错误留上下文，敏感路径和参数不进入交付报告。

### E2. 补全文件

| 对象 | 授权范围与行为 |
| --- | --- |
| 原版或可解析的 Loader | 补齐可从已安装配方和现有可信清单精确定位的客户端、库、原生库、资产和必要运行元数据。Fabric 或 Forge 运行文件缺失且无法仅从本地元数据补齐时，使用对应既有解析/安装流程在暂存位置生成缺件。识别不到精确版本/加载器时说明原因，避免装成别的版本。 |
| 受管整合包 | 使用既有收据和已验证源包恢复缺失文件，保留用户已修改内容和禁用文件。通过单独的 repair binding 调用现有填缺逻辑而无需启动游戏。应用副本本地省略规则。 |
| 已存在且损坏的游戏二进制 | 仅当当前版本的可信清单给出期望哈希、现有文件确实不匹配，才允许用已经验证过的新文件替换。包括能严格识别的客户端 JAR、依赖档和内容寻址的游戏资产。原生库仅在能追溯到可信归档并验证对应项时替换。 |
| 已存在但无期望哈希 | 报告「无法验证」或保留现状，不根据尺寸、时间戳、远端 200 或任意第三方元数据判坏。可判断缺失且配方能够精确定位时仍允许补缺。 |
| 玩家数据 | 已有 `saves`、模组、配置、资源包、光影、截图、服务器列表等原样保留。受管包可以按收据恢复缺失的选中项。显式修复不改写已存在的用户内容，不删除未知文件。 |

1. 入口位于该实例的行菜单。「补全文件」确认提示包含目录以及会替换经过校验确认损坏的运行文件。若正在运行本启动器管理的该目录进程或目录有写任务，说明需要关闭或等待。通过注册的目标及版本元数据验证来源路径，不接受任意文件路径作为修复指令。无法判定外部进程时保留对话框里的关闭游戏提示，遇到系统文件锁清楚报错。
2. 在使用的下载链路修复直接写最终路径的问题。下载到最终文件同目录的独占临时文件，检查写入、长度、Close、适用的发布哈希和取消状态，再用平台支持的文件替换发布。验证失败、取消、rename 失败或磁盘满时清理本次临时文件，保留旧文件。不能用先删旧文件再覆盖作为 Windows fallback。缓存命中至少要求常规文件及已有长度约束，显式修复在有哈希时做哈希校验，不能沿用「只要存在便跳过」。
3. Loader 缺失修复禁止在共享目标运行会大范围重写的外部 installer。先在隔离目录生成并验证精确产物，逐个发布可解析的缺件。原生归档的 HTTP、解包、写入及关闭错误应传播到任务；对于仍被判定适用且必需的归档，不能静默跳过。兼容规则明确判定不适用的条目继续跳过。运行文件的哈希使用现有配置与上游元数据，避免添加网络服务。
4. 成功结果显示已补齐、已替换、已保留及无法校验的数目。无任何动作也给出「检查完成，无需修复」。单文件交易边界清楚：取消或失败后留存已完成且验证通过的文件，说明已处理数和下一次可继续的范围。最后刷新实例库。任何未能补齐的必需文件须标为失败或部分完成，不能显示「可启动」。
5. E 验收。E1 串联 Apps 页面切换、完成、失败、取消、重试和相同版本不同根；故意延迟前一次终态并确保新一轮 UI 不回退。E2 用 `httptest` 模拟传输中断及正常 EOF 的长度错误。E3 注入正确大小但错误哈希的内容、404 及一个损坏现有 JAR；成功替换只发生一次，失败不截断旧文件。E4 验证无哈希、文件被占用、权限错误、零操作、缺失受管项和用户内容保护。E5 Linux 与 Windows 都检查同目录临时文件发布与取消；跨编译不能代替 Windows 文件语义验证。

## 8. F · 启动诊断

- 使用实际阶段，而非推测错误根因。至少区分「准备/检查」「启动进程失败」「进程已退出」。进程未启动时显示阶段与可读错误，无退出码。进程正常退出显示 0，非零退出保留原码，收到信号或无法取得退出码时如实显示。 `LaunchGame` 返回启动成功仍表示已 `Start()`，不会提前判定 Minecraft 已连服。
- 扩展已有 Go 启动服务与 Wails 事件，使用启动 ID 关联实例。等待由原有 `Wait` 所在线路处理一次，不能阻塞 Wails 启动响应或干扰 Linux BedWars 的受管进程句柄。进程启动和退出通知即使相邻也按 ID 协调。侧栏切换不丢失当前摘要。最小版只保留本次会话的最近一次诊断，错误摘要包含 OS、版本、Loader、阶段及退出码，无需实现历史库。
- 先修复 `mc_services.go` 把原始 argv 写日志的问题。Minecraft 真正执行时仍拿到必要参数。磁盘日志中移除命令打印或仅写有意义的脱敏字段。摘要按固定字段生成，省略原始日志、认证材料、完整本地路径和其他隐私字段。显式点复制才写入剪贴板。关闭诊断功能仍须保留日志修复。历史日志保持由用户管理，不自动清空。
- F 验收。fake Java 分别正常退出、非零退出及启动前失败，测试摘要与实例对应。用两个短命进程检查错序事件。将 synthetic token 传到假进程验证启动参数，同时在新磁盘日志和剪贴板摘要中断言完全不存在；更新 `TestSmokeLoginInstallLaunch` 当前的旧断言。Windows 使用原生测试可运行的 argv fixture，Linux 使用既有脚本 fixture。

## 9. 十小时顺序、验收门和缩水边界

| 相对时间 | 执行内容与结束标准 | 可复用入口 |
| --- | --- | --- |
| 00:00–00:45 | 重新固定基线，启动 Linux/Windows 候选验证任务，列出旧测试跳过和受阻条件。用本地 fixture 重现终态覆盖、坏文件及日志问题。 | `ci.yml`、`release.yml`、`rpm.yml`、`bindings_test.go`、`smoke_test.go` |
| 00:45–02:30 | A 实例库、导航、共享目录提示和快捷启动。先接已有扫描及启动路径，补齐 A1–A4。目录快捷方式还有时间再做。 | `App.tsx`、`HomeView`、`VersionManager`、`types.ts` |
| 02:30–04:20 | B1 隔离创建和现有整合包入口。通过 `git diff` 确认没有混入用户目录或备份。完成创建后打包一次早期候选，以验证产物流水线，最终仍以冻结后的新包为准。 | `InstallWizard`、`modpack_bindings.go`、`gamedir.go` |
| 04:20–05:40 | B2 复制。先跑普通版本和受管包一个 fixture，再扩展五项开关、来源规则和取消。 | `modpack_install.go`、`modpack_repair.go`、已有注册目录逻辑 |
| 05:40–07:45 | E 下载中心、主次任务控制、显式修复和选中流程的临时文件/校验保护。诊断日志脱敏可在安全范围内提前提交。 | `bindings.go`、`downloadQueue.ts`、`useInstallProgress.tsx`、`mc_services.go`、`mc_assets.go` |
| 07:45–08:30 | F 最小诊断及摘要。检查变更范围，冻结新功能。 | 启动进程等待与 Wails 事件 |
| 08:30–09:35 | 两平台自动化、候选包、既有 BedWars 回归。更新任何被合理改变的旧测试断言，记录每个验收 ID。 | 下文命令与打包路径 |
| 09:35–10:00 | 保存证据、汇总偏差、核对哈希和分支，回滚失败变更，清理测试资源。 | 任务分支和候选生产者 |

- 04:20 验收门。实例库和至少一条隔离创建 happy path 必须已形成可测试闭环。还未形成时，优先追回 A/B1，并压缩复制到一个对话框、无预览。优先去掉排序控件、复杂详情、打开目录之外的装饰性入口和任何二次导航扩展。
- 05:40 验收门。无可用复制闭环时，优先保证 E 的窗口。只交付通过隔离、文件开关和源保护测试的复制路径。受管副本规则未通过时明确报告 B2 的受管场景未交付，关掉对应入口。普通复制成功不可冒充完整复制成果。
- 07:45 验收门。任务中心、显式修复中的可信替换与用户数据保护优先于诊断历史或视觉装饰。诊断紧缩为阶段与退出码的最近结果，加按需复制摘要。新日志中去除凭据仍是候选门槛。
- 08:30 冻结。之后仅修复复现的失败、清理不安全入口和出包。没有经过两端自动化的包可作为未验证调试包保存，最终状态标 `BLOCKED`。最低产品成果是可启动的实例库、隔离创建与有清楚终态和安全重试的任务中心，任何缩减或受阻的修复、复制、诊断在报告中逐项列清。数据保护和账号/BedWars 回归不能用时间预算豁免。
- 验收收尾按 A1–A5、B1、B2、E1–E5、F，再加 `LINUX-PACKAGE`、`WINDOWS-PACKAGE`、`BEDWARS-AUTO`、`NO-LOG-CREDENTIALS` 报告。对于一个编号下的多个子场景记录分项，不允许用单一绿色勾遮盖部分失败。

## 10. 无人值守操作、包与复验

1. Record UTC timestamps, host OS, architecture, `git rev-parse HEAD`, `git submodule status --recursive`, versions of Go/Node/npm/Wails, and whether Linux/Windows runner slots can start during the first hour. Use a separate worktree and implementation branch based on the spec branch or on `origin/main` plus the spec commit. Fetch first. If main moved, compare touched paths and rerun baseline before applying this plan. Keep the main checkout and all other repositories out of the write scope.
2. Create a private temporary evidence directory and disposable data roots. Always launch candidate portable binaries from their own disposable directories. Samuel stores data beside a writable executable and may adopt data from `~/.hrpml`. For an actual local GUI run use a dedicated test OS user or VM, or isolated home and runtime with no real keychain/desktop registration access. Do not import a real player profile. Use per-test `t.TempDir`, local fixtures, and fake Java or runner-native stand-ins. Real network assets may supplement deterministic checks. Record that distinction.
3. Bootstrap in order from the repository root. Initialize the pinned submodule. Keep the ignored output directories and generated bindings for the run. Place candidate package files and reports outside the tracked tree. Keep any sanitized reproduction fixtures used by tests small.

```bash
git submodule update --init --recursive
export PATH="$(go env GOPATH)/bin:$PATH"
go install github.com/wailsapp/wails/v2/cmd/wails@v2.15.0
mkdir -p frontend/dist
touch frontend/dist/.gitkeep
wails generate module
npm ci --prefix ha-ui
npm ci --prefix frontend
npm run build --prefix frontend
npm test --prefix frontend
npm run lint --prefix frontend
go build ./...
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./internal/interop ./internal/services .
```

Run the knowledge-anchor checker from the Samuel repo. With the workspace paths available, run `bash /home/lnb/Desktop/HA/MC-Contract/scripts/check-knowledge-anchors.sh`. In an isolated runner use the existing workflow's checkout and fetching pattern. Keep historical evidence labeled as historical. Keep generated bindings, downloaded dependencies, game files and package output out of commits.

### 两平台自动化与候选包

- Linux amd64: run full frontend and Go gates, targeted race checks and the native Wails candidate build. Use Fedora RPM build as a packaging regression if time and a container or hosted slot permit. A Fedora RPM alone does not exercise the portable artifact path.
- Windows amd64: schedule a native runner early. Regenerate bindings, build and run frontend tests from the same lockfiles, run Go tests, and build the Wails executable using the repo's pinned toolchain. Existing Unix shell fixture skips need names and reasons. Add Windows-native fixtures for any new correctness property specific to Windows. Cross-compilation is build evidence only. Preserve a candidate artifact and a distinction between built, automated runtime-tested, and desktop-tested.
- On a Linux host use the Linux Wails build command from `.github/workflows/release.yml`, or its Wails build call after the bootstrap with `-m -s -skipbindings` when all frontend assets are already built. On an existing Linux-to-Windows cross build runner, the release workflow documents the MinGW compiler and platform flag. Do not invoke the release workflow itself for candidates. Use a branch-scoped, read-only artifact workflow if needed. Keep any version change out of this run and identify the candidate by immutable commit SHA both in filenames and the accompanying evidence manifest. Keep the signed stable updater outside the candidate distribution path.
- Produce `SamuelClient-candidate-<short-sha>-linux-amd64` and `SamuelClient-candidate-<short-sha>-windows-amd64.exe`, plus `SHA256SUMS` and a results manifest with source SHA, byte sizes, commands, results, run links and scope flags. Hash the actual uploaded or delivered byte streams. If native Windows tests cannot run by the stop time, mark the gate blocked and identify the exact missing runtime/tool or runner failure even if a cross-built EXE exists.

### BedWars 自动化与后续真实联调

- On both platforms, exercise the existing `internal/interop` validation, deep-link parsing and warm loopback, plus Wails frontend handoff behavior. Cover v1 confirmation, v2 authorized launch exactly once, expiration/no compatible account/no compatible version, and preservation of the selected directory when same-ID copies exist. Use local synthetic auth/profile values and a non-credential handoff. Treat Linux handler registration and Linux process/socket tracking as Linux-specific. Preserve Windows's manual fallback on ambiguous disconnect.
- Record real Linux warm/cold receiver, two real clients joining the same allocated room, rejoin after game disconnect, and settlement as a later cross-repo task. Record the exact Arena sender ref and the relevant server, VelocityGate and BedwarsRel refs at that time. Report Windows warm-path real verification separately from Windows cold-start and automatic reconnect work. Do not swap the actual gameplay acceptance for an authenticated loopback result.

### 超时、阻塞与回滚

- Measure elapsed time from the first setup command. The tenth hour is a hard stop after cleanup and reporting. Reserve the last 90 minutes for tests, candidate builds and reporting. Freeze new features at the start of that window. Fix regressions or revert the affected feature commit if a required gate turns red.
- On a build/network/CI failure retry once after identifying the likely transient cause, then switch to the planned alternate validation path. Explicitly mark which gate remains blocked. A missing installer tool, unavailable Java, or delayed runner never turns a skipped test into a pass. Keep each command bounded, using the repository timeouts where available. Record errors once and continue independent work.
- Commit and push each completed, independently tested change to the task branch. Use descriptive commits. Add only intended files. If the remote advances, fetch and reconcile without force-push. Separate code, tests and workflow only when each intermediate commit is coherent. Abort unsafe or ambiguous mutations rather than working around evidence, and continue a separate feature within its timebox.
- At hour 10, record every acceptance ID, actual status (`PASS`, `FAIL`, `BLOCKED`, or `DEFERRED`), the exact commands and platform, linked evidence, package SHA/size, final commit, and the smallest next action for every failed or deferred item. Avoid logging process environments, player profiles, command credentials, signing keys or infrastructure config. Retain sanitized evidence and delete only temporary files and processes the run created. Source rollback uses a small revert commit and refreshed package hashes, with no resets of shared branches or user data.
