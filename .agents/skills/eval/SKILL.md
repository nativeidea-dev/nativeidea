---
name: eval
description: Measure NativeIDEA editor change costs or check real Go language-service behavior using the research probes, with comparable conditions and correctness assertions.
---

# Evaluate editor or Go language behavior

Choose a question whose answer affects the change. The root module runs the current application. The independent module in `docs/research/probe` pins the historical framework and tool libraries used for its baseline. Record each module's NSGo version before interpreting results.

```sh
go list -m github.com/nsgo-dev/nsgo
go -C docs/research/probe list -m github.com/nsgo-dev/nsgo
```

**Unsaved edits and Go navigation.** With Go, Git and `gopls` on the path, run the two workspace tests. Read their assertions for the expected file, location, text and document version. The multi-module case checks the replacement ranges returned by rename. Writing them to disk requires a separate application acceptance test.

```sh
go -C docs/research/probe test -count=1 -v -run '^(TestNativeGoWorkspace|TestGoWorkNavigationAndRename)$' .
```

**Editor changes.** The benchmark edits one character in the headless editor with and without its full-text callback. Compare the same file size across runs. Record Go and NSGo versions, architecture, `ns/op` and `B/op`. To evaluate a framework upgrade, run a separate copy of the probe module at the candidate version and identify both versions in the result.

```sh
go -C docs/research/probe test -run '^$' -bench '^BenchmarkEditorChange$' -benchtime=30x -count=3 -benchmem .
```

Use native-window measurements for claims about frame latency or input methods. Report the fixture, the actual observations and any unmeasured part of the original question. [Benchmark](../../../docs/research/probe/editor_bench_test.go) · [Workspace fixtures](../../../docs/research/probe/go_backend_test.go)
