# NativeIDEA Native Plugin SDK (`github.com/nativeidea-dev/nativeidea-plugin-sdk`)

NativeIDEA loads compiled native desktop extensions in-process over NSGo's versioned **`nativeext` v1 C-ABI** (`nsgo_nativeext_entry_v1`), keeping the NativeIDEA host strictly `CGO_ENABLED=0` and rendering all contributed UI natively with NSGo Islands Light/Dark primitives.

Go (`-buildmode=c-shared`) is the recommended language for authoring NativeIDEA plugins, though any language that exports the C ABI (`nsgo_nativeext.h`) — such as C, C++, Rust, Zig, or Swift `@_cdecl` — is equally supported.

## 1. Dual-Manifest `.niplugin` Package Format

A `.niplugin` file is a standard ZIP archive containing:

- **`nativeidea-plugin.yaml`** (required): IDE metadata, activation events, permissions, and static contributions used before the native library is opened (`dlopen` is deferred until an activation event fires).
- **`nativeext.yaml`** (required for native code plugins; omitted for pure theme/icon asset packs): Strictly validated by `nativeext.ParseManifest` (`KnownFields(true)`). Never mix NativeIDEA fields into `nativeext.yaml`.
- **`SIGNATURE.json`** (required for `Official` and `VerifiedCommunity` packages): Ed25519 signature over canonical plugin ID, version, target, and SHA-256 digests of every file in the package.
- Compiled desktop library under `lib/` (e.g., `lib/libmyplugin.dylib`, `.so`, `.dll`) and/or theme/icon assets.

### Example `nativeidea-plugin.yaml`

```yaml
schema_version: 1
id: acme.hello
name: "Hello Plugin"
publisher: acme
version: "1.0.0"
min_ide_version: "0.1.0"
description: "Adds a greeting command and inspector panel."
category: "Tools"
repository: "https://github.com/acme/nativeidea-hello"
permissions:
  - host_service
  - log
activation_events:
  - onCommand:acme.hello.run
  - onView:acme.hello.panel
contributes:
  actions:
    - id: acme.hello.run
      title: "Run Hello"
      menu: Tools
      shortcut: "ctrl+alt+shift+h"
  tool_windows:
    - id: acme.hello.panel
      title: "Hello"
      slot: right_top
```

### Example `nativeext.yaml`

```yaml
schema_version: 1
id: acme.hello
name: "Hello Plugin"
version: "1.0.0"
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
  optional:
    - log
targets:
  macos_arm64:
    path: lib/libhello.dylib
    format: dylib
    sha256: "<64-char-lowercase-hex>"
```

> **Resident Unload Policy:** Go `-buildmode=c-shared` libraries embed a Go runtime and **must** declare `unload_policy: resident` and omit `NSGO_NATIVEEXT_FLAG_SAFE_UNLOAD`. Disabling a plugin calls `Deactivate()` and immediately detaches all host-bound contributions; upgrading or removing a resident plugin stages the change cleanly and prompts the user to restart NativeIDEA.

## 2. Versioned Host Services (`github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi`)

All host services run on the NSGo engine goroutine (`ServiceOptions{ThreadSafe: false}`) using JSON payloads and opaque `nativeext.Handle` ownership (`BindHandle`), so disabling or closing a plugin automatically detaches every contribution:

| Service | Methods | Description |
| --- | --- | --- |
| `nativeidea.actions.v1` | `register` | Registers a command in Find Action, menus, and Keymap backed by a native callback. |
| `nativeidea.views.v1` | `registerToolWindow`, `updateToolWindow`, `showToolWindow`, `setStatusBarItem` | Mounts declarative native NSGo UI (`column`, `row`, `heading`, `text`, `list`, `tree`, `button`, `kv`, `badge`, `divider`) rendered with Islands tokens and interactive click/select callbacks. |
| `nativeidea.themes.v1` | `registerUITheme`, `registerFileIconTheme` | Contributes runtime UI themes and file icon themes to Settings › Appearance with automatic fallback on disable/remove. |
| `nativeidea.settings.v1` | `registerPage`, `get`, `set` | Mounts a declarative schema settings page under Settings › Plugins and persists scoped plugin preferences. |
| `nativeidea.notifications.v1` | `showBalloon` | Displays a bottom-right notification balloon with optional action button. |

Use `pluginapi.NewClient(caller)` for typed Go calls and `pluginapi.RenderGoCSharedSource(spec)` to scaffold a working `go build -buildmode=c-shared` entry point exporting `nsgo_nativeext_entry_v1`.

## 3. Building & Local Development Loop

1. Export `nsgo_nativeext.h` (available from [`nativeidea-dev/nativeidea-plugin-sdk`](https://github.com/nativeidea-dev/nativeidea-plugin-sdk) via `pluginapi.CHeader()` or `nativeidea-plugin header`) into your plugin directory.
2. Compile the shared library for your host target:
   ```sh
   CGO_ENABLED=1 go build -buildmode=c-shared -o lib/libhello.dylib .
   ```
3. Compute the SHA-256 digest and record it in `nativeext.yaml`.
4. Open **Settings › Plugins**, enable **Allow unverified local plugins** if unsigned, and click **Link Local Plugin…** to link your plugin directory directly without repacking.

## 4. Ed25519 Signing

Generate an Ed25519 key pair once per publisher namespace (`<publisher>.*`) and sign every target build directory before zipping into `.niplugin`:

```go
sig, err := pluginapi.SignDirectory(stageDir, "acme.hello", "1.0.0", "macos_arm64", "acme-2026", privKey, true)
```

`SIGNATURE.json` binds `plugin_id`, `version`, `target`, and sorted SHA-256 digests of every file in the package.

## 5. Publishing to the Community Registry

NativeIDEA's community marketplace uses a static GitHub-hosted `index.json` protocol in [`nativeidea-dev/nativeidea-plugins`](https://github.com/nativeidea-dev/nativeidea-plugins):

1. **Register your publisher namespace** by opening a PR adding your `<publisher>` key under `publishers` in `index.json` with your Ed25519 public key(s). Only packages signed by a registered key for `<publisher>` receive the **Verified** badge for `<publisher>.*` IDs.
2. **Publish target `.niplugin` releases** (e.g., `macos_arm64`, `macos_x64`, `windows_x64`, `linux_x64`, or `universal` for pure theme/icon packs) to GitHub Releases.
3. **Add your version entry** under `plugins` in `index.json` with per-target `url`, `sha256`, and `signature`. NativeIDEA downloads only the artifact matching `nativeext.CurrentTarget()` (or `universal`), automatically honoring **Tools › Download Mirrors** for GitHub URLs.
