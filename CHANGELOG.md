# Changelog / 更新日志

All notable changes to NativeIDEA are documented in this file.
本文件记录 NativeIDEA 各版本的主要变更。

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.6] - 2026-12-29

### Added / 新增

- **Automatic Managed Language Server & Debugger Installation and Upgrades / 按项目自动安装与升级托管语言服务器及调试器**: Added project-aware background auto-installation of missing LSP language servers and DAP debuggers alongside session-safe automatic upgrades of NativeIDEA-managed tools across macOS, Windows, and Linux ([Issue #119](https://github.com/nativeidea-dev/nativeidea/issues/119), [PR #122](https://github.com/nativeidea-dev/nativeidea/pull/122)).
  新增面向项目的后台自动安装缺失 LSP 语言服务器与 DAP 调试器能力，并支持跨 macOS、Windows 与 Linux 的 NativeIDEA 托管工具会话安全自动升级（Issue #119、PR #122）。
- **Inline Navigation Chooser Merging Plugin Targets & LSP Usages / 合并插件导航目标与 LSP 引用的行内选择浮窗**: Merged plugin-contributed navigation targets and LSP usages into a unified inline chooser popup with virtualized list rendering, lifecycle and security hardening, and Go fallback support ([Issue #113](https://github.com/nativeidea-dev/nativeidea/issues/113), [PR #118](https://github.com/nativeidea-dev/nativeidea/pull/118)).
  将插件贡献的导航目标与 LSP 引用合并至统一的行内选择浮窗，提供虚拟化列表渲染、生命周期与安全加固以及 Go 兜底支持（Issue #113、PR #118）。
- **Endpoints Default Grouping & Single-Click Source Navigation / Endpoints 端点默认分组与单击跳转源码**: Added default hierarchical grouping in the Endpoints tool window and enabled single-click navigation from discovered endpoints directly to their source declarations ([Issue #95](https://github.com/nativeidea-dev/nativeidea/issues/95), [PR #101](https://github.com/nativeidea-dev/nativeidea/pull/101)).
  为 Endpoints 工具窗口新增默认层级分组，并支持单击已发现的端点直接跳转至对应源码声明处（Issue #95、PR #101）。
- **Bilingual GitHub Issue YAML Forms / 双语 GitHub Issue YAML 表单模板**: Added English and Simplified Chinese GitHub Issue templates for bug reports, feature requests, and plugin requests ([PR #114](https://github.com/nativeidea-dev/nativeidea/pull/114)).
  新增中英双语 GitHub Issue YAML 表单模板，覆盖缺陷报告、功能建议与插件请求（PR #114）。

### Changed / 改进

- **NSGo v0.8.0 Upgrade & Native API Adoption / 升级 NSGo v0.8.0 并采用新版原生 API**: Upgraded `github.com/nsgo-dev/nsgo` from `v0.7.0` to `v0.8.0`, resynced `.agents/skills/nsgo` and `locales/catalog_gen.go`, and adopted v0.8.0 native capabilities across the workbench including semantic `core.Color`/`ThemeColor` tokens, `OnWheel` content-space normalization and decline, in-place `Editor`/`diff.View`/`Input`/`NodeCode` `*Func` props, `ResizablePanelGroup` `HandleStyleOf` styling across all splitters, `OnAuxClick` middle-click handling, terminal `CopyOnSelect`, `DataTable` `CellRangeSelect`, `Text` `TestIDFunc`, macOS `WindowFocused` multi-window menu bar handling, and `core.DecorationZigzag` diagnostic underlines ([Issue #23](https://github.com/nativeidea-dev/nativeidea/issues/23), [PR #124](https://github.com/nativeidea-dev/nativeidea/pull/124)).
  将 `github.com/nsgo-dev/nsgo` 从 `v0.7.0` 升级至 `v0.8.0`，同步更新 `.agents/skills/nsgo` 与 `locales/catalog_gen.go`，并在工作台全面落地新版原生能力：语义化 `core.Color`/`ThemeColor` 令牌、`OnWheel` 内容空间归一化与回绝、`Editor`/`diff.View`/`Input`/`NodeCode` 就地 `*Func` 属性、全量 42 处 `ResizablePanelGroup` `HandleStyleOf` 分割条样式、`OnAuxClick` 中键事件、终端 `CopyOnSelect`、`DataTable` `CellRangeSelect`、`Text` `TestIDFunc`、macOS `WindowFocused` 多窗口菜单栏处理以及 `core.DecorationZigzag` 诊断波浪线（Issue #23、PR #124）。
- **Large Multi-Project Tab Switching Performance & Rescan Isolation / 大型多项目标签页切换性能优化与重扫隔离**: Eliminated tab-switch lag, decoration churn, and background rescan storms (Endpoints index, Git, TODOs, directory reads, and Spring model scans) when switching back to large kept-alive project tabs via per-tree editor/toolbar state scoping and memoized Endpoints, keymap, and LSP lookups ([Issue #97](https://github.com/nativeidea-dev/nativeidea/issues/97), [PR #103](https://github.com/nativeidea-dev/nativeidea/pull/103)).
  通过按项目树隔离编辑器与工具栏状态以及记忆化 Endpoints、Keymap 与 LSP 查找，彻底消除切回大型保活项目标签页时的卡顿、装饰抖动与后台重扫风暴（Endpoints 索引、Git、TODO、目录读取与 Spring 模型扫描）（Issue #97、PR #103）。

### Fixed / 修复

- **Windows Subprocess Console & Terminal Popup Suppression / 修复 Windows 子进程弹出控制台/终端窗口**: Prevented stray console and Windows Terminal popup windows from flashing when spawning background subprocesses on Windows while preserving normal GUI launches and hardening teardown and AST audits ([Issue #111](https://github.com/nativeidea-dev/nativeidea/issues/111), [PR #117](https://github.com/nativeidea-dev/nativeidea/pull/117)).
  修复 Windows 平台后台子进程启动时弹出多余控制台或 Windows Terminal 窗口的问题，同时保留正常 GUI 应用启动并加固进程清理与 AST 静态审计（Issue #111、PR #117）。
- **Top Editor Banners Removed & Workbench Feedback Routing / 移除编辑器标签栏上方横幅并统一反馈路由**: Removed disruptive top banners above the editor tab bar and routed workbench and LightEdit feedback cleanly through status-message notifications with root-scope timer ownership ([Issue #121](https://github.com/nativeidea-dev/nativeidea/issues/121), [PR #123](https://github.com/nativeidea-dev/nativeidea/pull/123)).
  移除编辑器标签栏上方的顶部横幅，并将工作台与 LightEdit 反馈统一路由至由根作用域托管定时器的状态栏通知消息（Issue #121、PR #123）。
- **Editor Hover Popup Flicker & Viewport-Edge Placement / 修复编辑器悬停浮窗闪烁与视口边界定位**: Fixed editor hover popup flickering, viewport-edge placement clipping, hover lifecycle cleanup, and diagnostic race conditions ([Issue #112](https://github.com/nativeidea-dev/nativeidea/issues/112), [PR #116](https://github.com/nativeidea-dev/nativeidea/pull/116)).
  修复编辑器悬停（Hover）浮窗闪烁、视口边缘裁切定位、悬停生命周期清理及诊断并发竞态问题（Issue #112、PR #116）。
- **Git Log Layout, Branch Tree, Graph, Typography & Submenu Scroll Handling / 修复 Git Log 布局、分支树、提交图谱、排版与子菜单滚动关闭**: Refined Git Log layout, branch tree grouping, graph density, toolbar icons, typography, structured containing refs, pagination, and commit details pane, and fixed Git branch submenus to dismiss cleanly on scroll and guard off-viewport anchors ([Issue #99](https://github.com/nativeidea-dev/nativeidea/issues/99), [Issue #106](https://github.com/nativeidea-dev/nativeidea/issues/106), [Issue #115](https://github.com/nativeidea-dev/nativeidea/issues/115), [PR #104](https://github.com/nativeidea-dev/nativeidea/pull/104), [PR #110](https://github.com/nativeidea-dev/nativeidea/pull/110), [PR #120](https://github.com/nativeidea-dev/nativeidea/pull/120)).
  精细打磨 Git Log 布局、分支树分组、提交图谱密度、工具栏图标、排版、结构化包含引用、分页与提交详情面板，并修复 Git 分支子菜单滚动自动关闭与离屏锚点保护（Issue #99、Issue #106、Issue #115、PR #104、PR #110、PR #120）。
- **Git Log Pagination Scroll Reset & Unchanged Git Changes Diff Preservation / 修复 Git Log 分页重置滚动归顶与未变更 Git 差异视图防重建**: Reset the Git Log commit list scroll offset to the top when reloading commits across sort, filter, or branch changes, and avoided tearing down unchanged Local Changes diff views during background Git status refreshes so hunk stage/unstage actions are never dropped ([PR #125](https://github.com/nativeidea-dev/nativeidea/pull/125)).
  修复 Git Log 在切换排序、筛选或分支重载提交时列表滚动位置未归顶的问题，并在后台 Git 状态刷新未产生实质变更时避免重建 Local Changes 差异视图，防止代码块暂存/取消暂存点击丢失（PR #125）。
- **Services Tool Window Visual & Running/Stopped State Polish / 修复 Services 工具窗口视觉细节与运行/停止状态呈现**: Polished Services tool window stopped and running state layouts, toolbar icons, HTTP history, narrow-pane layout, Docker Compose discovery, and locate/selection behavior ([Issue #96](https://github.com/nativeidea-dev/nativeidea/issues/96), [Issue #105](https://github.com/nativeidea-dev/nativeidea/issues/105), [PR #102](https://github.com/nativeidea-dev/nativeidea/pull/102), [PR #108](https://github.com/nativeidea-dev/nativeidea/pull/108)).
  精细完善 Services 工具窗口在运行与停止状态下的视觉布局、工具栏图标、HTTP 历史、窄面板适配、Docker Compose 发现以及定位/选中状态同步（Issue #96、Issue #105、PR #102、PR #108）。
- **Managed Toolchain Isolation & `java-analyzer` GitHub Release Install / 严格隔离托管语言服务器/调试器目录并接入 `java-analyzer` 托管安装**: Strictly isolated language server and debugger discovery and installation to NativeIDEA-managed directories, wired `java-analyzer` managed GitHub release installation, and enforced installable primary LSP invariants ([Issue #93](https://github.com/nativeidea-dev/nativeidea/issues/93), [Issue #107](https://github.com/nativeidea-dev/nativeidea/issues/107), [PR #98](https://github.com/nativeidea-dev/nativeidea/pull/98), [PR #109](https://github.com/nativeidea-dev/nativeidea/pull/109)).
  严格将语言服务器与调试器的发现和安装隔离至 NativeIDEA 托管目录，接入 `java-analyzer` 的 GitHub Release 托管安装，并强制保障主 LSP 均可托管安装的不变量（Issue #93、Issue #107、PR #98、PR #109）。
- **Idle Plugin Stripe Icons & Monochrome Database Icon / 隐藏空闲插件底栏图标并修正单色 Database 图标**: Hid idle bottom plugin stripe icons, hardened monochrome SVG fallback with `on_use` manifest handling and multi-tab dock cleanup, and rendered a monochrome Database tool window icon ([PR #100](https://github.com/nativeidea-dev/nativeidea/pull/100)).
  隐藏空闲状态的底部插件边栏图标，加固单色 SVG 回退、Manifest `on_use` 与多标签页停靠区清理，并将 Database 图标渲染为单色样式（PR #100）。

## [0.1.5] - 2026-12-24

### Added / 新增

- **Services Tool Window Overhaul / Services 工具窗口全面升级**: Upgraded the Services tool window with a unified two-pane service tree, tree toolbar, grouped Dashboard, vertical right-side console toolbar with stack-trace navigation, PID inspection, Thread Dump, and graceful shutdown, automatic Spring Boot routing, live Actuator tabs (`Beans`, `Health`, `Mappings`, `Environment`), a collapsible native Canvas performance monitor drawer, unified Docker/Compose, HTTP Requests, persistent Tomcat, and custom run configurations, and a complete set of ExpUI dark/light vector icons ([Issue #75](https://github.com/nativeidea-dev/nativeidea/issues/75), [PR #77](https://github.com/nativeidea-dev/nativeidea/pull/77), [PR #88](https://github.com/nativeidea-dev/nativeidea/pull/88), [PR #90](https://github.com/nativeidea-dev/nativeidea/pull/90)).
  全面升级 Services 工具窗口，新增统一双栏服务树、树工具栏、分组 Dashboard、右侧垂直控制台工具条与堆栈跳转、PID/Thread Dump/优雅退出、Spring Boot 自动路由、实时 Actuator（`Beans`/`Health`/`Mappings`/`Environment`）4 页签、右侧可折叠原生 Canvas 性能监控抽屉、统一 Docker/Compose、HTTP Requests、持久化 Tomcat 与自定义运行配置，以及整套 ExpUI 深/浅色矢量图标（Issue #75、PR #77、PR #88、PR #90）。
- **Endpoints Tool Window Overhaul / Endpoints 端点工具窗口全面升级**: Upgraded the Endpoints tool window with a multi-protocol discovery engine (`HTTP`, `WebSocket`, `GraphQL`, `gRPC`, `OpenAPI`), a complete set of 24 ExpUI dark/light icons, a resizable master-detail split layout with filterable grouped trees, four detail tabs (`Documentation`, embedded runnable `HTTP Client`, live `OpenAPI 3.0.3`, and multi-language code examples), editor gutter endpoint icon menus, a Search Everywhere Endpoints tab with Go to URL Mapping, Find Usages, and `.http` URL autocompletion ([Issue #80](https://github.com/nativeidea-dev/nativeidea/issues/80), [PR #84](https://github.com/nativeidea-dev/nativeidea/pull/84), [PR #87](https://github.com/nativeidea-dev/nativeidea/pull/87), [PR #89](https://github.com/nativeidea-dev/nativeidea/pull/89)).
  全面升级 Endpoints 端点工具窗口，新增多协议（`HTTP`/`WebSocket`/`GraphQL`/`gRPC`/`OpenAPI`）发现引擎、全套 24 枚 ExpUI 深/浅色图标、主从可调分栏与筛选分组树、`Documentation`/内嵌可运行 `HTTP Client`/实时 `OpenAPI 3.0.3`/多语言代码示例 4 页签、编辑器 Gutter 端点图标菜单、Search Everywhere 端点标签与 Go to URL Mapping、Find Usages 以及 `.http` URL 自动补全（Issue #80、PR #84、PR #87、PR #89）。

### Changed / 改进

- **Multi-Project Tab Switching Performance / 多项目 Tab 切换性能优化**: Eliminated node reconstruction and UI hitching when switching between multi-project tabs, reducing UI switch latency from `104.82ms` to `1.39ms` (`75.4x` speedup) ([Issue #68](https://github.com/nativeidea-dev/nativeidea/issues/68), [PR #73](https://github.com/nativeidea-dev/nativeidea/pull/73)).
  消除多项目 Tab 切换时的节点重建与卡顿，将 UI 切换耗时由 `104.82ms` 降至 `1.39ms`（`75.4×` 提速）（Issue #68、PR #73）。
- **Update Project Dialog Layout & Localization Alignment / 更新项目（Update Project）弹窗布局与本地化对齐**: Aligned the Update Project dialog bottom button order, update-type header row, incoming commit count summary, and English/Simplified Chinese localization copy ([Issue #70](https://github.com/nativeidea-dev/nativeidea/issues/70), [PR #72](https://github.com/nativeidea-dev/nativeidea/pull/72)).
  对齐更新项目（Update Project）弹窗底部按钮顺序、更新类型标题行、入站提交数摘要以及中英文本地化词条（Issue #70、PR #72）。
- **README Screenshots & Measured Benchmarks / 更新 README 截图与实测性能基准**: Added Islands Dark/Light hero screenshots and `v0.1.4` measured performance benchmarks to the README documentation ([Issue #79](https://github.com/nativeidea-dev/nativeidea/issues/79), [PR #81](https://github.com/nativeidea-dev/nativeidea/pull/81)).
  更新 README 的 Islands 深/浅色主视图截图与 `v0.1.4` 实测性能基准数据（Issue #79、PR #81）。

### Fixed / 修复

- **Main Window Bounds Persistence & Editor Scroll Restore Timing / 主窗口尺寸位置持久化与编辑器滚动恢复时序修复**: Persisted main window size, position, maximized, and fullscreen states across restarts and updates with multi-display bounds clamping and synchronous flushing before update restarts, and deferred editor session scroll restoration until after viewport layout to eliminate scroll jumps ([Issue #83](https://github.com/nativeidea-dev/nativeidea/issues/83), [Issue #82](https://github.com/nativeidea-dev/nativeidea/issues/82), [PR #85](https://github.com/nativeidea-dev/nativeidea/pull/85)).
  实现主窗口尺寸、位置、最大化与全屏状态跨更新与重启持久化，支持多屏边界裁剪与更新重启前同步落盘，并修复编辑器会话恢复早于视口布局导致的跳滚时序问题（Issue #83 / Part of #82、PR #85）。
- **Managed Language Server & Debugger Asset Resolution and Hardening / 全目录托管语言服务器与调试器资产解析修复与安全加固**: Fixed downloadable asset resolution across the managed catalog including `java-debug`, `jdtls`, and `groovy`, and hardened managed launch script escaping, Windows `.cmd`/`.bat` executable lookup, and non-loopback HTTPS redirect downgrade protection ([Issue #69](https://github.com/nativeidea-dev/nativeidea/issues/69), [PR #74](https://github.com/nativeidea-dev/nativeidea/pull/74)).
  修复全目录托管语言服务器与调试器（含 `java-debug`、`jdtls`、`groovy` 等）下载安装资产解析问题，并加固托管启动脚本转义、Windows `.cmd`/`.bat` 定位与非回环 HTTPS 重定向防降级保护（Issue #69、PR #74）。
- **Push Commits Net Diff Across Merge Commits & Dialog Layout / 推送提交（Push Commits）弹窗布局与 Merge Commit 净变更修复**: Computed accurate outgoing net changes across pull-merge commits using `<remoteTarget>..HEAD` and `--cc` combined diffs, cached non-merge single-commit file lists to eliminate file-tree spinner flashes on commit selection, and aligned the Push Commits dialog bottom button order, directory-grouped changed-files tree, and interactions ([Issue #76](https://github.com/nativeidea-dev/nativeidea/issues/76), [PR #78](https://github.com/nativeidea-dev/nativeidea/pull/78), [PR #91](https://github.com/nativeidea-dev/nativeidea/pull/91)).
  基于 `<remoteTarget>..HEAD` 与 `--cc` 组合差异精准计算并展示跨 Merge Commit 的待推净变更，缓存非 Merge 单提交文件列表以消除切换提交时的文件树 Spinner 闪屏，同时对齐推送提交（Push Commits）弹窗底部按钮顺序、目录树分组与交互体验（Issue #76、PR #78、PR #91）。

## [0.1.4] - 2026-12-24

### Added / 新增

- **Plugin Secrets, SSH Tunnels & Isolated Data/Cache Directories (`nativeidea.secrets.v1`, `nativeidea.ssh.v1`) / 插件密钥存储、SSH 隧道与隔离数据/缓存目录（`nativeidea.secrets.v1`、`nativeidea.ssh.v1`）**: Added off-engine `nativeidea.secrets.v1` wrapping the OS keychain with `plugin:<id>:` key isolation and `secrets` permission gating, `nativeidea.ssh.v1` providing local loopback SSH tunnels reusing IDE SSH configurations without exposing private keys (with quota limits, teardown on deactivation, and `ssh_tunnel` permission gating), and `0700` symlink-safe per-plugin `data_dir` and `cache_dir` provisioning ([Issue #64](https://github.com/nativeidea-dev/nativeidea/issues/64), [PR #66](https://github.com/nativeidea-dev/nativeidea/pull/66)).
  新增离引擎 `nativeidea.secrets.v1`（按 `plugin:<id>:` 隔离封装系统钥匙串与 `secrets` 权限门控）、`nativeidea.ssh.v1`（复用 IDE SSH 配置实现零私钥暴露的本地回环隧道，支持配额控制、停用回收与 `ssh_tunnel` 权限门控），以及 `0700` 防软链插件 `data_dir` / `cache_dir` 预置（Issue #64、PR #66）。
- **Rich Plugin UI, Virtualized DataTable, Interactive Tree & Custom Editor Tabs (`nativeidea.views.v1`) / 插件富 UI、虚拟化 DataTable、交互树与自定义 Editor Tab（`nativeidea.views.v1`）**: Implemented `nativeidea.views.v1` rich UI capabilities on `nativeidea-plugin-sdk` `v0.4.0`, including `LayoutMode: "fill"`, header toolbars, sanitized SVG icons, virtualized `base/datatable.DataTable` with in-place `updateDataTable`, upgraded interactive trees with context menu `MenuItemID` routing, rich layout and form widgets (`tabs`, `split`, `toolbar`, `input`, `select`, `checkbox`, `code`, `spinner`, `progress`), and handle-bound custom Editor Tabs ([Issue #64](https://github.com/nativeidea-dev/nativeidea/issues/64), [PR #65](https://github.com/nativeidea-dev/nativeidea/pull/65)).
  基于 `nativeidea-plugin-sdk` `v0.4.0` 实现 `nativeidea.views.v1` 富 UI 能力，支持 `LayoutMode: "fill"`、Header Toolbar、清洗 SVG 图标、虚拟化 `base/datatable.DataTable` 与就地 `updateDataTable`、升级版交互树及右键 `MenuItemID`、`tabs`/`split`/`toolbar`/`input`/`select`/`checkbox`/`code`/`spinner`/`progress` 组件以及 Handle 绑定自定义 Editor Tab（Issue #64、PR #65）。
- **Plugin Virtual Documents, Editor Top Bar, Action Args & Stateful UI Dialogs/Pickers (`nativeidea.editor.v1`, `nativeidea.actions.v1`, `nativeidea.ui.v1`) / 插件虚拟文档、编辑器顶栏、Action 参数与有状态 UI 弹窗/选择器（`nativeidea.editor.v1`、`nativeidea.actions.v1`、`nativeidea.ui.v1`）**: Added `nativeidea.editor.v1` virtual documents backed by `os.OpenRoot(data_dir)` isolation with `ReadOnly` protection and editor top toolbars, `Args` forwarding and `hasAction` queries in `nativeidea.actions.v1`, and multi-tab stateful modal dialogs (`KeepOpen`, `StatusBanner`, `updateModalDialog`, `closeModalDialog`) plus native file open/save pickers in `nativeidea.ui.v1` ([Issue #64](https://github.com/nativeidea-dev/nativeidea/issues/64), [PR #67](https://github.com/nativeidea-dev/nativeidea/pull/67)).
  实现 `nativeidea.editor.v1` 虚拟文档（`os.OpenRoot(data_dir)` 隔离与 `ReadOnly` 保护）及编辑器顶栏、`nativeidea.actions.v1` 的 `Args`/`hasAction`，以及 `nativeidea.ui.v1` 多标签有状态弹窗（`KeepOpen`/`StatusBanner`/`updateModalDialog`/`closeModalDialog`）与原生文件/保存选择器（Issue #64、PR #67）。

### Changed / 改进

- **Plugin SDK Upgrade (`nativeidea-plugin-sdk` `v0.4.0`) / 升级插件 SDK（`nativeidea-plugin-sdk` `v0.4.0`）**: Upgraded `github.com/nativeidea-dev/nativeidea-plugin-sdk` from `v0.3.0` to `v0.4.0` to enable the v0.4.0 host capabilities across secrets, SSH tunnels, rich views, virtual documents, actions, and stateful UI dialogs ([Issue #64](https://github.com/nativeidea-dev/nativeidea/issues/64), [PR #66](https://github.com/nativeidea-dev/nativeidea/pull/66), [PR #65](https://github.com/nativeidea-dev/nativeidea/pull/65), [PR #67](https://github.com/nativeidea-dev/nativeidea/pull/67)).
  将 `github.com/nativeidea-dev/nativeidea-plugin-sdk` 从 `v0.3.0` 升级至 `v0.4.0`，支撑密钥存储、SSH 隧道、富 UI 视图、虚拟文档、Action 参数与有状态弹窗等全套 v0.4.0 插件宿主能力（Issue #64、PR #66、PR #65、PR #67）。

## [0.1.3] - 2026-12-23

### Added / 新增

- **Maven & Gradle Dependency Analyzer / Maven 与 Gradle 依赖分析器**: Added a native dual-pane Dependency Analyzer view for Maven and Gradle projects with conflict detection, dependency path tree inspection, safe build-file `Exclude` actions, and entry points from the toolbar, context menus, and Command Palette ([Issue #53](https://github.com/nativeidea-dev/nativeidea/issues/53), [PR #61](https://github.com/nativeidea-dev/nativeidea/pull/61)).
  新增 Maven 与 Gradle 依赖分析器原生双栏视图，支持依赖冲突检测、依赖路径树查看、构建文件安全 Exclude 操作，并提供工具栏、右键菜单与命令面板入口（Issue #53、PR #61）。
- **Method Breakpoints & Field Watchpoints / 方法断点与字段监视断点**: Added debugger support for Method Breakpoints and Field Watchpoints via DAP function and data breakpoints, with dedicated gutter icons, a grouped Breakpoints dialog, and a `Watch Field` context action in the Variables view ([Issue #52](https://github.com/nativeidea-dev/nativeidea/issues/52), [PR #58](https://github.com/nativeidea-dev/nativeidea/pull/58)).
  新增调试器方法断点（Method Breakpoints）与字段监视断点（Field Watchpoints），接入 DAP 函数/数据断点能力，提供 Gutter 专用图标、分组 Breakpoints 对话框以及 Variables 视图右键 Watch Field 快捷操作（Issue #52、PR #58）。
- **Git Log Overhaul, Docked Stash/Shelf & Standalone Diff Viewer Toolbar / Git Log 重构、停靠式 Stash/Shelf 与独立 Diff Viewer 工具栏**: Reworked Git Log with filters, toolbar controls, branch and commit context menus, a directory-grouped changed-files tree, and commit details; added docked Stash and Shelf views and upgraded the standalone Diff Viewer toolbar ([Issue #20](https://github.com/nativeidea-dev/nativeidea/issues/20), [PR #48](https://github.com/nativeidea-dev/nativeidea/pull/48)).
  重构 Git Log 视图（筛选器、工具栏、分支/提交右键菜单、目录分组变更树与提交详情），新增停靠式 Stash/Shelf 视图并升级独立 Diff Viewer 工具栏（Issue #20、PR #48）。
- **Editor Gutter Git Indicators, Inline Diff, Blame Chooser & Rebase Preview / 编辑器 Gutter Git 变更标记、行内 Diff、Blame 选择与 Rebase 预览**: Added editor gutter Git change bars, deleted-line triangle markers, Overview Ruler synchronization, inline diff popups, previous/next change navigation, Blame revision selection and Diff view Blame, plus Interactive Rebase preview ([Issue #20](https://github.com/nativeidea-dev/nativeidea/issues/20), [PR #49](https://github.com/nativeidea-dev/nativeidea/pull/49)).
  新增编辑器 Gutter Git 变更色条、删除行三角标记、Overview Ruler 同步、行内 Diff 浮层、上一/下一处变更导航、Blame 版本选择与 Diff 视图 Blame，以及 Interactive Rebase 预览（Issue #20、PR #49）。
- **Dynamic Maven Profile Project Tree Root Icons / Maven Profile 切换动态更新项目树目录根图标**: Dynamically updated Project Tree root icons for `Resources`, `Test Resources`, `Sources`, and `Excluded` directories whenever switching Maven Profiles ([Issue #56](https://github.com/nativeidea-dev/nativeidea/issues/56), [PR #60](https://github.com/nativeidea-dev/nativeidea/pull/60)).
  切换 Maven Profile 时动态更新项目树中 Resources、Test Resources、Sources 与 Excluded 目录的根图标（Issue #56、PR #60）。
- **Plugin Marketplace Streaming Install Progress, Hot-Activation & Restart Prompt / 插件市场流式安装进度、热激活与重启提示**: Added streaming install progress and cancellation in the Plugin Marketplace, background archive unpacking and signature verification, hot-activation for open projects and editor tabs, and a highlighted `Restart IDE` prompt for `PendingRestart` plugins ([Issue #36](https://github.com/nativeidea-dev/nativeidea/issues/36), [PR #42](https://github.com/nativeidea-dev/nativeidea/pull/42)).
  新增插件市场流式安装进度与取消能力、后台解包与签名校验、已打开项目与标签页热激活，以及针对 PendingRestart 状态的高亮 Restart IDE 提示（Issue #36、PR #42）。
- **GitHub Actions Full CI Workflow / GitHub Actions 全量 CI 工作流**: Added the GitHub Actions CI workflow covering pull requests and `main` pushes with full cross-target checks and sharded `-race` test execution ([PR #57](https://github.com/nativeidea-dev/nativeidea/pull/57)).
  新增 GitHub Actions PR 与 `main` 分支云端全量 CI 工作流，覆盖跨平台检查与分片 `-race` 测试门禁（PR #57）。

### Changed / 改进

- **Dedicated Gradle, Maven Load Changes, RunnableMark & Test Runner Icons / 接线专用 Gradle、Maven 变更重载、RunnableMark 与 Test Runner 图标**: Wired dedicated `GradleProject`/`GradleModule` icons, `MavenLoadChanges` (including the Maven tool window reload-changes banner), Project Tree `RunnableMark` badges, and Test Runner status icons ([Issue #51](https://github.com/nativeidea-dev/nativeidea/issues/51), [PR #55](https://github.com/nativeidea-dev/nativeidea/pull/55)).
  接线专用 `GradleProject`/`GradleModule`、`MavenLoadChanges`（含 Maven 工具窗变更重载横幅）、项目树 `RunnableMark` 角标与 Test Runner 状态图标（Issue #51、PR #55）。
- **Java Icon Refresh in LSP Status Bar & New Project Dialog / 更新 LSP 状态栏与新建项目对话框 Java 图标**: Updated the Java icon in the LSP status bar and New Project dialog to the classic red-steam blue-cup high-resolution vector icon ([Issue #54](https://github.com/nativeidea-dev/nativeidea/issues/54), [PR #59](https://github.com/nativeidea-dev/nativeidea/pull/59)).
  将 LSP 状态栏与新建项目对话框中的 Java 图标更新为经典红蒸汽蓝茶杯高清矢量图标（Issue #54、PR #59）。
- **Native Markdown Formulas & Diagrams via `nsgo-rich` / 接入 `nsgo-rich` 恢复原生 Markdown 公式与图表渲染**: Adopted `nsgo-rich` to restore native Markdown math formula and diagram rendering and removed legacy `nsgo-diagram` ([Issue #37](https://github.com/nativeidea-dev/nativeidea/issues/37), [PR #43](https://github.com/nativeidea-dev/nativeidea/pull/43)).
  接入 `nsgo-rich` 恢复原生 Markdown 数学公式与图表渲染，并移除旧版 `nsgo-diagram` 依赖（Issue #37、PR #43）。
- **Unified Console Font Resolution & Dynamic Line Height / 统一控制台字体解析与动态行高**: Unified font resolution across Run, Debug (including REPL), Test, Build, Terminal, and Python Console (aligned with `Tools > Terminal > Font`), with per-project overrides and dynamic line height ([Issue #32](https://github.com/nativeidea-dev/nativeidea/issues/32), [PR #39](https://github.com/nativeidea-dev/nativeidea/pull/39)).
  统一 Run、Debug（含 REPL）、Test、Build、Terminal 与 Python Console 的控制台字体解析（与 Tools > Terminal > Font 对齐），支持项目级覆写与动态行高（Issue #32、PR #39）。
- **Dead Code & Locale Cleanup and NSGo v0.7.0 Reactive Bindings / 死代码与词条清理及 NSGo v0.7.0 响应式绑定升级**: Removed 136 verified dead symbols and 376 dead locale entry pairs and upgraded workbench views to NSGo v0.7.0 reactive bindings ([Issue #46](https://github.com/nativeidea-dev/nativeidea/issues/46), [PR #50](https://github.com/nativeidea-dev/nativeidea/pull/50)).
  清理 136 处死符号与 376 对死词条，并将工作台视图升级至 NSGo v0.7.0 响应式绑定（Issue #46、PR #50）。
- **NSGo v0.7.0 Skill Sync & Apache-2.0 SPDX License Alignment / 同步 NSGo v0.7.0 规范与标准 Apache-2.0 许可证文本**: Synced the official `nsgo@v0.7.0` skill and `AGENTS.md` contributor conventions, and aligned the repository `LICENSE` with the standard Apache-2.0 SPDX text ([PR #40](https://github.com/nativeidea-dev/nativeidea/pull/40), `7acaaf38`).
  同步 `nsgo@v0.7.0` 官方 skill 与 `AGENTS.md` 贡献规范，并将仓库 `LICENSE` 对齐为标准 Apache-2.0 SPDX 文本（PR #40、`7acaaf38`）。

### Fixed / 修复

- **NSGo v0.7.0 Thread Safety, Focus/IME Stability & Main-Thread De-Blocking / 修复 NSGo v0.7.0 线程安全、焦点/IME 稳定性与主线程阻塞**: Fixed NSGo v0.7.0 thread-safety compliance, eliminated focus and IME remount disruptions, enforced Apple Block contracts, and moved blocking operations off the main thread ([Issue #45](https://github.com/nativeidea-dev/nativeidea/issues/45), [PR #47](https://github.com/nativeidea-dev/nativeidea/pull/47)).
  完成 NSGo v0.7.0 全量线程安全合规改造，修复焦点/IME 免重挂载稳定性、Apple Block 契约以及主线程去阻塞问题（Issue #45、PR #47）。
- **Commit Options Alignment & Real Before-Commit Checks / 对齐 Commit 提交选项并落地真实提交前检查**: Aligned the Commit Options popup layout, fields, and English/Chinese localization, and implemented real before-commit checks covering Reformat, Optimize Imports, Cleanup, Ruff fix-only, full Staging Area commits, the Run Tests feedback loop, and Amend author synchronization ([Issue #33](https://github.com/nativeidea-dev/nativeidea/issues/33), [PR #44](https://github.com/nativeidea-dev/nativeidea/pull/44)).
  对齐 Commit 提交选项弹窗布局、字段与中英文本地化，落地真实提交前检查（Reformat、Optimize Imports、Cleanup、Ruff fix-only、Staging Area 全量提交、Run Tests 闭环与 Amend 作者联动）（Issue #33、PR #44）。
- **Tool Window Stripe Settings, Tooltips, Badges & Drag UX / 补齐工具窗边栏设置、提示、角标与拖拽交互**: Completed tool window stripe settings, shortcut tooltips, unified badge counts, scrollable stripe overflow handling, drag-and-drop interactions, and Chinese localization ([Issue #34](https://github.com/nativeidea-dev/nativeidea/issues/34), [PR #41](https://github.com/nativeidea-dev/nativeidea/pull/41)).
  补齐工具窗边栏设置项、快捷键提示、统一角标计数、可滚动边栏、拖拽交互与中文化（Issue #34、PR #41）。
- **Right Main Toolbar Button & Icon Sizing / 恢复顶部主工具栏右侧按钮与图标尺寸**: Restored the 5 right-side main toolbar buttons with 10pt spacing and expected button/icon sizing (`30pt`/`20pt` standard, `26pt`/`16pt` compact) ([Issue #35](https://github.com/nativeidea-dev/nativeidea/issues/35), [PR #38](https://github.com/nativeidea-dev/nativeidea/pull/38)).
  恢复顶部主工具栏右侧 5 枚按钮与图标尺寸及 10pt 间距（常规 30pt/20pt、紧凑 26pt/16pt）（Issue #35、PR #38）。
- **Unified Console Horizontal Scrolling / 统一控制台水平整体滚动**: Unified horizontal scrolling across Run, Debug, Test, and Build consoles to fix misaligned per-line horizontal offsets ([Issue #30](https://github.com/nativeidea-dev/nativeidea/issues/30), [PR #31](https://github.com/nativeidea-dev/nativeidea/pull/31)).
  统一 Run、Debug、Test 与 Build 控制台的水平整体滚动，修复按单行独立横向偏移导致的错位问题（Issue #30、PR #31）。
- **Race Conditions, Decompiled `.class` Nil Dereference & Toolbar Alignment / 修复数据竞态、反编译 `.class` 空指针与工具栏 1pt 对齐缺陷**: Fixed issues uncovered by full `-race` CI runs, including an external tool configuration data race, a nil pointer dereference when handling decompiled `.class` files, a Git conflict refresh race, and a 1pt toolbar alignment defect ([PR #57](https://github.com/nativeidea-dev/nativeidea/pull/57)).
  修复全量 `-race` 暴露的外部工具配置数据竞态、反编译 `.class` 空指针、Git 冲突刷新竞态与工具栏 1pt 对齐缺陷（PR #57）。
- **Git Commit Status Sync, Docked Stash Selection & Shelf Tab Memoization / 修复提交后 Git 状态同步、停靠式 Stash 初始选区与 Shelf 标签页重挂载竞态**: Refreshed and applied post-commit Git status synchronously before clearing commit busy state to prevent false `ErrGitDiffChanged` errors on follow-up commits, initialized and reactively synchronized docked Stash selection so preview and stash actions enable immediately, and added full-field `shelves` equality comparison plus Git/Commit tab visibility memoization to eliminate background-refresh tab bar remount races ([PR #62](https://github.com/nativeidea-dev/nativeidea/pull/62)).
  修复提交后同步刷新并应用 Git 状态避免后续提交误报 `ErrGitDiffChanged`、停靠式 Stash 视图初始选区同步，以及 `shelves` 全字段相等性比较与 Git/Commit 标签页状态记忆化，消除后台刷新导致的标签栏重挂载竞态（PR #62）。

## [0.1.2] - 2026-12-22

### Added / 新增

- **VCS Operations Popup, Multi-File Rollback Dialog & Full Git Menus / VCS 操作弹窗、多文件 Rollback 弹窗与完整 Git 菜单**: Added the numbered-shortcut VCS Operations Popup (`Ctrl+V` / `` Alt+` ``) and `Create Git Repository`, a multi-file Rollback Changes review dialog with checkbox selection, expanded top-level `Git` menu and context `Git` submenus across the project tree, editor, tabs, and Commit tree, and registered high-frequency VCS shortcuts ([Issue #20](https://github.com/nativeidea-dev/nativeidea/issues/20), [PR #26](https://github.com/nativeidea-dev/nativeidea/pull/26)).
  新增带数字快捷键的 VCS Operations Popup（`Ctrl+V` / `` Alt+` ``）与 `Create Git Repository`；新增支持多文件勾选审查的 Rollback Changes 弹窗；补全顶部 `Git` 菜单及项目树、编辑器、标签页与 Commit 树右键 `Git` 子菜单，并补齐高频 VCS 快捷键注册（Issue #20、PR #26）。

### Changed / 改进

- **Diagnostic Wavy Underline Rendering / 诊断波浪线视觉优化**: Refined diagnostic wavy underline stroke width (`0.75pt`) and baseline offset (`1.5pt`) across the editor and diagnostics list, paired with upstream NSGo zigzag polyline enhancements (`nsgo-dev/nsgo#5333`) ([Issue #23](https://github.com/nativeidea-dev/nativeidea/issues/23), [PR #24](https://github.com/nativeidea-dev/nativeidea/pull/24)).
  优化编辑器与诊断列表波浪线线宽（`0.75pt`）与基线偏移（`1.5pt`），配合上游 NSGo 锯齿折线增强（`nsgo-dev/nsgo#5333`）提升可读性（Issue #23、PR #24）。

### Fixed / 修复

- **Commit Message Selection Highlight & Commit/Push UI / 修复 Commit 消息框选区高亮与 Commit/Push 界面对齐**: Fixed invisible text selection highlighting in the Commit message field under dark themes and removed the extra blue focus border at the bottom; aligned the Commit toolbar's 9 left-aligned icons and polished the Push Commits dialog visuals and copy ([Issue #19](https://github.com/nativeidea-dev/nativeidea/issues/19), [PR #21](https://github.com/nativeidea-dev/nativeidea/pull/21)).
  修复暗色主题下 Commit 消息框选区高亮不可见与底部多余蓝色聚焦边框；对齐 Commit 工具栏 9 图标左对齐布局，并优化 Push Commits 弹窗视觉与文案（Issue #19、PR #21）。
- **Java 8, Maven & Spring Boot Compatibility / 全面修复 Java 8 / Maven / Spring Boot 项目兼容性**: Fixed build, launch, discovery, and debugging compatibility for Java 8, Maven, and Spring Boot projects—disabling `@argfile` for JDK <= 8 in favor of `-cp` / Classpath Manifest JAR, automatically resolving target Java versions from `pom.xml`/Gradle to match a same-major JDK, reading `.idea/misc.xml` JDK and default Maven Profile configuration read-only, introducing profile-aware classpath cache keys and resource overrides, raising main-class discovery limits for large projects, wiring Maven Build/Test delegation, and adding Java DAP pre-build preparation and `vmArgs` forwarding ([Issue #22](https://github.com/nativeidea-dev/nativeidea/issues/22), [PR #25](https://github.com/nativeidea-dev/nativeidea/pull/25)).
  全面修复 Java 8 / Maven / Spring Boot 项目构建、启动、发现与调试兼容性：JDK <= 8 禁用 `@argfile` 改用 `-cp` / Classpath Manifest JAR，自动解析 `pom.xml`/Gradle 目标 Java 版本并匹配同大版本 JDK，只读参考 `.idea/misc.xml` JDK 与 Maven Profile 默认配置，引入 Profile 感知 Classpath 缓存键与资源覆写，放宽大项目主类发现上限，接线 Maven Build/Test 委托并补齐 Java DAP 调试预处理与 `vmArgs` 透传（Issue #22、PR #25）。
- **Git Push Shortcut Routing & Multi-Root Repository Sync / 修复 Git Push 快捷键路由与多根仓库同步**: Fixed `Cmd+Shift+K` / `Ctrl+Shift+K` while focused in the editor to dispatch Git Push according to the active keymap instead of deleting a line; fixed editor tab Git status coloring across multi-root repositories and added silent multi-root `Update Project` support ([Issue #20](https://github.com/nativeidea-dev/nativeidea/issues/20), [PR #26](https://github.com/nativeidea-dev/nativeidea/pull/26)).
  修复编辑器聚焦下 `Cmd+Shift+K` / `Ctrl+Shift+K` 按激活 Keymap 正确触发 Git Push 而非删行；修复多根仓库标签页 Git 着色并支持静默多根 Update Project（Issue #20、PR #26）。
- **Commit Validation Border, Push Recovery Refresh & Compact Changelist Layout / 修复 Commit 校验边框、Push 恢复刷新与紧凑布局**: Fixed empty commit message validation border rendering, invalidated stale Push dialog review state after rejected-push rebase recovery, and tightened Commit pane layout sizing so changelist items remain visible in constrained panes ([Issue #27](https://github.com/nativeidea-dev/nativeidea/issues/27), [PR #28](https://github.com/nativeidea-dev/nativeidea/pull/28)).
  修复 Commit 空消息校验错误边框显示、Push 拒绝经 rebase 恢复后的旧审查状态刷新问题，以及紧凑视图下 Commit 变更列表项的布局可见性（Issue #27、PR #28）。

## [0.1.1] - 2026-12-22

### Added / 新增

- **Plugin Host Services (Phase 1 & Phase 2) / 插件宿主服务（Phase 1 与 Phase 2）**: Implemented Phase 1 host services (`workspace.v1`, editor navigation/gutter markers, and language providers) and Phase 2 host services (run output streaming, hover/formatting providers, and file icon overrides) ([PR #6](https://github.com/nativeidea-dev/nativeidea/pull/6), [PR #13](https://github.com/nativeidea-dev/nativeidea/pull/13)).
  实现插件宿主服务 Phase 1（workspace、gutter marker、language provider）与 Phase 2（run output、hover/formatting provider、file icon overrides）（PR #6、PR #13）。
- **Git Branches & Toolbar Branch Widget / Git Branches 弹窗与工具栏分支控件**: Enhanced the Git Branches popup and main toolbar branch widget interactions ([Issue #7](https://github.com/nativeidea-dev/nativeidea/issues/7), [PR #10](https://github.com/nativeidea-dev/nativeidea/pull/10)).
  增强 Git Branches 弹窗与顶部工具栏分支控件体验（Issue #7、PR #10）。

### Changed / 改进

- **Official `NativeVim` Plugin Extraction & Plugin Marketplace / Vim 插件化与插件市场改进**: Extracted built-in Vim emulation into the official `NativeVim` plugin, added custom plugin icon support with disk caching and monogram fallback, and fixed plugin marketplace compatibility ([Issue #1](https://github.com/nativeidea-dev/nativeidea/issues/1), [PR #4](https://github.com/nativeidea-dev/nativeidea/pull/4)).
  将 Vim 模拟能力拆分至官方 `NativeVim` 插件，支持自定义插件图标并修复插件市场兼容性问题（Issue #1、PR #4）。
- **Terminal & Settings Window Alignment / Terminal 与 Settings 设置窗口对齐**: Aligned `Tools > Terminal` and the full Settings window navigation structure and configuration pages ([Issue #2](https://github.com/nativeidea-dev/nativeidea/issues/2), [PR #5](https://github.com/nativeidea-dev/nativeidea/pull/5)).
  对齐 Tools > Terminal 及完整 Settings 设置窗口的树形导航结构与各配置页面（Issue #2、PR #5）。
- **Notifications Tool Window / Notifications 通知工具窗口**: Aligned timeline layout, balloon notification styling, and notification grouping behavior ([Issue #8](https://github.com/nativeidea-dev/nativeidea/issues/8), [PR #9](https://github.com/nativeidea-dev/nativeidea/pull/9)).
  对齐 Notifications 通知工具窗口的时间轴布局、气泡样式与分组行为（Issue #8、PR #9）。
- **Commit Tool Window & Commit/Push Dialogs / Commit 提交工具窗口与 Commit/Push 弹窗**: Aligned Commit tool window layout, toolbar actions, Amend/history bar, badge indicators, and Commit/Push dialogs ([Issue #11](https://github.com/nativeidea-dev/nativeidea/issues/11), [PR #12](https://github.com/nativeidea-dev/nativeidea/pull/12)).
  对齐 Commit 提交工具窗口布局、工具栏、Amend/历史栏、角标以及 Commit/Push 弹窗（Issue #11、PR #12）。
- **Main Toolbar Cleanup & Alignment / 顶部主工具栏清理与对齐**: Removed the standalone Build (hammer) button from the main toolbar, unified right-toolbar icon sizing and spacing, and center-aligned the Settings button with the right-stripe Notifications button (`0c451a6`, `3bf56bf`, `e237459`).
  移除顶部主工具栏独立构建（锤子）图标，统一右侧工具栏图标字号与间距，并将设置图标与右侧通知栏按钮居中对齐（`0c451a6`、`3bf56bf`、`e237459`）。
- **Homebrew Cask Release Style / Homebrew Cask 发布规范**: Updated the release workflow Cask template to use `depends_on macos: :ventura` to match `brew style` with zero offenses.
  将发布工作流中的 Homebrew Cask 模板调整为 `depends_on macos: :ventura`，与 `brew style` 零告警保持一致。

### Fixed / 修复

- **macOS GUI Maven & Java Environment Detection / 修复 macOS GUI 启动 `mvn`/`JAVA_HOME` 识别问题**: Added login-shell environment loading and unified cross-platform Maven/Java resolution so GUI-launched `NativeIDEA.app` properly detects `mvn` and `JAVA_HOME` (`0a4ea4f`, `21b8126`).
  新增登录 Shell 环境加载与统一跨平台解析透传，修复 macOS GUI 启动 `NativeIDEA.app` 时无法识别 `mvn` 与 `JAVA_HOME` 的问题（`0a4ea4f`、`21b8126`）。
- **Workbench Tests & Reactive Cycle Panics / 修复工作台测试与响应式环路 Panic**: Resolved 16 failing `internal/workbench` tests, including 3 NSGo `core: reactive cycle` runtime panics ([Issue #14](https://github.com/nativeidea-dev/nativeidea/issues/14), [PR #15](https://github.com/nativeidea-dev/nativeidea/pull/15)).
  修复 16 项 `internal/workbench` 失败测试，含 3 处 NSGo `core: reactive cycle` 运行期 panic（Issue #14、PR #15）。
- **LSP Status Popup Concurrent Refresh Stabilization / 修复 LSP 状态弹窗并发刷新丢弃点击事件**: Refactored `editor-lsp.popup` with a stable container, keyed `core.Each` rows, per-button `core.Show`, and snapshot/row equality memoization to eliminate dropped `EventPress` clicks caused by concurrent background LSP status refreshes remounting buttons, and added the `TestLSPStatusPopupButtonsSurviveConcurrentStatusRefresh` regression test ([Issue #16](https://github.com/nativeidea-dev/nativeidea/issues/16), [PR #17](https://github.com/nativeidea-dev/nativeidea/pull/17)).
  将 `editor-lsp.popup` 重构为稳定容器 + keyed `core.Each` 行 + per-button `core.Show` + snapshot/row 相等性 memo，根治后台 LSP 状态刷新并发重挂按钮导致点击 `EventPress` 被丢弃的问题，并新增并发回归测试 `TestLSPStatusPopupButtonsSurviveConcurrentStatusRefresh`（Issue #16、PR #17）。

## [0.1.0] - 2026-12-18

### Added / 新增

- Initial public release of NativeIDEA, a native desktop IDE built with Go and NSGo, featuring an in-process Go backend, multi-platform release packaging (macOS, Windows, Linux), and NSGo native auto-updater support.
  NativeIDEA 首个公开版本发布：基于 Go 与 NSGo 构建的原生桌面 IDE，内置进程内 Go 后端，支持 macOS / Windows / Linux 多平台构建分发与 NSGo 原生自动更新。

[0.1.6]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.5...v0.1.6
[0.1.5]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.0
