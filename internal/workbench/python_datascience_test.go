package workbench

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/net/websocket"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func testWorkbenchPNGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPythonPlotsToolWindowRendering(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "train.py", "print('ok')\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// Open Plots tool window and check empty state
	app.Post(func() { w.togglePlotsToolWindow() })
	app.WaitFor("id:plots-tool-window", uiWait)
	app.WaitFor("id:plots.empty", uiWait)

	// Capture two matplotlib PNG figures into Plots tool window
	fig1 := workspace.NewPlotFigure("Training Loss", "png", "train.py", testWorkbenchPNGBytes(t, 56, 113, 225))
	fig2 := workspace.NewPlotFigure("Validation Accuracy", "png", "Python Console", testWorkbenchPNGBytes(t, 51, 133, 85))
	app.Post(func() {
		tree := w.project.Get()
		w.addCapturedPlot(tree, fig1)
		w.addCapturedPlot(tree, fig2)
	})
	app.WaitFor("id:plots.figure", uiWait)
	app.WaitFor("id:plots.thumbnails", uiWait)
	app.WaitFor("id:plots.thumb.0", uiWait)
	app.WaitFor("id:plots.thumb.1", uiWait)

	if got := app.Find("id:plots.counter").Text; got != "2 / 2" {
		t.Fatalf("plots counter = %q, want %q", got, "2 / 2")
	}

	// Switch to thumbnail 0 and test zoom/fit controls
	app.Press("id:plots.thumb.0")
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:plots.caption").Text, "Training Loss")
	})
	if got := app.Find("id:plots.counter").Text; got != "1 / 2" {
		t.Fatalf("plots counter after thumb click = %q, want %q", got, "1 / 2")
	}
	app.Press("id:plots.zoomIn")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:plots.zoomLabel").Text == "125%"
	})
	app.Press("id:plots.fit")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:plots.zoomLabel").Text == "Fit"
	})

	// Clear plots and verify empty state returns
	app.Press("id:plots.clear")
	app.WaitFor("id:plots.empty", uiWait)
}

