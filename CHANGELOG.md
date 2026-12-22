# Changelog / 更新日志

All notable changes to NativeIDEA are documented in this file.
本文件记录 NativeIDEA 各版本的主要变更。

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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

[0.1.1]: https://github.com/nativeidea-dev/nativeidea/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.0
