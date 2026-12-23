# Platform pitfalls

What goes wrong when code written on a desktop first runs on a phone, and how to keep each target honest.

## Build tags

Go's `ios` target also satisfies the `darwin` build tag, and `android` satisfies `linux`. A file named `_darwin.go` or guarded by `//go:build darwin` builds into the iPhone app, and one for `linux` into the Android app. Code that only makes sense on a desktop, such as running `pmset`, `ioreg`, `security`, `caffeinate` or `systemd-inhibit`, listing every process, or reading `/sys/class/power_supply`, therefore needs the phone excluded:

```go
//go:build darwin && !ios
```

```go
//go:build linux && !android
```

The fallback file then names the phones explicitly, so each target builds exactly one implementation:

```go
//go:build (!darwin && !linux && !windows) || ios || android
```

Vet every target such a change touches in one run, `nsgo check -target ios,android,macos,linux,windows`, as a headless check builds for the machine it runs on only. In NSGo's own checkout, `check` also reports tracked Go files under the checked directory that need `gofmt`.

## iOS and its sandbox

- An iOS app cannot start processes: `os/exec` fails, so a feature built on a helper program has nothing to run there. Leave it out with the build tags above and hide the controls that start it, rather than showing their error.
- The sandbox refuses to list other processes; `sysctl` for the process table answers `EPERM`, which reaches the user as "operation not permitted". An iOS app has no child processes of its own to report either, so a process view has nothing to list there.
- Before the first connection to a machine on the local network, ask for `core.PermissionLocalNetwork` (see SKILL.md); without it the connection fails with no prompt.

## Phone screens

- `ui`'s dialogs and menus become sheets on a phone only after the root calls `ui.SetAdapt` (see SKILL.md). Without it a dialog shows as a floating card and a menu as a popover, as on a desktop.
- A phone's settings page is titled by its header (`base.NavPage`'s `TitleFunc`), so its first `ui.FormSection` leaves the same title out, as iOS Settings does: a section whose `TitleFunc` returns `""` shows no title. On a desktop, where one window lists every section beside the page, the section keeps its title.
- A card with a single row titles the row, not the card as well.

## Device tests

- Leave a phone unlocked while `nsgo test -target ios` runs on it: a locked iPhone suspends the test host, and the run waits until `-timeout` without Go's own timeout firing, as the process is frozen with it.
- Run a suite headless first, then on a target with `-run` naming the tests that need the platform; a physical device adds minutes of building, signing and installing to every run.