func TestJupyterVariablesAndNotebookConversion(t *testing.T) {
	root := t.TempDir()
	nbJSON := `{
 "cells": [
  {
   "cell_type": "markdown",
   "id": "cell-1",
   "metadata": {},
   "source": ["# Notebook Title"]
  },
  {
   "cell_type": "code",
   "id": "cell-2",
   "execution_count": null,
   "metadata": {},
   "outputs": [],
   "source": ["x = 21 * 2\n", "print(x)"]
  }
 ],
 "metadata": {
  "kernelspec": {"display_name": "Python 3", "language": "python", "name": "python3"},
  "language_info": {"name": "python"}
 },
 "nbformat": 4,
 "nbformat_minor": 5
}`
	writeSearchFixture(t, root, "analysis.ipynb", nbJSON)

	// In-process mock Jupyter server supporting REST + WebSocket execute_request + debug_request
	const tok = "nb-token"
	var sawDebugDump atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/api/kernels", func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token "+tok {
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(rw).Encode([]workspace.JupyterKernelInfo{{ID: "k-1", Name: "python3", ExecutionState: "idle"}})
	})
	mux.Handle("/api/kernels/k-1/channels", websocket.Handler(func(ws *websocket.Conn) {
		var req workspace.JupyterWireMessage
		if err := websocket.JSON.Receive(ws, &req); err != nil {
			return
		}
		switch req.Header.MsgType {
		case "execute_request":
			code, _ := req.Content["code"].(string)
			txt := "42\n"
			if strings.Contains(code, "__NATIVEIDEA_VARS__") {
				txt = `__NATIVEIDEA_VARS__:[{"name":"x","type":"int","size":"","value":"42"},{"name":"df","type":"DataFrame","shape":"(10, 3)","size":"10","value":"<DataFrame>"}]` + "\n"
			}
			_ = websocket.JSON.Send(ws, workspace.JupyterWireMessage{
				Channel:      "iopub",
				Header:       workspace.JupyterWireHeader{MsgID: "r1", MsgType: "stream"},
				ParentHeader: &req.Header,
				Content:      map[string]any{"name": "stdout", "text": txt},
			})
			_ = websocket.JSON.Send(ws, workspace.JupyterWireMessage{
				Channel:      "shell",
				Header:       workspace.JupyterWireHeader{MsgID: "r2", MsgType: "execute_reply"},
				ParentHeader: &req.Header,
				Content:      map[string]any{"status": "ok", "execution_count": 1},
			})
		case "debug_request":
			cmd, _ := req.Content["command"].(string)
			body := map[string]any{}
			if cmd == "dumpCell" {
				sawDebugDump.Store(true)
				body["sourcePath"] = "/tmp/cell_debug.py"
			}
			_ = websocket.JSON.Send(ws, workspace.JupyterWireMessage{
				Channel:      "control",
				Header:       workspace.JupyterWireHeader{MsgID: "d1", MsgType: "debug_reply"},
				ParentHeader: &req.Header,
				Content:      map[string]any{"type": "response", "command": cmd, "success": true, "body": body},
			})
		}
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1240, 800))
	app.WaitFor("id:folder-entries", uiWait)

	// Open analysis.ipynb in the native NSGo Notebook editor
	app.Post(func() { w.openEditor(w.project.Get().root, "analysis.ipynb", editorOpening{}) })
	app.WaitFor("id:jupyter-notebook-editor", uiWait)
	app.WaitFor("id:jupyter.cell.0", uiWait)
	app.WaitFor("id:jupyter.cell.1", uiWait)

	// Connect to mock remote Jupyter server via Remote Server dialog
	app.Press("id:jupyter.remoteServer")
	app.WaitFor("id:jupyter-remote-server-dialog", uiWait)
	app.Clear("id:jupyter.remote.url")
	app.Type("id:jupyter.remote.url", srv.URL)
	app.Type("id:jupyter.remote.token", tok)
	app.Press("id:jupyter.remote.connect")
	app.WaitForGone("id:jupyter-remote-server-dialog", uiWait)

	// Open Jupyter Variables tool window and verify variables populated from kernel
	app.Press("id:jupyter.variables")
	app.WaitFor("id:jupyter-variables-tool-window", uiWait)
	app.WaitFor("id:jupyterVars.row.df", uiWait)
	app.WaitFor("id:jupyterVars.row.x", uiWait)

	// Filter variables
	app.Type("id:jupyterVars.filter", "df")
	app.WaitFor("id:jupyterVars.row.df", uiWait)

	// Run Debug Cell on code cell #1 via Jupyter kernel DAP debug_request
	app.Press("id:jupyter.cell.1.debug")
	app.WaitFor("id:jupyter.status", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return sawDebugDump.Load() && strings.Contains(app.Find("id:jupyter.status").Text, "Debug Cell DAP session ready")
	})

	// Convert analysis.ipynb -> analysis.py
	app.Press("id:jupyter.convertToPy")
	app.WaitUntil(uiWait, func() bool {
		_, err := os.Stat(filepath.Join(root, "analysis.py"))
		return err == nil
	})
	pyBytes, err := os.ReadFile(filepath.Join(root, "analysis.py"))
	if err != nil {
		t.Fatalf("expected analysis.py to be created: %v", err)
	}
	pyText := string(pyBytes)
	if !strings.Contains(pyText, "# %% [markdown]") || !strings.Contains(pyText, "# # Notebook Title") || !strings.Contains(pyText, "x = 21 * 2") {
		t.Fatalf("unexpected converted analysis.py:\n%s", pyText)
	}
}

func TestPythonCondaAndInterpreterDialogOptions(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.py", "print('hi')\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 780))
	app.WaitFor("id:folder-entries", uiWait)

	// Open Python Dependencies settings (packages install bar with VCS / local folder / editable -e)
	app.Post(func() { w.showSettingsPage(pythonDependenciesSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.python", uiWait)
	settings.Press("id:settings.python.packages.installOpen")
	settings.WaitFor("id:settings.python.packages.installBar", uiWait)
	settings.WaitFor("id:settings.python.packages.browseLocal", uiWait)
	settings.WaitFor("id:settings.python.packages.editable", uiWait)

	// Switch to Python Interpreters subpage and verify Create Virtualenv (--system-site-packages) & Create Conda Environment forms
	settings.Press("id:settings.python.manageInterpreters")
	settings.WaitFor("id:settings.pythonInterpreters", uiWait)

	settings.Press("id:settings.python.interpreters.createVenvOpen")
	settings.WaitFor("id:settings.python.interpreters.venvForm", uiWait)
	settings.WaitFor("id:settings.python.interpreters.venvSystemSitePackages", uiWait)
	settings.Press("id:settings.python.interpreters.venvSystemSitePackages")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.python.interpreters.venvSystemSitePackages").Props.Checked
	})

	settings.Press("id:settings.python.interpreters.createCondaOpen")
	settings.WaitFor("id:settings.python.interpreters.condaForm", uiWait)
	settings.WaitFor("id:settings.python.interpreters.condaName", uiWait)
	settings.WaitFor("id:settings.python.interpreters.condaVersion", uiWait)
	settings.WaitFor("id:settings.python.interpreters.condaSubmit", uiWait)
}

