# NativeIDEA

A native, fast, cross-platform desktop IDE built in Go with [NSGo](https://github.com/nsgo-dev/nsgo) and an in-process Go backend (`CGO_ENABLED=0`).

## Architecture

- **Native Desktop Workbench (`internal/workbench`, `internal/docking`, `internal/icons`)**: Islands Light & Dark themes, dockable tool windows, split editors, integrated terminal, multi-language LSP/DAP integration, Git/GitHub workflows, remote SSH development (`cmd/nativeidea-server`), and bilingual UI (`locales/en.yaml`, `locales/zh-Hans.yaml`).
- **In-Process Go Services (`internal/workspace`, `internal/syntax`, `internal/lsp`, `internal/dap`, `internal/gols`, `internal/godebug`, `internal/toolchain`, `internal/updates`)**: Tree-sitter syntax & refactoring, language-server & debugger adapters, toolchain management, and mirror-aware verified updates.
- **Native Plugin Runtime (`internal/plugins`)**: Loads compiled native plugins over NSGo's versioned `nativeext` v1 C-ABI with Ed25519 signature verification, trust tiers, lazy activation, read-only staging, automatic rollback, and static marketplace integration.

## Ecosystem Repositories

- **[nativeidea-dev/nativeidea](https://github.com/nativeidea-dev/nativeidea)** — Main NativeIDEA desktop IDE host (this repository)
- **[nativeidea-dev/nativeidea-plugin-sdk](https://github.com/nativeidea-dev/nativeidea-plugin-sdk)** — Official Go Plugin SDK, versioned host-service protocol, Ed25519 signing CLI, and `nsgo_nativeext.h` C-ABI contract
- **[nativeidea-dev/nativeidea-official-plugins](https://github.com/nativeidea-dev/nativeidea-official-plugins)** — Official first-party plugins (including NativeVim)
- **[nativeidea-dev/nativeidea-plugins](https://github.com/nativeidea-dev/nativeidea-plugins)** — Community Plugin Marketplace Registry (`index.json`)

## Building & Testing

Requires Go 1.27.4 or newer.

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
