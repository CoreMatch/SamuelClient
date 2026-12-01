# SamuelClient Logo 1.0.0 构造卡

- 产品：SamuelClient
- 稳定 ID：`samuel-client`
- 版本：1.0.0
- 日期：2026-12-02
- Canonical 路径：`HA/matchcore/SamuelClient/brand`
- 产物入口：`brand/samuel-client-manifest.json`
- 生成脚本：`brand/tools/build_brand.py`
- 验证记录：`brand/validation-20261202.md`

## 0. 登记表行（供 LOGO-SPEC §14 合并）

| 编号 | 产品 | 稳定 ID | 名称长度 | 识别锚点 | 符号/字标策略 | 气质坐标（几何/密度/开放/温度/动静） | 主色 | Canonical 路径 | 负责人 | 状态 |
|---|---|---|---|---|---|---|---|---|---|---|
| 待品牌负责人分配 | SamuelClient | `samuel-client` | 12 | 轮廓（方块 + 发射箭头） | 符号优先 | 3 / 4 / 4 / 4 / 2 | `#D9480F`（已批准） | `HA/matchcore/SamuelClient/brand` | 本设计会话 | 1.0.0 已交付；品牌已裁决，产品/法务待签 |

> 并行产品会话可能同时在写 §14，本行未直接改动共享规范文件，避免编号与行位冲突；品牌负责人可直接取本行并入登记表。编号建议由品牌负责人统一分配。

## 0.1 与 SamuelPortal 的关系（已核查，非同一产品家族）

结论：**SamuelClient 属于 MatchCore/CoreMatch 生态的 Minecraft 启动器；SamuelPortal 是作者个人作品集。两者只在名称上同源于作者 Samuel，不是同一产品家族，不共用标识。**

证据：

1. `SamuelClient` 仓库位于 `HA/matchcore/SamuelClient`，remote 为 `CoreMatch/SamuelClient`；`README.md` 明确其为跨平台 Wails Minecraft 启动器，管理实例、Mod、Java、账号并向 MatchCore Arena 交接。`wails.json` 的产品名为 “Samuel Client”。
2. `SamuelPortal` 位于 `/home/lnb/SamuelPortal`，remote 为 `SamuelCheston/SamuelPortal`，是个人作品集站点；其 `src/projects.ts` 把 `samuel portal` 列在 “Others”，把 `SamuelClient` 列在 “MatchCore > Minecraft”。
3. `HA/matchcore/MatchCore-Portal/knowledge/0004` 已确认 SamuelPortal 与 MatchCore Portal 是两个独立站点，互不链接。

因此本 Logo 不借用 SamuelPortal 的 “samuel.” 字标或圆点元素，也不做成两个互相不认识的联合标识。**如果主人希望建立 “Samuel” 伞品牌并让两个标识共享 DNA，这是品牌架构决策，需品牌负责人另行拍板；本卡不擅自假设。**

## 1. 身份定义

| 项目 | 结论 |
|---|---|
| 是什么 | 跨平台 Minecraft 启动器：实例、Mod、Java、账号与 MatchCore 交接 |
| 给谁用 | MatchCore / Armorial 生态中的 Minecraft 玩家；桌面端为主 |
| 一句话想法（≤20 字） | **方块一跃，进入下一场** |
| 识别锚点 | 轮廓：实心方块 + 向右上方发射的箭头 |
| 符号/字标策略 | 符号优先；16–32px 只看符号，160px 以上进入水平/堆叠锁版 |
| 最长名称 | SamuelClient（12 字符） |
| 最小使用面 | favicon 16px / 任务栏 / 应用图标 |
| 主要场景 | 应用图标、标题栏、安装器、更新弹窗、文档、MatchCore 交接页 |
| 不做什么 | 不做容器式徽章、不做字母缩写、不做渐变/发光/3D、不做教程式图形 |

## 2. 气质坐标（1–5）

| 维度 | 取值 | 说明 |
|---|---|---|
| 几何度 | 3 | 正交方块 + 45° 发射轴；比纯矩形符号更有方向，但不做尖锐竞技脸 |
| 密度 | 4 | 实心方块占视觉重量主体，箭头留出开放负空间 |
| 开放度 | 4 | 方块与箭头形成对角开口，小尺寸不闷 |
| 温度 | 4 | 余烬橙 + 40U 圆角 + 圆头笔画，延续既有“柔和产品感” |
| 动静 | 2 | 方块稳定，箭头提供单一方向性；不做速度线堆叠 |

## 3. 构造与共享参数