func TestPythonDebugServerAndWebFrameworkRunConfigs(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "manage.py", `import os
os.environ.setdefault("DJANGO_SETTINGS_MODULE", "demo.settings")
`)
	writeSearchFixture(t, root, "demo/settings.py", `INSTALLED_APPS = ['shop']`)
	writeSearchFixture(t, root, "demo/urls.py", `from django.urls import path
urlpatterns = [path('', views.home, name='home')]
`)
	writeSearchFixture(t, root, "templates/home.html", `<h1>Hi</h1>`)
	writeSearchFixture(t, root, "app.py", `from flask import Flask
app = Flask(__name__)
`)
	writeSearchFixture(t, root, "api.py", `from fastapi import FastAPI
api = FastAPI()
`)
	writeSearchFixture(t, root, "tasks.py", `from celery import Celery
worker = Celery('tasks')
`)
	writeSearchFixture(t, root, "coverage.json", `{"files":{"app.py":{"executed_lines":[1],"missing_lines":[2]}}}`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1200, 780))
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Verify Django Console pre-configures DJANGO_SETTINGS_MODULE
	var consoleEnv []string
	var plotShimDir string
	var consoleErr error
	app.Post(func() {
		tree := w.project.Get()
		// Provide a dummy interpreter so preparePythonConsoleLaunch succeeds regardless of PATH
		fakePy := filepath.Join(root, "fake_python")
		_ = os.WriteFile(fakePy, []byte("#!/bin/sh\n"), 0o755)
		tree.pythonSDK.Set(workspace.PythonInterpreter{Path: fakePy, Name: "Python 3.12", Valid: true})
		cfg, err := w.preparePythonConsoleLaunch(tree)
		consoleErr = err
		consoleEnv = cfg.Env
		plotShimDir = cfg.PlotShimDir
	})
	app.Settle()
	if plotShimDir != "" {
		defer os.RemoveAll(plotShimDir)
	}
	if consoleErr != nil {
		t.Fatalf("preparePythonConsoleLaunch: %v", consoleErr)
	}
	if !slices.Contains(consoleEnv, "DJANGO_SETTINGS_MODULE=demo.settings") {
		t.Fatalf("expected DJANGO_SETTINGS_MODULE=demo.settings in Python Console env, got %v", consoleEnv)
	}

	// 2. Verify Run Anything surfaces Django manage.py tasks
	app.Post(func() { w.showRunAnything() })
	app.WaitFor("id:run-anything", uiWait)
	app.Type("id:run-anything.query", "manage.py migrate")
	app.WaitFor(`id:run-anything.entries >> text:python manage.py migrate`, uiWait)
	app.Key("escape")
	app.WaitForGone("id:run-anything", uiWait)

	// 3. Verify Run/Debug Configuration forms for Django Server, FastAPI, Celery, Python Debug Server
	app.Post(func() { w.showRunConfig() })
	app.WaitFor("id:run-config-dialog", uiWait)

	// Add Python Debug Server (debug-only listen mode)
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "Python Debug Server")
	app.WaitFor("id:run-config.debugServer.form", uiWait)
	if !app.Find("id:run-config.run").Props.Disabled {
		t.Fatal("Run should be disabled for debug-only Python Debug Server")
	}
	if app.Find("id:run-config.debug").Props.Disabled {
		t.Fatal("Debug should be enabled for valid Python Debug Server")
	}

	// Add FastAPI / Uvicorn
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "FastAPI / Uvicorn")
	app.WaitFor("id:run-config.framework.app", uiWait)
	app.WaitFor("id:run-config.framework.port", uiWait)

	// Add Django Server
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "Django Server")
	app.WaitFor("id:run-config.django.settings", uiWait)

	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)

	// 4. Verify coverage.py JSON import into Coverage tool window
	app.Post(func() {
		w.loadCoverage(w.project.Get(), filepath.Join(root, "coverage.json"))
	})
	app.WaitFor("id:coverage-tool-window", uiWait)
	app.WaitFor("id:coverage.files", uiWait)

	// 5. Verify template breakpoint DAP mapping on Django/Flask debug launches
	var launch godebug.PythonLaunch
	var launchErr error
	app.Post(func() {
		tree := w.project.Get()
		w.breakpoints.Set(map[string]map[string][]int{
			tree.root.Path: {"templates/home.html": {0}},
		})
		launch, launchErr = w.buildPythonDebugLaunch(tree, goRunConfig{
			Name:                 "Django Server",
			TypeID:               "django-server",
			PythonTarget:         "manage.py",
			DjangoSettingsModule: "demo.settings",
			RemoteHost:           "127.0.0.1",
			RemotePort:           "8000",
			WorkingDirectory:     ".",
		}, godebug.Breakpoints{})
	})
	app.Settle()
	if launchErr != nil {
		t.Fatalf("buildPythonDebugLaunch(django-server): %v", launchErr)
	}
	if !launch.Django {
		t.Fatalf("expected launch.Django=true, got %+v", launch)
	}
	if !slices.Contains(launch.Arguments, "--noreload") {
		t.Fatalf("expected --noreload when debugging Django Server, got %v", launch.Arguments)
	}
}
