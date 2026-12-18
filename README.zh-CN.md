# NativeIDEA

[English](README.md) | **简体中文**

基于 Go 与 [NSGo](https://github.com/nsgo-dev/nsgo) 构建的原生、高速、跨平台桌面 IDE，采用进程内 Go 后端（`CGO_ENABLED=0`）。

## 核心特性

- **纯原生轻量架构**：单一原生桌面可执行文件 + 进程内 Go 后端，无需 Electron、JVM 或外部 IDE 服务进程。
- **6 大桌面目标平台**：支持 macOS（`arm64`、`x64`）、Windows（`x64`、`arm64`）与 Linux（`x64`、`arm64`）。
- **Islands 原生工作台界面**：内置 Islands 浅色 / 深色主题、可停靠与保存布局的工具窗口、多栏分屏编辑器、集成终端、Markdown / 图像 / 图表预览，以及完整的英文与简体中文界面（`locales/`）。
- **多语言编辑与调试**：内置 Tree-sitter 语法解析与重构、LSP 与 DAP 适配器（支持 Go、Java / Maven / Gradle、Python、TypeScript / JS / Web、Rust、C/C++、Swift、.NET、PHP、Ruby、Dart、Zig 等）及工具链管理。
- **Git、GitHub 与远程 SSH 开发**：内置 Git 状态 / 差异对比 / 三方合并 / Blame / Worktree、GitHub PR 与 Actions 工作流，以及基于内置 `nativeidea-server` 的远程 SSH 开发。
- **原生插件生态**：通过 NSGo 版本化 `nativeext` v1 C-ABI 进程内加载编译型原生插件，提供 Ed25519 签名验证、信任分级、按需懒加载、只读暂存、首启自动回滚以及静态插件市场支持。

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

- **[nativeidea-dev/nativeidea](https://github.com/nativeidea-dev/nativeidea)** — NativeIDEA 桌面 IDE 主仓库（本仓库）
- **[nativeidea-dev/homebrew-tap](https://github.com/nativeidea-dev/homebrew-tap)** — macOS 官方 Homebrew Cask 仓库
- **[nativeidea-dev/nativeidea-plugin-sdk](https://github.com/nativeidea-dev/nativeidea-plugin-sdk)** — 官方 Go 插件 SDK、版本化宿主服务协议、Ed25519 签名打包 CLI 与 `nsgo_nativeext.h` C-ABI 契约
- **[nativeidea-dev/nativeidea-official-plugins](https://github.com/nativeidea-dev/nativeidea-official-plugins)** — 官方第一方插件仓库（含 NativeVim 等）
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