| 参数 | 值 |
|---|---|
| 母版画布 | 1000 × 1000 U |
| 网格 | 20 U |
| 活区 | 800 × 800 U（100–900） |
| Keyline | 正方形 720 × 720 U（140–860）；符号外接框 640 × 640 U（180–820），落在 keyline 内 |
| 主笔画 S | 72 U |
| 方块 | 400 × 400 U，x=180，y=420，圆角 R=40 U |
| 发射轴 | (580,420) → (740,260)，45°，stroke 72，圆头 |
| 箭头 | 实心三角 (820,180) – (780,300) – (700,220) |
| 符号 H × W | 640 × 640 U |
| 字标 cap height C | 360 U |
| H/C | 1.778（规范区间 1.6–2.4；为满足 160px 水平锁版 C≥16px，由 2.0 收至 1.778） |
| 水平间距 G | 160 U = 0.444C（规范 0.4–0.6C 区间内，略紧以保住 160px 下 C≥16px） |
| 堆叠间距 Gs | 144 U = 0.4C |
| 共享参数 | 20 U 网格；主笔画 72 U ≈ 字标主干 69.1 U（差 2.9 U，属光学对齐） |
| 字标字体 | Noto Sans Condensed Bold（Apache-2.0），转曲，tracking 0% |
| 字标墨迹宽 | 2762.02 U |
| 水平锁版 | 3580 × 640 U |
| 堆叠锁版 | 2780 × 1160 U |

### 3.1 符号坐标（全部落在 20 U 网格）

- 方块：`rect x=180 y=420 width=400 height=400 rx=40`
- 发射轴：`M580 420 L740 260`，`stroke-width=72`，`stroke-linecap=round`
- 箭头：`M820 180 L780 300 L700 220 Z`，实心填充

### 3.2 字标

- 字体：Noto Sans Condensed Bold，`NotoSans-CondensedBold.ttf`。
- 授权：Apache License 2.0；字体名称、授权类型、授权范围记录于 `FONT-NOTICE.md`，全文见 `FONT-LICENSE.txt`。
- 转曲：所有字形已转换为 SVG path；交付文件中没有 `<text>`。
- cap height：360 U；字标墨迹宽 2762.02 U；tracking 0%。
- 共享参数：字标主干实测 69.1 U，与符号笔画 72 U 光学对齐（差 2.9 U，≤4 U）。

## 4. 锁版与净空

| 锁版 | 画布 | 关系 | 最小尺寸 |
|---|---|---|---|
| 水平 | 3580 × 640 U | 符号在左，字标 cap 中心与符号视觉中心对齐；符号中心高于字标字面中心 2 U | 160 px（A 层）；96 px（B 层） |
| 堆叠 | 2780 × 1160 U | 符号居中在上；字标 cap 顶距符号底 144 U；整体居中 | 64 px |
| 仅符号 | 1000 × 1000 U | 保留 100 U 画布边距 | 24 px |
| favicon | 16 / 32 / 48 px | 16/32 手绘像素版，48 来自母版 | 16 px |

- 净空 1X = C = 360 U；四边至少 1X；最小屏不小于 4 px。160px 水平版 1X=16.09px，96px B 层 1X=9.65px。
- 水平锁版中，字标 cap 中心对齐符号视觉中心（符号中心再高 2 U），落实 §3.6.4 的 “符号视觉中心可高于字标字面中心 0–4 U”。因 H=1.778C，字标基线不与符号外接框底边重合；本卡以视觉中心规则为准，避免字标被压到方块底部。
- 标语锁版（1200 × 1200）未纳入本次“三锁版”交付；如需，建议使用 README 中的英文标语 “Your Minecraft instances, ready for the next match.”，待品牌负责人确认标语与版式后补。

## 5. 颜色

| 角色 | HEX | sRGB | CMYK | Pantone / 印刷 |
|---|---|---|---|---|
| Primary（已批准） | `#D9480F` | 217, 72, 15 | 0 / 67 / 93 / 15 | Pantone 173 C 邻近色，打样确认 |
| Ink | `#16181D` | 22, 24, 29 | 24 / 17 / 0 / 89 | 单色印刷用 K=100 |
| Paper | `#F7F8FA` | 247, 248, 250 | 1 / 1 / 0 / 2 | 纸白 |

- 主色数量：1；符号最多 2 色（Primary + Ink）；字标 1 色（Ink 或 Paper）。
- 渐变、滤镜、透明度叠加：无。
- 对比度：

| 背景 | Primary | Ink | Paper |
|---|---:|---:|---:|
| `#FFFFFF` | 4.30 | 17.76 | 1.06 |
| `#F5F5F5` | 3.94 | 16.29 | 1.03 |
| `#000000` | 4.88 | 1.18 | 19.76 |
| `#111111` | 4.39 | 1.06 | 17.77 |
| `#808080` | 1.09 | 4.50 | 3.72 |

