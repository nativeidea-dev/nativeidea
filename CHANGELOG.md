# Changelog / 更新日志

All notable changes to NativeIDEA are documented in this file.
本文件记录 NativeIDEA 各版本的主要变更。

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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

[0.1.2]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.0
