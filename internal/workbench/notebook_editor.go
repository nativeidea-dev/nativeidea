package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	jupyterConvertToPyID    = "jupyter.convertToPy"
	jupyterConvertToIpynbID = "jupyter.convertToIpynb"
)

func jupyterOutputsEqual(a, b []workspace.JupyterOutput) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].OutputType != b[i].OutputType || a[i].Name != b[i].Name || a[i].Text != b[i].Text ||
			a[i].EName != b[i].EName || a[i].EValue != b[i].EValue || len(a[i].Data) != len(b[i].Data) {
			return false
		}
		for k, v := range a[i].Data {
			if b[i].Data[k] != v {
				return false
			}
		}
	}
	return true
}

func isJupyterNotebookFile(path string) bool {
	return strings.EqualFold(filepath.Ext(strings.TrimSpace(path)), ".ipynb")
}

func (w *workbench) jupyterActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{
			id: jupyterVarsToolID, label: locales.Messages.JupyterVariablesToolWindow, menu: locales.Messages.ViewMenu,
			reason: projectRequired, run: w.toggleJupyterVariablesToolWindow,
		},
		{
			id: jupyterRemoteServerID, label: locales.Messages.JupyterRemoteServer, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: w.showJupyterRemoteServerDialog,
		},
		{
			id: jupyterConvertToPyID, label: locales.Messages.JupyterConvertToPy, menu: locales.Messages.ToolsMenu,
			reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				if !isJupyterNotebookFile(w.active.Get().path.Get()) {
					return tr.RequiresPythonFile()
				}
				return ""
			},
			run: func() { w.convertActiveNotebookToPy() },
		},
		{
			id: jupyterConvertToIpynbID, label: locales.Messages.JupyterConvertToIpynb, menu: locales.Messages.ToolsMenu,
			reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				if !pythonFile(w.active.Get().path.Get()) {
					return tr.RequiresPythonFile()
				}
				return ""
			},
			run: func() { w.convertActivePyToNotebook() },
		},
	}
}

func (w *workbench) convertActiveNotebookToPy() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil || !isJupyterNotebookFile(tab.path.Get()) {
		return
	}
	nb, err := workspace.ParseJupyterNotebook([]byte(tab.text))
	if err != nil {
		w.showWorkbenchError(locales.For(w.cx).JupyterConvertToPy(), err.Error())
		return
	}
	script := workspace.NotebookToPythonScript(nb)
	srcRel := filepath.ToSlash(tab.path.Get())
	dstRel := strings.TrimSuffix(srcRel, filepath.Ext(srcRel)) + ".py"
	absDst := filepath.Join(tree.root.Path, filepath.FromSlash(dstRel))
	if err := os.WriteFile(absDst, []byte(script), 0o644); err != nil {
		w.showWorkbenchError(locales.For(w.cx).JupyterConvertToPy(), err.Error())
		return
	}
	tree.revision.Update(func(n int) int { return n + 1 })
	w.openEditor(tree.root, dstRel, editorOpening{})
	tr := locales.For(w.cx)
	w.notifyGroup(tree, notificationSystem, icons.Success, tr.JupyterConvertToPy(), tr.JupyterConvertedTo(dstRel))
}

func (w *workbench) convertActivePyToNotebook() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil || !pythonFile(tab.path.Get()) {
		return
	}
	nb := workspace.PythonScriptToNotebook(tab.text)
	data, err := workspace.FormatJupyterNotebook(nb)
	if err != nil {
		w.showWorkbenchError(locales.For(w.cx).JupyterConvertToIpynb(), err.Error())
		return
	}
	srcRel := filepath.ToSlash(tab.path.Get())
	dstRel := strings.TrimSuffix(srcRel, filepath.Ext(srcRel)) + ".ipynb"
	absDst := filepath.Join(tree.root.Path, filepath.FromSlash(dstRel))
	if err := os.WriteFile(absDst, data, 0o644); err != nil {
		w.showWorkbenchError(locales.For(w.cx).JupyterConvertToIpynb(), err.Error())
		return
	}
	tree.revision.Update(func(n int) int { return n + 1 })
	w.openEditor(tree.root, dstRel, editorOpening{})
	tr := locales.For(w.cx)
	w.notifyGroup(tree, notificationSystem, icons.Success, tr.JupyterConvertToIpynb(), tr.JupyterConvertedTo(dstRel))
}