- 允许：Primary/Ink 在白色、`#F5F5F5`、黑色、`#111111` 上使用（符号 ≥3:1，字标 ≥4.5:1）。
- 禁止：50% 中间灰底使用彩色或反白字标；中间灰上只允许 mono-black 符号（Ink 对灰 4.50），字标需换浅底或深底。
- Maskable 使用 Primary 底 + Paper 符号，对比 4.05；Apple touch 使用 Paper 底 + Primary/Ink 符号。

## 6. 变体

| 变体 | 规则 |
|---|---|
| primary-color | 方块 `#D9480F`，箭头/字标 `#16181D`；透明底 |
| mono-black | 全 `#16181D`；不依赖颜色，24px 可辨 |
| reverse-white | 全 `#F7F8FA`；深底使用；**单独修版**：笔画 68 U（主版 72 U，减重 4 U），不是正版直接反相 |

### 6.1 像素适配（16 / 24 / 32）

- 16px：方块 10×10 px，箭头 2px 折线头；**单色 Primary 剪影**（一个颜色、一个轮廓、一个识别特征）。
- 24px：方块 15×15 px，箭头 2px；双色。
- 32px：方块 20×20 px，箭头 3px；双色。
- 24/32 手绘，整数坐标；16 单色，24/32 双色。
- 16/24/32 均为 0/255 alpha，无半透明细线；不使用母版硬缩。
- 48px 及以上使用矢量母版渲染。

## 7. 光学修正与显式参数

| 项目 | 取值 | 理由 |
|---|---|---|
| 方块圆角 | 40 U | 延续 SamuelClient 既有“柔和产品感”，避免硬核竞技脸 |
| 笔画 | 72 U | 与字标主干 69.1 U 对齐；24px 下 1.73 px，可见 |
| 箭头尖端 | 实心三角收束 | 尖端不是细线，最小特征按 72 U 计；24px 仍保留方向 |
| 字标 cap 中心 | 比符号中心低 2 U | §3.6.4 的 0–4 U 视觉中心规则 |
| 字标 tracking | 0% | 不加宽不压缩；在 64px 堆叠下 cap 8.29 px |
| 反白笔画 | 68 U | 白底扩张导致视觉变重，单独减重 4 U |
| 像素版箭头 | 折线箭头头 | 16/24/32 下实心三角会糊，简化为 2/3px 折线头 |
| 像素版方块 | 10 / 15 / 20 px | 与母版 400/640 的比例一致，填满像素画布 |

## 8. 文件清单

以 `brand/samuel-client-manifest.json` 的 `files` 为准，包含：

- `master/`：symbol / horizontal / stacked 三个母版
- `svg/`：3 锁版 × 3 变体 = 9 个 SVG
- `png/`：symbol 9 档 × 3 变体、horizontal 5 档 × 3 变体、stacked 5 档 × 3 变体
- `favicon/`：`favicon.ico`（16/32/48 PNG 条目）、`appicon-180`、`maskable-192`、`maskable-512`
- `print/`：horizontal CMYK PDF、symbol CMYK PDF、symbol EPS

没有草稿、截图、旧版或临时文件。

## 9. 审批记录

| 角色 | 状态 | 说明 |
|---|---|---|
| 设计 | 自检通过 | 2026-12-02，V01–V21 自动/人工检查；V22 记录 |
| 品牌 | **已裁决** | 2026-12-02，主色 `#D9480F` 保留；不建立 “Samuel” 伞品牌，SamuelPortal 与 SamuelClient 判定为非同一家族 |
| 产品 | 待签 | 名称沿用仓库 canonical “SamuelClient”；标语锁版未交付 |
| 法务 | 待签 | 商标检索未执行（V23），不伪造；未使用 ®/™ |

## 10. 已知限制与品牌裁决

1. **主色所有权**：`#D9480F` 已由品牌裁决保留；它是按“发射/点火”语义与生态色位（MatchCore 绯红、Armorial 紫/青）避让后的结果。若日后更换，只需改 `tools/build_brand.py` 的 `PRIMARY` 并重跑，所有产物会同步再生。
2. **SamuelPortal 关系**：已裁决不建立 “Samuel” 伞品牌；两者为非同一家族，仅在登记表与 §0.1 保留说明，不做联合标识、不共享字标 DNA。
3. **中间灰底**：Primary 对 `#808080` 仅 1.09，Paper 3.72；禁止在中间灰上使用彩色/反白字标。
4. **法务**：商标检索、字体授权范围、竞品近似检查未在本会话执行；V23 标记为待办。
5. **32px 家族相似性**：本会话只做了一个产品，V22 仅记录，不冒充已完成家族测试。
6. **产品代码**：本交付只新增 `brand/`，未改动 SamuelClient 产品代码、前端主题或 ha-assets 中其他产品资产。
