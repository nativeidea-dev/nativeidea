# NativeIDEA

**English** | [简体中文](README.zh-CN.md)

A native, fast, cross-platform desktop IDE built in Go with [NSGo](https://github.com/nsgo-dev/nsgo) and an in-process Go backend (`CGO_ENABLED=0`).

## Highlights

- **Truly Native & Lightweight**: Single native desktop executable with an in-process Go backend — no Electron, no JVM, and no external IDE server required.
- **6 Desktop Targets**: macOS (`arm64`, `x64`), Windows (`x64`, `arm64`), and Linux (`x64`, `arm64`).
- **Islands Workbench UI**: Islands Light & Dark themes, dockable tool windows with saved layouts, split editors, integrated terminal, Markdown/image/diagram viewers, and full English & Simplified Chinese UI (`locales/`).
- **Multi-Language Editing & Debugging**: Bundled Tree-sitter grammars, LSP & DAP adapters (Go, Java/Maven/Gradle, Python, TypeScript/JS/Web, Rust, C/C++, Swift, .NET, PHP, Ruby, Dart, Zig, and more), refactoring, and toolchain management.
- **Git, GitHub & Remote SSH**: Integrated Git status/diff/three-way merge/blame/worktrees, GitHub PR/Actions workflows, and remote SSH development via embedded `nativeidea-server`.
- **Native Plugin Ecosystem**: Loads compiled native plugins in-process over NSGo's versioned `nativeext` v1 C-ABI with Ed25519 signature verification, trust tiers, lazy activation, read-only staging, automatic rollback, and static marketplace integration.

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

- **[nativeidea-dev/nativeidea](https://github.com/nativeidea-dev/nativeidea)** — Main NativeIDEA desktop IDE host (this repository)
- **[nativeidea-dev/nativeidea-plugin-sdk](https://github.com/nativeidea-dev/nativeidea-plugin-sdk)** — Official Go Plugin SDK, versioned host-service protocol, Ed25519 signing CLI, and `nsgo_nativeext.h` C-ABI contract
- **[nativeidea-dev/nativeidea-official-plugins](https://github.com/nativeidea-dev/nativeidea-official-plugins)** — Official first-party plugins (including NativeVim)
- **[nativeidea-dev/nativeidea-plugins](https://github.com/nativeidea-dev/nativeidea-plugins)** — Community Plugin Marketplace Registry (`index.json`)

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
