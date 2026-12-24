# NativeIDEA

**English** | [简体中文](README.zh-CN.md) · [Website](https://nativeidea-dev.github.io/) · [Releases (`v0.1.4`)](https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.4)

A fast, low-memory, cross-platform native desktop IDE built in pure Go with [NSGo](https://github.com/nsgo-dev/nsgo) and an in-process Go backend (`CGO_ENABLED=0`) — **no Electron, no WebView, and no JVM**.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/nativeidea-islands-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/nativeidea-islands-light.png">
    <img alt="NativeIDEA Islands workbench UI" src="docs/screenshots/nativeidea-islands-dark.png" width="100%">
  </picture>
</p>

<p align="center">
  <em>Native Islands UI on macOS — <a href="docs/screenshots/nativeidea-islands-dark.png">Islands Dark</a> · <a href="docs/screenshots/nativeidea-islands-light.png">Islands Light</a></em>
</p>

```sh
# Install on macOS via Homebrew Cask
brew install --cask nativeidea-dev/tap/nativeidea
```

> Also available as prebuilt installers and archives for **macOS (`arm64`, `x64`)**, **Windows (`x64`, `arm64`)**, and **Linux (`x64`, `arm64`)** on [GitHub Releases (`v0.1.4`)](https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.4).

## Highlights

- **Truly Native & Lightweight**: Single native desktop executable with an in-process Go backend — no Electron, no WebView, no JVM, and no external IDE server required.
- **6 Desktop Targets**: Prebuilt releases for macOS (`arm64`, `x64`), Windows (`x64`, `arm64`), and Linux (`x64`, `arm64`).
- **Islands Workbench UI**: Islands Light & Dark themes, dockable tool windows with saved layouts, split editors, integrated terminal, Markdown/image/diagram viewers, and full English & Simplified Chinese UI (`locales/`).
- **Multi-Language Editing & Debugging**: Bundled Tree-sitter grammars, LSP & DAP adapters (Go, Java/Maven/Gradle, Python, TypeScript/JS/Web, Rust, C/C++, Swift, .NET, PHP, Ruby, Dart, Zig, and 60+ file types), Code Vision, inlay hints, refactoring, and toolchain management.
- **Git, GitHub & Remote SSH**: Integrated Git status/diff/three-way merge/blame/worktrees, GitHub PR/Actions workflows, and remote SSH development via embedded `nativeidea-server`.
- **Native Plugin Ecosystem**: Loads compiled native plugins in-process over NSGo's versioned `nativeext` v1 C-ABI with Ed25519 signature verification, trust tiers, lazy activation, read-only staging, automatic rollback, and static marketplace integration (including official plugins such as NativeVim and MybatisX).

## Measured Performance (`v0.1.4`, Apple Silicon macOS)

Measured on the published **`v0.1.4`** macOS `arm64` release bundle (`NativeIDEA-0.1.4-macos-arm64.zip`) on **Apple M3 Pro**, **18 GB unified memory**, **macOS 27.3** (Build `26C62`).

| Scenario | Cold Startup (Median, 5 runs) | Idle Memory `ps RSS` (Median, 5 runs) | macOS `footprint` Ref. (Median) |
| --- | ---: | ---: | ---: |
| **Welcome / Empty Window** | **383.7 ms** (`366.4–700.3 ms`) | **190.1 MiB** (`152.9–190.2 MiB`) | **76 MB** |
| **Open Go Project** (`1,204` `.go` files / `532,338` Go LOC, `app.go` open) | **390.9 ms** (`381.0–451.8 ms`) | **139.5 MiB** (`137.1–149.9 MiB`) | **153 MB** |

<details>
<summary>Measurement methodology &amp; notes</summary>

- **Isolation**: Every round launches a fresh OS process with an isolated temporary `HOME` and `XDG_CONFIG_HOME` directory (the Go project scenario pre-seeds only `projectTrust` for the temporary public Go checkout so startup is not paused on the trust confirmation dialog).
- **Cold startup**: Wall-clock time from process spawn (`NativeIDEA.app/Contents/MacOS/NativeIDEA`) until macOS `CGWindowListCopyWindowInfo` (polled every `2 ms`) reports the first on-screen normal-layer window (`≥ 400×300`), after one-time macOS post-download code-signature verification.
- **Idle memory**: Sampled after `8 s` of idle settle via `ps -o rss= -p <pid>` (reported in `MiB` = `KiB / 1024`) for the main `NativeIDEA` IDE process, alongside `footprint -p <pid>` physical footprint reference.
- **External language servers**: Figures above measure the NativeIDEA IDE host process itself. External language servers (such as `gopls` for the 532k-LOC Go workspace) run in separate OS child processes and scale with workspace size; under memory pressure from background `gopls` indexing, macOS reclaims clean read-only pages from the IDE's resident set while `footprint` reflects live private IDE memory (`76 MB` → `153 MB`).

</details>

## Release Package Sizes (`v0.1.4`)

All 6 desktop targets ship with `checksums.txt` on [GitHub Releases (`v0.1.4`)](https://github.com/nativeidea-dev/nativeidea/releases/tag/v0.1.4):

| Platform | Architecture | Installer / Bundle | Archive |
| --- | --- | --- | --- |
| **macOS** | `arm64` (Apple Silicon) | `.dmg` **51.6 MiB** (`54.1 MB`) | `.zip` **61.6 MiB** (`64.6 MB`) |
| **macOS** | `x64` (Intel) | `.dmg` **56.3 MiB** (`59.0 MB`) | `.zip` **65.6 MiB** (`68.8 MB`) |
| **Windows** | `x64` | `-setup.exe` **69.3 MiB** (`72.7 MB`) | `.zip` **63.6 MiB** (`66.7 MB`) |
| **Windows** | `arm64` | `-setup.exe` **63.5 MiB** (`66.6 MB`) | `.zip` **58.0 MiB** (`60.8 MB`) |
| **Linux** | `x64` | `.AppImage` **65.2 MiB** (`68.3 MB`) · `.deb` **63.7 MiB** (`66.8 MB`) | `.tar.gz` **63.2 MiB** (`66.3 MB`) |
| **Linux** | `arm64` | `.AppImage` **61.5 MiB** (`64.4 MB`) · `.deb` **60.1 MiB** (`63.0 MB`) | `.tar.gz` **59.3 MiB** (`62.1 MB`) |

## Current Scope & Roadmap Boundaries

NativeIDEA aims to be transparent about what ships today versus what is planned or deferred (see [PRODUCT.md](PRODUCT.md) and [ROADMAP.md](ROADMAP.md)):

- **Database tool window**: Planned — currently under active development as an official first-party native plugin.
- **Integrated AI Agents workbench**: Deferred — **Settings › Agents › IDE MCP Server** configuration UI is present, while the integrated Agents runtime is deferred and tracked separately.

## Architecture

| Location | Responsibility |
| --- | --- |
| `app.go` | Desktop executable entry point |
| `internal/workbench`, `internal/docking`, `internal/icons` | Window & dock composition, project/editor state, command dispatch, settings, and native feature views |
| `internal/workspace` | Local project services, build/run targets, Git/GitHub, SSH remote server, and filesystem operations |
| `internal/syntax`, `internal/filetypes`, `internal/spelling` | Tree-sitter grammars, language detection, refactoring, and spell checking |
| `internal/lsp`, `internal/dap`, `internal/gols`, `internal/godebug` | Language Server Protocol (LSP) and Debug Adapter Protocol (DAP) integrations |
| `internal/plugins` | `nativeext` v1 plugin manager, Ed25519 trust verification, staging, lifecycle, and marketplace client |
| `internal/toolchain`, `internal/updates` | Toolchain discovery/installation and mirror-aware SHA-256 verified updates |
| `cmd/nativeidea-server` | Remote SSH development server |
| `locales` | English (`en.yaml`) and Simplified Chinese (`zh-Hans.yaml`) UI catalogs |

## Ecosystem Repositories

- **[nativeidea-dev.github.io](https://nativeidea-dev.github.io/)** — Product landing page & direct downloads
- **[nativeidea-dev/nativeidea](https://github.com/nativeidea-dev/nativeidea)** — Main NativeIDEA desktop IDE host (this repository)
- **[nativeidea-dev/homebrew-tap](https://github.com/nativeidea-dev/homebrew-tap)** — Official Homebrew Cask tap for macOS
- **[nativeidea-dev/nativeidea-plugin-sdk](https://github.com/nativeidea-dev/nativeidea-plugin-sdk)** — Official Go Plugin SDK, versioned host-service protocol, Ed25519 signing CLI, and `nsgo_nativeext.h` C-ABI contract
- **[nativeidea-dev/nativeidea-official-plugins](https://github.com/nativeidea-dev/nativeidea-official-plugins)** — Official first-party plugins (including NativeVim and MybatisX)
- **[nativeidea-dev/nativeidea-plugins](https://github.com/nativeidea-dev/nativeidea-plugins)** — Community Plugin Marketplace Registry (`index.json`)

## Installation & Auto-Update

### macOS (Homebrew)

```sh
brew install --cask nativeidea-dev/tap/nativeidea
```

### GitHub Releases

Download prebuilt packages for macOS (`arm64`, `x64`), Windows (`x64`, `arm64`), and Linux (`x64`, `arm64`) along with `checksums.txt` from [GitHub Releases](https://github.com/nativeidea-dev/nativeidea/releases).

### Built-In Auto-Update

Direct builds include cryptographically signed automatic updates powered by NSGo's native updater (`nsgo-update.yaml` signed with ML-DSA-65 + Ed25519 and SHA-256 package verification), respecting your configured HTTP Proxy and Download Mirrors:

- **Manual check**: **NativeIDEA › Check for Updates…** (or **Help › Check for Updates…**)
- **Settings**: **Settings › Appearance & Behavior › System Settings › Updates** (configure automatic startup checks, release channel, and click **Update & Restart**)

## Building & Testing

Requires **Go 1.27.4** or newer.

```sh
# Run in desktop development mode
go tool nsgo dev

# Vet and run unit tests
go vet ./...
go test ./...

# Cross-check all 6 desktop targets
go tool nsgo check -jobs 1 -target macos_arm64,macos_x64,windows_x64,windows_arm64,linux_x64,linux_arm64
```

## Documentation

- [Product Overview](PRODUCT.md)
- [Design Conventions](DESIGN.md)
- [Security Policy](SECURITY.md)
- [Contributor Guide](AGENTS.md)
- [Plugin SDK Guide](docs/plugin-sdk.md)

## License

Apache License 2.0 — see [LICENSE](LICENSE).
