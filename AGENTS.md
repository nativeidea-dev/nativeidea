# NativeIDEA contributor guide

NativeIDEA is an NSGo desktop workbench with an in-process Go backend. The integrated Agents workbench and Database are deferred. Settings › Agents › IDE MCP Server is implemented, and its server runtime is tracked separately. Implement project services in Go with no external IDE server dependencies.

## Working tree

| Location | Responsibility |
| --- | --- |
| `app.go` | Desktop executable entry point. |
| `internal/workbench` | Window and dock composition, project and editor state, command dispatch, native feature views and workbench interaction tests. |
| `internal/docking` | Project tool-window slots, placement, ordering, visibility and layout snapshots. |
| `internal/filetypes` | The language catalog, filename and hashbang rules, per-file overrides and ignored-path matching. |
| `internal/spelling` | English and programming dictionaries, word segmentation, spelling checks, suggestions and explicit custom-dictionary saves. |
| `internal/syntax` | Bundled Tree-sitter grammars, syntax-based spelling regions and conservative in-file local rename plans using UTF-8 byte offsets. |
| `internal/markdown` | Parsed preview documents, source positions, link resolution, footnote indexing and search. |
| `internal/merge` | Three-way text merge, conflict markers and draft history. |
| `internal/viewer` | Image decoding and diagram export. |
| `internal/icons` | Release glyphs, file icon selection and NSGo rendering. |
| `internal/workspace` | Local project data and filesystem operations. This package uses Go types and can run independently of the UI. |
| `internal/gols` and `internal/godebug` | LSP and DAP adapters for Go tools. |
| `resources` | Bundled typefaces and third-party notices. |
| `locales` | English and Simplified Chinese messages with generated Go accessors. Edit the YAML catalogs and run `go tool nsgo i18n .` from the repository root. |
| `nsgo.yaml` and `go.mod` | Desktop targets, bundle identity and the shared NSGo runtime/tool version. |
| `.agents/skills/nsgo` | Version-pinned official NSGo skill and reference docs synced 1:1 from `$(go list -m -f '{{.Dir}}' github.com/nsgo-dev/nsgo)/skills/nsgo`. |
| `docs/research/probe` | Independent research module. Its own `go.mod` pins the versions used for the measurements in the research report. Root `go test ./...` covers the application module. |

The product document distinguishes working features from release goals. The design document defines interaction and visual conventions. Consult the security policy when a change introduces file writes, tool launches or a new trust boundary. [Product](PRODUCT.md) · [Design](DESIGN.md) · [Security](SECURITY.md)

## Build and verification

Run these from the repository root with Go 1.27.4 or newer. `go tool nsgo` resolves the version pinned in the root module.

```sh
go tool nsgo dev
go test ./...
go vet ./...
go tool nsgo test -target macos -run '^(TestWorkbenchStarts|TestCancelNativeFolderPanel|TestEditSaveReopen|TestIslandsWindow|TestToolWindowStripeAndLayout|TestToolWindowViewModes|TestSavedToolWindowLayouts)$' ./internal/workbench
```

The target tests open real macOS windows, cancel the system folder picker and exercise composition, save and reopen on a temporary project. They cover tool-window visibility, placement, view modes, saved layouts and editor focus. The headless folder test substitutes a picker result and calls the Go directory reader. On a host configured with the RTK shell policy in `~/.codex/RTK.md`, use commands such as `rtk proxy go test ./...`.

Only clear the Go build cache with `go clean -cache` when the directory reported by `go env GOCACHE` exceeds 20 GB. On hosts using RTK, run `rtk proxy go clean -cache`.

## Implementation conventions

- Write the product, design, security and contributor guides and project skill instructions in English. User-facing interface strings have separate English and Simplified Chinese catalogs.
- Consult `.agents/skills/nsgo/` as needed when writing or reviewing NSGo code, `nsgo.yaml`, `locales/` catalogs or `nsgotest` tests. Whenever upgrading `github.com/nsgo-dev/nsgo` in `go.mod`, resync `.agents/skills/nsgo/` from `$(go list -m -f '{{.Dir}}' github.com/nsgo-dev/nsgo)/skills/nsgo` so it stays 1:1 with the pinned module version.
- Keep file and process work off the NSGo engine goroutine. Return UI changes through `Scope.Post`, and discard results superseded by a newer project or document request.
- Connect a user action's button, menu and shortcut to one implementation. Keep UI text and accessibility names in the two catalogs. Use theme roles in reactive styles.
- When implementing editing, distinguish Go byte offsets from NSGo's zero-based lines and UTF-16 columns. Negotiate the LSP position encoding and convert DAP coordinates at the adapter. Compare document versions before applying asynchronous results or multi-file edits.
- Give each external tool session a project owner, a cancellation path and an exit handler. Pass arguments and the working directory explicitly. Keep the project opening operation limited to reading.
- Use an isolated fixture for tests that write files. The research Delve test uses the DAP library directly. Pointing the Delve CLI's `XDG_CONFIG_HOME` at a temporary directory can migrate a user's existing configuration.

## Project skills

- **nsgo** covers version-pinned NSGo APIs, `nsgo.yaml`, `locales/` catalogs, `nsgotest` tests and shipping workflows, synced 1:1 from the pinned `github.com/nsgo-dev/nsgo` module. [Instructions](.agents/skills/nsgo/SKILL.md)
- **issue-fix** traces a reported desktop or workspace defect through its real entry point, fixes it and checks the affected cases. [Instructions](.agents/skills/issue-fix/SKILL.md)
- **verify** exercises the application or its closest test host and records which parts ran in a native window. [Instructions](.agents/skills/verify/SKILL.md)
- **eval** measures a specific editing or Go language-service scenario using the relevant module and comparable runs. [Instructions](.agents/skills/eval/SKILL.md)

Keep the full contributor guide in both `AGENTS.md` and `CLAUDE.md`. Update both copies when the workflow changes. Canonical skill files live under `.agents/skills`.