// jupyterNotebookEditor renders a native NSGo cell-based editor for .ipynb files
// with Run Cell, Debug Cell (Jupyter Kernel DAP debug_request), Jupyter Variables,
// Remote Server connection, and .ipynb <-> .py conversion.
func (w *workbench) jupyterNotebookEditor(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	showJSON := core.NewSignal(cx, false)
	selectedCell := core.NewSignal(cx, 0)
	busy := core.NewSignal(cx, false)
	statusMsg := core.NewSignal(cx, "")
	execCounter := core.NewSignal(cx, 0)

	initialNB, parseErr := workspace.ParseJupyterNotebook([]byte(b.text))
	if parseErr != nil {
		initialNB = workspace.JupyterNotebook{NBFormat: 4, NBFormatMinor: 5}
	}
	nbSignal := core.NewSignalFunc(cx, initialNB, nil)
	if parseErr != nil {
		statusMsg.Set(parseErr.Error())
	}

	// Sync edits back into buffer text so normal Save persists the .ipynb cleanly.
	syncBuffer := func(nb workspace.JupyterNotebook) {
		nbSignal.Set(nb)
		if data, err := workspace.FormatJupyterNotebook(nb); err == nil {
			nextText := string(data)
			if nextText != b.text {
				b.text = nextText
				b.dirty.Set(true)
				b.version.Update(func(v uint64) uint64 { return v + 1 })
			}
		}
	}

	// Extract any embedded plot outputs on initial load if Plots panel is active.
	syncPlotsFromNotebook := func(tree *projectTree, nb workspace.JupyterNotebook) {
		if tree == nil || tree.plots == nil {
			return
		}
		for _, fig := range workspace.ExtractNotebookPlotFigures(nb, filepath.Base(b.path.Get())) {
			w.addCapturedPlot(tree, fig)
		}
	}

	executeCell := func(cellIdx int) {
		tree := w.project.Get()
		if tree == nil || busy.Get() {
			return
		}
		nb := nbSignal.Get()
		if cellIdx < 0 || cellIdx >= len(nb.Cells) {
			return
		}
		cell := nb.Cells[cellIdx]
		if cell.CellType != "code" {
			return
		}
		if !tree.trusted.Get() {
			statusMsg.Set(tr.ProjectRestricted())
			return
		}
		busy.Set(true)
		statusMsg.Set("")

		// Path A: Connected remote Jupyter server via REST + WebSocket channels
		if tree.jupyter != nil && tree.jupyter.connected.Get() && tree.jupyter.serverURL.Get() != "" && tree.jupyter.kernelID.Get() != "" {
			cfg := workspace.JupyterServerConfig{
				URL:   tree.jupyter.serverURL.Get(),
				Token: tree.jupyter.serverToken.Get(),
			}
			kernelID := tree.jupyter.kernelID.Get()
			code := cell.Source
			go func() {
				client, err := workspace.NewJupyterClient(cfg)
				var outputs []workspace.JupyterOutput
				var count int
				if err == nil {
					ctx, cancel := context.WithTimeout(tree.ctx, 30*time.Second)
					defer cancel()
					outputs, count, err = client.ExecuteCell(ctx, kernelID, code)
				}
				w.cx.Post(func() {
					busy.Set(false)
					if w.project.Get() != tree {
						return
					}
					if err != nil {
						statusMsg.Set(err.Error())
						return
					}
					cur := nbSignal.Get()
					if cellIdx < len(cur.Cells) {
						nextCells := slices.Clone(cur.Cells)
						if count <= 0 {
							execCounter.Update(func(n int) int { return n + 1 })
							count = execCounter.Get()
						}
						c := count
						nextCells[cellIdx].ExecutionCount = &c
						nextCells[cellIdx].Outputs = outputs
						cur.Cells = nextCells
						syncBuffer(cur)
						syncPlotsFromNotebook(tree, workspace.JupyterNotebook{Cells: []workspace.JupyterCell{nextCells[cellIdx]}})
					}
					w.refreshJupyterVariables(tree)
				})
			}()
			return
		}

		// Path B: Execute locally with the project's Python interpreter + variable & plot capture
		interp := tree.pythonSDK.Get()
		if !interp.Valid || interp.Path == "" {
			interp = w.effectivePythonInterpreter(tree.root.Path)
		}
		if interp.Path == "" {
			busy.Set(false)
			statusMsg.Set(tr.PythonConsoleNoInterpreter())
			return
		}
		code := cell.Source + "\n" + workspace.JupyterInspectVariablesSnippet
		extraPaths := w.effectivePythonExtraPaths(tree.root.Path)
		notebookName := filepath.Base(b.path.Get())
		go func() {
			ctx, cancel := context.WithTimeout(tree.ctx, 30*time.Second)
			defer cancel()
			tmpFile, err := os.CreateTemp("", "nativeidea-cell-*.py")
			if err != nil {
				w.cx.Post(func() { busy.Set(false); statusMsg.Set(err.Error()) })
				return
			}
			tmpPath := tmpFile.Name()
			defer os.Remove(tmpPath)
			_, _ = tmpFile.WriteString(code)
			_ = tmpFile.Close()

			shimDir, plotsDir, shimErr := workspace.PreparePlotCaptureDir()
			if shimErr == nil {
				defer os.RemoveAll(shimDir)
			}
			extra := extraPaths
			var env []string
			if shimErr == nil {
				extra = append([]string{shimDir}, extra...)
				env = append(env, workspace.PlotCaptureEnvVar+"="+plotsDir)
			}
			var stdoutBuf, stderrBuf strings.Builder
			var capturedPlots []workspace.PlotFigure
			runErr := tree.root.RunPython(ctx, workspace.PythonRunTask{
				Interpreter: interp.Path,
				Mode:        workspace.PythonTargetScript,
				Target:      tmpPath,
				Directory:   ".",
				Environment: env,
				ExtraPaths:  extra,
				VenvRoot:    interp.VenvRoot,
			}, func(ev workspace.GoEvent) {
				if ev.Action != "output" {
					return
				}
				if ev.Stream == workspace.GoStderr {
					stderrBuf.WriteString(ev.Output)
				} else {
					stdoutBuf.WriteString(ev.Output)
				}
			})

			rawOut := stdoutBuf.String()
			parsedVars, _ := workspace.ParseJupyterVariablesOutput(rawOut)
			var cleanLines []string
			for _, line := range strings.Split(strings.ReplaceAll(rawOut, "\r\n", "\n"), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "__NATIVEIDEA_VARS__:") {
					continue
				}
				if fp, title, ok := workspace.ParsePlotMarkerLine(line); ok {
					if fig, lErr := workspace.LoadPlotFigureFromFile(fp, title, notebookName); lErr == nil {
						capturedPlots = append(capturedPlots, fig)
					}
					continue
				}
				cleanLines = append(cleanLines, line)
			}
			cleanStdout := strings.TrimRight(strings.Join(cleanLines, "\n"), "\n")

			var outputs []workspace.JupyterOutput
			if cleanStdout != "" {
				outputs = append(outputs, workspace.JupyterOutput{OutputType: "stream", Name: "stdout", Text: cleanStdout + "\n"})
			}
			if errText := strings.TrimSpace(stderrBuf.String()); errText != "" {
				outputs = append(outputs, workspace.JupyterOutput{OutputType: "stream", Name: "stderr", Text: errText + "\n"})
			}
			if runErr != nil && len(outputs) == 0 {
				outputs = append(outputs, workspace.JupyterOutput{OutputType: "error", EName: "ExecutionError", EValue: runErr.Error()})
			}

			w.cx.Post(func() {
				busy.Set(false)
				if w.project.Get() != tree {
					return
				}
				cur := nbSignal.Get()
				if cellIdx < len(cur.Cells) {
					nextCells := slices.Clone(cur.Cells)
					execCounter.Update(func(n int) int { return n + 1 })
					c := execCounter.Get()
					nextCells[cellIdx].ExecutionCount = &c
					nextCells[cellIdx].Outputs = outputs
					cur.Cells = nextCells
					syncBuffer(cur)
				}
				if len(parsedVars) > 0 && tree.jupyter != nil {
					tree.jupyter.variables.Set(parsedVars)
				}
				for _, fig := range capturedPlots {
					w.addCapturedPlot(tree, fig)
				}
			})
		}()
	}

	debugCell := func(cellIdx int) {
		tree := w.project.Get()
		if tree == nil || busy.Get() {
			return
		}
		nb := nbSignal.Get()
		if cellIdx < 0 || cellIdx >= len(nb.Cells) {
			return
		}
		cell := nb.Cells[cellIdx]
		if cell.CellType != "code" {
			return
		}
		if !tree.trusted.Get() {
			statusMsg.Set(tr.ProjectRestricted())
			return
		}
		// If connected to a remote Jupyter server with DAP kernel support, send Jupyter kernel `debug_request` handshake!
		if tree.jupyter != nil && tree.jupyter.connected.Get() && tree.jupyter.serverURL.Get() != "" && tree.jupyter.kernelID.Get() != "" {
			cfg := workspace.JupyterServerConfig{
				URL:   tree.jupyter.serverURL.Get(),
				Token: tree.jupyter.serverToken.Get(),
			}
			kernelID := tree.jupyter.kernelID.Get()
			code := cell.Source
			busy.Set(true)
			go func() {
				client, err := workspace.NewJupyterClient(cfg)
				if err == nil {
					ctx, cancel := context.WithTimeout(tree.ctx, 15*time.Second)
					defer cancel()
					_, err = client.SendDebugRequest(ctx, kernelID, 1, "initialize", map[string]any{
						"clientID":        "nativeidea",
						"adapterID":       "python",
						"linesStartAt1":   true,
						"columnsStartAt1": true,
					})
					if err == nil {
						var dumpReply map[string]any
						dumpReply, err = client.SendDebugRequest(ctx, kernelID, 2, "dumpCell", map[string]any{"code": code})
						if err == nil {
							sourcePath := ""
							if body, ok := dumpReply["body"].(map[string]any); ok {
								sourcePath, _ = body["sourcePath"].(string)
							}
							if sourcePath != "" {
								_, _ = client.SendDebugRequest(ctx, kernelID, 3, "setBreakpoints", map[string]any{
									"source":      map[string]any{"path": sourcePath},
									"breakpoints": []map[string]any{{"line": 1}},
								})
							}
							_, _ = client.SendDebugRequest(ctx, kernelID, 4, "configurationDone", map[string]any{})
						}
					}
				}
				w.cx.Post(func() {
					busy.Set(false)
					if w.project.Get() != tree {
						return
					}
					if err != nil {
						statusMsg.Set(err.Error())
						return
					}
					statusMsg.Set(tr.JupyterDebugCellStarted(fmt.Sprintf("#%d", cellIdx+1)))
					w.showJupyterVariablesToolWindow(tree)
				})
			}()
			return
		}

		// Local fallback: dump cell to temporary script in project cache and launch Python debugpy session!
		tmpDir := filepath.Join(tree.root.Path, ".nativeidea-nb")
		_ = os.MkdirAll(tmpDir, 0o755)
		cellFile := filepath.ToSlash(filepath.Join(".nativeidea-nb", fmt.Sprintf("debug_cell_%d.py", cellIdx+1)))
		if err := os.WriteFile(filepath.Join(tree.root.Path, filepath.FromSlash(cellFile)), []byte(cell.Source+"\n"), 0o644); err != nil {
			statusMsg.Set(err.Error())
			return
		}
		w.debugGoConfig(tree, goRunConfig{
			Name:             fmt.Sprintf("%s [Cell %d]", filepath.Base(b.path.Get()), cellIdx+1),
			TypeID:           "python",
			PythonTargetMode: workspace.PythonTargetScript,
			PythonTarget:     cellFile,
			WorkingDirectory: ".",
		})
	}

	addCell := func(cellType string) {
		nb := nbSignal.Get()
		next := slices.Clone(nb.Cells)
		newCell := workspace.JupyterCell{
			ID:       fmt.Sprintf("cell-%d", len(next)+1),
			CellType: cellType,
			Metadata: map[string]any{},
			Source:   "",
		}
		insertAt := selectedCell.Get() + 1
		if insertAt < 0 || insertAt > len(next) {
			insertAt = len(next)
		}
		next = slices.Insert(next, insertAt, newCell)
		nb.Cells = next
		selectedCell.Set(insertAt)
		syncBuffer(nb)
	}

	return core.Dynamic(func(cx *core.Scope) core.Node {
		if showJSON.Get() {
			return core.View{
				Style: fill,
				Children: []core.Node{
					core.View{
						Style: row.Merge(core.Style{Height: core.Pt(30), Padding: core.Symmetric(0, 8), Gap: 6, Borders: core.Edges{Bottom: 1}}),
						StyleFunc: func() core.Style {
							return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							ui.Button{TestID: "jupyter.openCells", Text: tr.JupyterNotebookView(), Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() {
								if parsed, err := workspace.ParseJupyterNotebook([]byte(b.text)); err == nil {
									nbSignal.Set(parsed)
								}
								showJSON.Set(false)
							}},
						},
					},
					w.textBufferEditor(cx, b),
				},
			}
		}

		tree := w.project.Get()
		toolbar := core.View{
			TestID: "jupyter.toolbar",
			Role:   core.RoleToolbar,
			Label:  "Jupyter Notebook",
			Style:  row.Merge(core.Style{FlexShrink: core.NoShrink, Wrap: core.Wrap, Padding: core.Symmetric(4, 8), Gap: 6, Borders: core.Edges{Bottom: 1}, AlignItems: core.AlignCenter}),
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				ui.Button{TestID: "jupyter.runCell", TextFunc: tr.JupyterRunCell, Variant: ui.ButtonPrimary, Size: ui.SizeSmall, Busy: busy.Get,
					OnPress: func() { executeCell(selectedCell.Get()) }},
				ui.Button{TestID: "jupyter.debugCell", TextFunc: tr.JupyterDebugCell, Variant: ui.ButtonOutline, Size: ui.SizeSmall, Disabled: busy.Get,
					OnPress: func() { debugCell(selectedCell.Get()) }},
				ui.Button{TestID: "jupyter.addCode", TextFunc: tr.JupyterAddCodeCell, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
					OnPress: func() { addCell("code") }},
				ui.Button{TestID: "jupyter.addMarkdown", TextFunc: tr.JupyterAddMarkdownCell, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
					OnPress: func() { addCell("markdown") }},
				ui.Button{TestID: "jupyter.convertToPy", TextFunc: tr.JupyterConvertToPy, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
					OnPress: w.convertActiveNotebookToPy},
				ui.Button{TestID: "jupyter.remoteServer", TextFunc: tr.JupyterRemoteServer, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
					OnPress: w.showJupyterRemoteServerDialog},
				ui.Button{TestID: "jupyter.variables", TextFunc: tr.JupyterVariablesToolWindow, Variant: ui.ButtonGhost, Size: ui.SizeSmall,
					OnPress: w.toggleJupyterVariablesToolWindow},
				ui.Button{TestID: "jupyter.openJSON", TextFunc: tr.JupyterOpenAsJSON, Variant: ui.ButtonGhost, Size: ui.SizeSmall,
					OnPress: func() { showJSON.Set(true) }},
				core.View{Style: fill},
				core.Text{
					TestID: "jupyter.connectionStatus",
					ContentFunc: func() string {
						if tree != nil && tree.jupyter != nil && tree.jupyter.connected.Get() {
							return tr.JupyterConnected(tree.jupyter.serverURL.Get())
						}
						return tr.JupyterDisconnected()
					},
					MaxLines:  1,
					Style:     core.Style{FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
			},
		}

		plotDecodeCache := newAsyncDecodedImageCache(cx)
		cellTypes := core.NewMemoFunc(cx, func() []string {
			cells := nbSignal.Get().Cells
			types := make([]string, len(cells))
			for i, c := range cells {
				types[i] = c.CellType
			}
			return types
		}, slices.Equal)

		cellsView := core.Scroll{
			TestID: "jupyter.cells",
			Style:  fill,
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					types := cellTypes.Get()
					nodes := make([]core.Node, 0, len(types))
					for i, cellType := range types {
						idx := i
						ct := cellType

						cellHeader := core.View{
							Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), AlignItems: core.AlignCenter}),
							Children: []core.Node{
								core.Text{
									ContentFunc: func() string {
										cells := nbSignal.Get().Cells
										if idx >= len(cells) {
											return ""
										}
										c := cells[idx]
										if c.CellType == "markdown" {
											return "MD"
										}
										if c.ExecutionCount != nil {
											return fmt.Sprintf("[%d]", *c.ExecutionCount)
										}
										return "[ ]"
									},
									Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold},
									StyleFunc: ui.Colored(role(cx, "textMuted")),
								},
								core.Text{Content: strings.ToUpper(ct), Style: core.Style{FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								core.View{Style: fill},
								core.Show{When: func() bool { return ct == "code" }, Then: func(cx *core.Scope) core.Node {
									return core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
										iconButton(cx, fmt.Sprintf("jupyter.cell.%d.run", idx), tr.JupyterRunCell, icons.Run, 20, func() { selectedCell.Set(idx); executeCell(idx) }),
										iconButton(cx, fmt.Sprintf("jupyter.cell.%d.debug", idx), tr.JupyterDebugCell, icons.Debug, 20, func() { selectedCell.Set(idx); debugCell(idx) }),
									}}
								}},
							},
						}

						cellSource := core.Input{
							TestID:        fmt.Sprintf("jupyter.cell.%d.source", idx),
							Label:         fmt.Sprintf("Cell %d", idx+1),
							Multiline:     true,
							NoAutoCorrect: true,
							Value: func() string {
								cur := nbSignal.Get()
								if idx < len(cur.Cells) {
									return cur.Cells[idx].Source
								}
								return ""
							},
							OnFocus: func() { selectedCell.Set(idx) },
							OnChange: func(v string) {
								cur := nbSignal.Get()
								if idx < len(cur.Cells) {
									nextCells := slices.Clone(cur.Cells)
									nextCells[idx].Source = v
									cur.Cells = nextCells
									syncBuffer(cur)
								}
							},
							Style: core.Style{MinHeight: core.Pt(44), Padding: core.All(8), CornerRadius: 4, BorderWidth: 1, AlignSelf: core.AlignStretch},
							StyleFunc: func() core.Style {
								st := settingsFieldStyle(cx)
								st.FontFamily = codeFont
								st.FontSize = bodySize
								return st
							},
						}

						cellOutputs := core.NewMemoFunc(cx, func() []workspace.JupyterOutput {
							cells := nbSignal.Get().Cells
							if idx >= len(cells) {
								return nil
							}
							return cells[idx].Outputs
						}, jupyterOutputsEqual)

						outputsView := core.Dynamic(func(cx *core.Scope) core.Node {
							outs := cellOutputs.Get()
							if len(outs) == 0 {
								return core.Group{}
							}
							outputNodes := make([]core.Node, 0, len(outs))
							nbPath := b.path.GetUntracked()
							for outIdx, out := range outs {
								if out.Text != "" {
									colorRole := "textMuted"
									if out.Name == "stderr" {
										colorRole = "danger"
									}
									outputNodes = append(outputNodes, core.Text{
										TestID:    fmt.Sprintf("jupyter.cell.%d.output.%d", idx, outIdx),
										Content:   strings.TrimRight(out.Text, "\n"),
										Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.Symmetric(4, 8)},
										StyleFunc: ui.Colored(role(cx, colorRole)),
									})
								}
								if plain, ok := out.Data["text/plain"]; ok && plain != "" {
									outputNodes = append(outputNodes, core.Text{
										Content: plain,
										Style:   core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.Symmetric(4, 8)},
									})
								}
								if pngB64, ok := out.Data["image/png"]; ok && pngB64 != "" {
									rawB64 := pngB64
									srcPath := nbPath
									plotTestID := fmt.Sprintf("jupyter.cell.%d.plot.%d", idx, outIdx)
									key := hashDecodedImageKey("nb-png", []byte(rawB64))
									outputNodes = append(outputNodes, core.Dynamic(func(cx *core.Scope) core.Node {
										if im, dErr, ready := plotDecodeCache.get(key, func() (*viewer.Image, error) {
											fig, err := workspace.DecodeBase64PlotFigure(rawB64, "png", "Cell Plot", srcPath)
											if err != nil {
												return nil, err
											}
											return viewer.DecodeImage(fig.Data, "cell.png")
										}); ready && dErr == nil && im != nil {
											return im.View(plotTestID, "Cell Plot", func() core.Style {
												return core.Style{Width: core.Pt(260), Height: core.Pt(180)}
											}, nil, nil)
										}
										return core.Group{}
									}))
								}
								if out.EName != "" {
									outputNodes = append(outputNodes, core.Text{
										Content:   fmt.Sprintf("%s: %s", out.EName, out.EValue),
										Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.Symmetric(4, 8)},
										StyleFunc: ui.Colored(role(cx, "danger")),
									})
								}
							}
							if len(outputNodes) == 0 {
								return core.Group{}
							}
							return core.View{
								Style: core.Style{Gap: 4, Padding: core.Symmetric(4, 6), CornerRadius: 4},
								StyleFunc: func() core.Style {
									return core.Style{Background: role(cx, "raised")()}
								},
								Children: outputNodes,
							}
						})

						nodes = append(nodes, base.Button{
							TestID:  fmt.Sprintf("jupyter.cell.%d", idx),
							Label:   fmt.Sprintf("Cell %d (%s)", idx+1, ct),
							NoFocus: true,
							OnPress: func(core.PressEvent) { selectedCell.Set(idx) },
							Style:   core.Style{Padding: core.All(8), Gap: 6, CornerRadius: 6, BorderWidth: 1, AlignSelf: core.AlignStretch, AlignItems: core.AlignStretch},
							StyleFunc: func() core.Style {
								p := cx.Palette()
								border := role(cx, "line")()
								if selectedCell.Get() == idx {
									border = p.Accent
								}
								return core.Style{Background: p.Surface, BorderColor: border}
							},
							Children: []core.Node{cellHeader, cellSource, outputsView},
						})
					}
					if len(nodes) == 0 {
						nodes = append(nodes, core.Text{Content: tr.JupyterEmptyNotebookHint(), Style: core.Style{Padding: core.All(16)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
					}
					return core.View{Style: core.Style{Padding: core.All(12), Gap: 10, AlignSelf: core.AlignStretch}, Children: nodes}
				}),
			},
		}

		// Ensure unused import safety if editor is referenced
		_ = editor.Position{}
		return core.View{
			TestID: "jupyter-notebook-editor",
			Style:  fill,
			Children: []core.Node{
				toolbar,
				notice(cx, "jupyter.status", statusMsg),
				cellsView,
			},
		}
	})
}
