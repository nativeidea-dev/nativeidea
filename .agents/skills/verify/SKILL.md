---
name: verify
description: Verify NativeIDEA workbench interactions in the NSGo headless host or a real desktop window and record exactly what was observed.
---

# Verify a workbench change

Work from the checkout containing the change. Verify the module and framework version with `go list -m github.com/nsgo-dev/nsgo`. Run the smallest test for the user's action.

| Question | Verification |
| --- | --- |
| Does the root view mount, and can it read a selected project? | Run `go test -count=1 -v ./internal/workbench`. The folder test drives the real button and keyboard binding, substitutes a picker response and reads a temporary directory. |
| Does the window open on macOS? | Run `go tool nsgo test -target macos -run '^TestWorkbenchStarts$' ./internal/workbench`. This starts a native test window, checks the action and initial state, then closes it. |
| Does the operating system deliver the expected interaction? | Run `go tool nsgo dev`. For the folder flow, use **Open Folder…** and **⌘O** on a directory with one recognizable file. Check the displayed path and file, cancel a second pick and confirm the original project remains visible. |
| Is a supplied installer valid for this target? | Inspect and launch the supplied application on the reported platform when the task calls for installation verification. |

Record the exact interaction and outcome. Distinguish simulated picker responses, operating-system dialogs and package construction in the verification result. For visual reviews, verify the same project, window size, appearance and focus state across light and dark themes. Stop the development session you started when the check is complete. [Workbench tests](../../../internal/workbench/app_test.go)

For a Settings change, open the page from the workbench and compare its hierarchy, icons, control positions and popup placement at the same window size. Check a default value and an applied value in the UI that consumes it. Exercise Cancel, Apply and reopening Settings. When a preference follows system appearance, check that the displayed value and mounted surfaces agree after the switch.
