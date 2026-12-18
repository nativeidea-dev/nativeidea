---
name: issue-fix
description: Diagnose and fix a reported NativeIDEA desktop or Go workspace defect, including the affected entry points and a regression check.
---

# Fix a NativeIDEA issue

Start from the user's action and expected outcome. Capture the OS, project fixture and tool versions that affect the result. Use a temporary directory for a failing project. The workbench starts at `Root` in `internal/workbench/window.go`, and opening a folder reaches `internal/workspace.OpenFolder`. Workbench tests exercise the application. The research module has its own fixtures and dependencies.

Follow the failure across the UI, Go service and platform boundary it actually crosses. For example, a folder-switch defect can involve the picker returning no directories, a read finishing after a later request, or an error replacing a previously usable listing. An editor offset defect calls for a fixture with a supplementary Unicode character and an unsaved change.

Apply the fix where the wrong state is introduced. Exercise the reported entry point, then the other entry points that call the same behavior. For a folder change, run the focused command below and follow with the root suite. For native input, focus or dialog behavior, also verify on the affected platform.

```sh
go test -count=1 -run '^TestOpenFolder$' .
go test ./...
```

Report the symptom, its cause, the change, the commands run and any platform-specific observation still outstanding. Use the publishing workflow requested for the task. [Contributor guide](../../../AGENTS.md)
