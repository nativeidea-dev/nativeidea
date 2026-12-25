# NativeIDEA

[English](README.md) | **简体中文** · [官方网站](https://nativeidea-dev.github.io/zh/) · [下载发行版（`v0.1.4`）](https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.4)

基于纯 Go 与 [NSGo](https://github.com/nsgo-dev/nsgo) 构建的原生、高速、低内存跨平台桌面 IDE，采用进程内 Go 后端（`CGO_ENABLED=0`）——**无 Electron、无 WebView、无 JVM**。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/nativeidea-islands-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/nativeidea-islands-light.png">
    <img alt="NativeIDEA Islands 原生工作台界面" src="docs/screenshots/nativeidea-islands-dark.png" width="100%">
  </picture>
</p>

<p align="center">
  <em>macOS 原生 Islands 界面 — <a href="docs/screenshots/nativeidea-islands-dark.png">Islands Dark 深色</a> · <a href="docs/screenshots/nativeidea-islands-light.png">Islands Light 浅色</a></em>
</p>

```sh
# 通过 Homebrew Cask 在 macOS 上快速安装
brew install --cask nativeidea-dev/tap/nativeidea
```

> 同时在 [GitHub Releases（`v0.1.4`）](https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.4) 提供 **macOS（`arm64`、`x64`）**、**Windows（`x64`、`arm64`）** 与 **Linux（`x64`、`arm64`）** 全部 6 端预构建安装包与校验文件。

## 核心特性

- **纯原生轻量架构**：单一原生桌面可执行文件 + 进程内 Go 后端，无需 Electron、WebView、JVM 或外部 IDE 服务进程。
- **6 大桌面目标平台**：提供 macOS（`arm64`、`x64`）、Windows（`x64`、`arm64`）与 Linux（`x64`、`arm64`）全平台预构建发行包。
- **Islands 原生工作台界面**：内置 Islands 浅色 / 深色主题、可停靠与保存布局的工具窗口、多栏分屏编辑器、集成终端、Markdown / 图像 / 图表预览，以及完整的英文与简体中文界面（`locales/`）。
- **多语言编辑与调试**：内置 Tree-sitter 语法解析与重构、LSP 与 DAP 适配器（支持 Go、Java / Maven / Gradle、Python、TypeScript / JS / Web、Rust、C/C++、Swift、.NET、PHP、Ruby、Dart、Zig 等 60+ 语言与文件类型）、Code Vision、Inlay Hints 及工具链管理。
- **Git、GitHub 与远程 SSH 开发**：内置 Git 状态 / 差异对比 / 三方合并 / Blame / Worktree、GitHub PR 与 Actions 工作流，以及基于内置 `nativeidea-server` 的远程 SSH 开发。
- **原生插件生态**：通过 NSGo 版本化 `nativeext` v1 C-ABI 进程内加载编译型原生插件，提供 Ed25519 签名验证、信任分级、按需懒加载、只读暂存、首启自动回滚以及静态插件市场支持（含 NativeVim、MybatisX 等官方插件）。

## 实测性能数据（`v0.1.4`，Apple Silicon macOS）

基于公开发布的 **`v0.1.4`** macOS `arm64` 安装包（`NativeIDEA-0.1.4-macos-arm64.zip`），在 **Apple M3 Pro**、**18 GB 统一内存**、**macOS 27.3**（Build `26C62`）环境实测：

| 测试场景 | 冷启动耗时（5 轮中位数） | 空闲内存 `ps RSS`（5 轮中位数） | macOS `footprint` 参考（中位数） |
| --- | ---: | ---: | ---: |
| **空项目 / 欢迎页（Welcome Window）** | **383.7 ms**（`366.4–700.3 ms`） | **190.1 MiB**（`152.9–190.2 MiB`） | **76 MB** |
| **打开大型开源 Go 项目**（`1,204` 个 `.go` 文件 / `532,338` 行 Go 代码，打开 `app.go`） | **390.9 ms**（`381.0–451.8 ms`） | **139.5 MiB**（`137.1–149.9 MiB`） | **153 MB** |

<details>
<summary>测量口径与说明</summary>

- **隔离环境**：每轮测试均启动独立新进程，并使用干净隔离的临时 `HOME` 与 `XDG_CONFIG_HOME` 配置目录（打开 Go 项目场景仅预置临时公开副本的项目信任标记，避免停留在项目信任确认弹窗）。
- **冷启动耗时**：在完成 macOS 首次下载后的一次性签名校验后，统计从拉起 `NativeIDEA.app/Contents/MacOS/NativeIDEA` 进程到 macOS `CGWindowListCopyWindowInfo`（每 `2 ms` 轮询）首次观测到正常层级主窗口（`≥ 400×300`）呈现的墙钟耗时。
- **空闲常驻内存**：主窗口呈现并静默稳定 `8 s` 后，通过 `ps -o rss= -p <pid>` 采集主 `NativeIDEA` 进程 RSS（按 `KiB / 1024` 换算为 `MiB`），并附 `footprint -p <pid>` 物理内存占用作为参考。
- **外部语言服务器说明**：上表统计对象为 NativeIDEA 主 IDE 进程；外部语言服务器（如针对 53.2 万行 Go 仓库运行的 `gopls`）作为独立子进程运行，其内存随项目规模变化。在后台 `gopls` 索引触发系统内存回收时，macOS 会回收主进程只读共享页（使 `ps RSS` 低于欢迎页），而 `footprint` 如实反映了打开大型项目后主进程活跃私有内存增长（`76 MB` → `153 MB`）。

</details>

## 6 端安装包体积（`v0.1.4`）

全部 6 个桌面平台预构建包及 `checksums.txt` 均可在 [GitHub Releases（`v0.1.4`）](https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.4) 直接下载：

| 平台 | 架构 | 安装程序 / 打包格式 | 压缩归档 |
| --- | --- | --- | --- |
| **macOS** | `arm64`（Apple Silicon） | `.dmg` **51.6 MiB**（`54.1 MB`） | `.zip` **61.6 MiB**（`64.6 MB`） |
| **macOS** | `x64`（Intel） | `.dmg` **56.3 MiB**（`59.0 MB`） | `.zip` **65.6 MiB**（`68.8 MB`） |
| **Windows** | `x64` | `-setup.exe` **69.3 MiB**（`72.7 MB`） | `.zip` **63.6 MiB**（`66.7 MB`） |
| **Windows** | `arm64` | `-setup.exe` **63.5 MiB**（`66.6 MB`） | `.zip` **58.0 MiB**（`60.8 MB`） |
| **Linux** | `x64` | `.AppImage` **65.2 MiB**（`68.3 MB`） · `.deb` **63.7 MiB**（`66.8 MB`） | `.tar.gz` **63.2 MiB**（`66.3 MB`） |
| **Linux** | `arm64` | `.AppImage` **61.5 MiB**（`64.4 MB`） · `.deb` **60.1 MiB**（`63.0 MB`） | `.tar.gz` **59.3 MiB**（`62.1 MB`） |

## 当前功能边界与路线图说明

我们在产品文档中坚持如实区分已交付能力与规划中能力（详见 [PRODUCT.md](PRODUCT.md) 与 [ROADMAP.md](ROADMAP.md)）：

- **Database 工具窗口**：规划中 — 正作为官方第一方原生插件推进开发。
- **内置 AI Agents 工作台**：暂缓 — **设置 › Agents › IDE MCP Server** 配置界面已实现，内置 Agents 运行时暂缓并独立跟踪。

## 项目结构

| 目录 / 文件 | 职责 |
| --- | --- |
| `app.go` | 桌面可执行程序入口 |
| `internal/workbench`、`internal/docking`、`internal/icons` | 窗口与停靠区组合、项目与编辑器状态、命令分发、设置及原生功能视图 |
| `internal/workspace` | 本地项目服务、构建/运行配置、Git/GitHub、远程 SSH 服务与文件系统操作 |
| `internal/syntax`、`internal/filetypes`、`internal/spelling` | Tree-sitter 语法、文件类型识别、重构与拼写检查 |
| `internal/lsp`、`internal/dap`、`internal/gols`、`internal/godebug` | 语言服务器协议（LSP）与调试适配器协议（DAP）集成 |
| `internal/plugins` | `nativeext` v1 插件管理器、Ed25519 信任校验、安全解包暂存、生命周期与插件市场客户端 |
| `internal/toolchain`、`internal/updates` | 工具链检测/安装与支持镜像加速、SHA-256 校验的应用更新 |
| `cmd/nativeidea-server` | 远程 SSH 开发服务端 |
| `locales` | 英文（`en.yaml`）与简体中文（`zh-Hans.yaml`）多语言目录 |

## 生态仓库

- **[nativeidea-dev.github.io](https://nativeidea-dev.github.io/zh/)** — 官方静态落地页与全平台下载入口
- **[nativeidea-dev/nativeidea](https://github.com/nativeidea-dev/nativeidea)** — NativeIDEA 桌面 IDE 主仓库（本仓库）
- **[nativeidea-dev/homebrew-tap](https://github.com/nativeidea-dev/homebrew-tap)** — macOS 官方 Homebrew Cask 仓库
- **[nativeidea-dev/nativeidea-plugin-sdk](https://github.com/nativeidea-dev/nativeidea-plugin-sdk)** — 官方 Go 插件 SDK、版本化宿主服务协议、Ed25519 签名打包 CLI 与 `nsgo_nativeext.h` C-ABI 契约
- **[nativeidea-dev/nativeidea-official-plugins](https://github.com/nativeidea-dev/nativeidea-official-plugins)** — 官方第一方插件仓库（含 NativeVim、MybatisX 等）
- **[nativeidea-dev/nativeidea-plugins](https://github.com/nativeidea-dev/nativeidea-plugins)** — 社区插件市场静态注册表（`index.json`）

## 安装与自动更新

### macOS（Homebrew）

```sh
brew install --cask nativeidea-dev/tap/nativeidea
```

### GitHub Releases 直接下载

可在 [GitHub Releases](https://github.com/nativeidea-dev/nativeidea/releases) 获取 macOS（`arm64`、`x64`）、Windows（`x64`、`arm64`）与 Linux（`x64`、`arm64`）的预构建安装包及 `checksums.txt` 校验文件。

### 内置自动更新

直接发行版内置基于 NSGo 原生更新器的端到端自动更新（ML-DSA-65 + Ed25519 混合签名 `nsgo-update.yaml` 清单 + SHA-256 安装包校验 + 原子替换重启），并完整遵循应用内配置的 HTTP 代理与下载镜像：

- **手动检查**：**NativeIDEA › 检查更新…**（或 **帮助 › 检查更新…**）
- **更新设置**：**设置 › 外观与行为 › 系统设置 › 更新**（配置启动自动检查、更新通道，一键 **更新并重启**）

## 构建与测试

需要 **Go 1.27.4** 或更高版本。

```sh
# 启动桌面开发模式
go tool nsgo dev

# 静态检查并运行单元测试
go vet ./...
go test ./...

# 交叉检查全部 6 个桌面构建目标
go tool nsgo check -jobs 1 -target macos_arm64,macos_x64,windows_x64,windows_arm64,linux_x64,linux_arm64
```

## 文档

- [产品说明（Product Overview）](PRODUCT.md)
- [设计规范（Design Conventions）](DESIGN.md)
- [安全策略（Security Policy）](SECURITY.md)
- [贡献者指南（Contributor Guide）](AGENTS.md)
- [插件 SDK 指南（Plugin SDK Guide）](docs/plugin-sdk.md)

## 许可证

Apache License 2.0 — 详见 [LICENSE](LICENSE)。
