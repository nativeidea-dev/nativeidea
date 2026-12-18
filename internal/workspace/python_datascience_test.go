package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"testing"

	"golang.org/x/net/websocket"
)

func writePyDSFixture(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func sampleTestPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 56, G: 113, B: 225, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDjangoDetectionNavigationCompletionAndTypes(t *testing.T) {
	root := t.TempDir()
	writePyDSFixture(t, root, "manage.py", `#!/usr/bin/env python
import os
os.environ.setdefault("DJANGO_SETTINGS_MODULE", "mysite.settings")
`)
	writePyDSFixture(t, root, "mysite/settings.py", `INSTALLED_APPS = ['blog']
TEMPLATES = [{'DIRS': ['shared_templates']}]
`)
	writePyDSFixture(t, root, "blog/urls.py", `from django.urls import path
app_name = 'blog'
urlpatterns = [
    path('', views.index, name='index'),
    path('<int:pk>/', views.detail, name='detail'),
]
`)
	writePyDSFixture(t, root, "blog/models.py", `from django.db import models
class Post(models.Model):
    title = models.CharField(max_length=100)
`)
	writePyDSFixture(t, root, "blog/templates/blog/detail.html", `{% extends "base.html" %}
<a href="{% url 'blog:index' %}">Home</a>
`)
	writePyDSFixture(t, root, "shared_templates/base.html", `<html><body>{% block content %}{% endblock %}</body></html>`)
	writePyDSFixture(t, root, "blog/management/commands/seed_posts.py", `class Command: pass`)

	info := DetectDjangoProject(root)
	if info == nil {
		t.Fatal("expected Django project to be detected")
	}
	if info.ManagePy != "manage.py" || info.SettingsModule != "mysite.settings" || info.SettingsPath != "mysite/settings.py" {
		t.Fatalf("unexpected Django metadata: %+v", info)
	}
	if !info.HasModels {
		t.Fatal("expected HasModels=true")
	}
	if !slices.Contains(info.ManagementTasks, "runserver") || !slices.Contains(info.ManagementTasks, "seed_posts") {
		t.Fatalf("expected standard + custom manage.py tasks, got %v", info.ManagementTasks)
	}

	// Navigate from reverse("blog:detail") to blog/urls.py
	viewSrc := `from django.shortcuts import render
from django.urls import reverse

def show(request):
    url = reverse("blog:detail")
    return render(request, "blog/detail.html")
`
	revLocs := ResolvePythonFrameworkNavigation(root, "blog/views.py", viewSrc, Position{Line: 4, Column: 22})
	if len(revLocs) != 1 || revLocs[0].Path != "blog/urls.py" || revLocs[0].Start.Line != 4 {
		t.Fatalf("reverse() navigation = %+v, want blog/urls.py line 4", revLocs)
	}

	// Navigate from render(request, "blog/detail.html") to template file
	tplLocs := ResolvePythonFrameworkNavigation(root, "blog/views.py", viewSrc, Position{Line: 5, Column: 30})
	if len(tplLocs) != 1 || tplLocs[0].Path != "blog/templates/blog/detail.html" {
		t.Fatalf("render() navigation = %+v, want blog/templates/blog/detail.html", tplLocs)
	}

	// Complete URL names inside reverse("blog:")
	urlComps := CompletePythonFrameworkStrings(root, "blog/views.py", `url = reverse("blog:")`, Position{Line: 0, Column: 20})
	if len(urlComps) < 2 {
		t.Fatalf("expected >= 2 URL completions, got %+v", urlComps)
	}

	// Complete templates inside render(request, "blog/")
	tplComps := CompletePythonFrameworkStrings(root, "blog/views.py", `return render(request, "blog/")`, Position{Line: 0, Column: 29})
	if len(tplComps) != 1 || tplComps[0].Label != "blog/detail.html" {
		t.Fatalf("template completions = %+v", tplComps)
	}

	// Template breakpoint DAP mapping
	absTpl, isDjango, isJinja := PythonTemplateDAPMapping(root, "blog/templates/blog/detail.html", "django-server")
	if !strings.HasSuffix(absTpl, filepath.Join("blog", "templates", "blog", "detail.html")) || !isDjango || isJinja {
		t.Fatalf("unexpected template DAP mapping: abs=%q django=%v jinja=%v", absTpl, isDjango, isJinja)
	}

	// django-types package check
	spDir := filepath.Join(root, "site-packages")
	if DjangoHasTypesPackage([]string{spDir}) {
		t.Fatal("expected django-types to be absent initially")
	}
	writePyDSFixture(t, spDir, "django_types-0.19.1.dist-info/METADATA", "Name: django-types\nVersion: 0.19.1\n")
	if !DjangoHasTypesPackage([]string{spDir}) {
		t.Fatal("expected django-types to be detected once installed")
	}
}

func TestFlaskFastAPICeleryDetectionAndTemplateNavigation(t *testing.T) {
	root := t.TempDir()
	writePyDSFixture(t, root, "app.py", `from flask import Flask, render_template
app = Flask(__name__)
@app.route('/')
def home():
    return render_template("home.html")
`)
	writePyDSFixture(t, root, "templates/home.html", "<h1>Hello Flask</h1>")
	writePyDSFixture(t, root, "main.py", `from fastapi import FastAPI
api = FastAPI()
`)
	writePyDSFixture(t, root, "tasks.py", `from celery import Celery
worker = Celery('tasks')
`)

	fw := DetectPythonWebFrameworks(root)
	if fw.FlaskApp != "app:app" {
		t.Fatalf("FlaskApp = %q, want app:app", fw.FlaskApp)
	}
	if fw.FastAPIApp != "main:api" {
		t.Fatalf("FastAPIApp = %q, want main:api", fw.FastAPIApp)
	}
	if fw.CeleryApp != "tasks" {
		t.Fatalf("CeleryApp = %q, want tasks", fw.CeleryApp)
	}

	// Jinja2 render_template navigation
	appSrc, _ := os.ReadFile(filepath.Join(root, "app.py"))
	locs := ResolvePythonFrameworkNavigation(root, "app.py", string(appSrc), Position{Line: 4, Column: 32})
	if len(locs) != 1 || locs[0].Path != "templates/home.html" {
		t.Fatalf("render_template navigation = %+v, want templates/home.html", locs)
	}

	_, isDjango, isJinja := PythonTemplateDAPMapping(root, "templates/home.html", "flask")
	if isDjango || !isJinja {
		t.Fatalf("expected jinja=true for Flask template, got django=%v jinja=%v", isDjango, isJinja)
	}
}

func TestPytestFixturesDefinitionCompletionUsagesRenameAndCreateTest(t *testing.T) {
	root := t.TempDir()
	conftest := `import pytest

@pytest.fixture(scope="module")
def db_client():
    """Database client fixture."""
    return {"connected": True}
`
	testFile := `def test_query(db_client):
    assert db_client["connected"]
`
	writePyDSFixture(t, root, "conftest.py", conftest)
	writePyDSFixture(t, root, "tests/test_db.py", testFile)

	// 1. Go-to-definition from test parameter to conftest.py
	loc, ok := ResolvePytestFixtureDefinition(root, "tests/test_db.py", testFile, Position{Line: 0, Column: 18}, nil)
	if !ok || loc.Path != "conftest.py" || loc.Start.Line != 3 {
		t.Fatalf("fixture definition = (%+v, %v), want conftest.py line 3", loc, ok)
	}

	// 2. Completion inside test parameter list
	comps := CompletePytestFixtures(root, "tests/test_db.py", "def test_new(db_)", Position{Line: 0, Column: 16}, nil)
	if len(comps) == 0 || comps[0].Name != "db_client" {
		t.Fatalf("fixture completions = %+v, want db_client", comps)
	}

	// 3. Find Usages across conftest.py and tests/test_db.py
	usages, fxName, found := FindPytestFixtureUsages(root, "conftest.py", conftest, Position{Line: 3, Column: 6}, nil)
	if !found || fxName != "db_client" || len(usages) != 2 {
		t.Fatalf("fixture usages = (%+v, %q, %v), want 2 usages", usages, fxName, found)
	}

	// 4. Multi-file fixture rename (def + param + body usage)
	edits, oldName, ok := PlanPytestFixtureRename(root, "conftest.py", conftest, Position{Line: 3, Column: 6}, "pg_client", nil)
	if !ok || oldName != "db_client" || len(edits) != 2 {
		t.Fatalf("fixture rename = (%+v, %q, %v), want edits across 2 files", edits, oldName, ok)
	}
	for _, fe := range edits {
		raw, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(fe.Path)))
		updated, err := ApplyTextEdits(string(raw), fe.Edits)
		if err != nil {
			t.Fatalf("ApplyTextEdits(%s): %v", fe.Path, err)
		}
		if strings.Contains(updated, "db_client") || !strings.Contains(updated, "pg_client") {
			t.Fatalf("unexpected renamed file %s:\n%s", fe.Path, updated)
		}
	}

	// 5. Create Test stub generation
	writePyDSFixture(t, root, "pkg/calc.py", "def multiply(a, b):\n    return a * b\n")
	if err := os.MkdirAll(filepath.Join(root, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	stub, err := GeneratePytestStub(root, "pkg/calc.py", "def multiply(a, b):\n    return a * b\n", 0, "", "")
	if err != nil {
		t.Fatalf("GeneratePytestStub: %v", err)
	}
	if stub.TestRelPath != "tests/test_calc.py" || !strings.Contains(stub.StubCode, "from pkg.calc import multiply") || !strings.Contains(stub.StubCode, "def test_multiply():") {
		t.Fatalf("unexpected pytest stub: %+v", stub)
	}
}

func TestPytestParametrizedGroupingAndDoctestDetection(t *testing.T) {
	var events []GoEvent
	parser := NewPythonTestParser(PythonTestRunnerPytest, func(ev GoEvent) {
		events = append(events, ev)
	})
	parser.FeedLine("tests/test_math.py::test_add[1-2] PASSED [ 50%]\n", GoStdout)
	parser.FeedLine("tests/test_math.py::test_add[3-4] FAILED [100%]\n", GoStdout)
	parser.FeedLine("tests/test_math.py::TestMath::test_mul[a] PASSED [100%]\n", GoStdout)
	parser.Finish()

	var seenTests []string
	for _, ev := range events {
		if ev.Action == "pass" || ev.Action == "fail" {
			seenTests = append(seenTests, ev.Package+"|"+ev.Test+"|"+ev.Action)
		}
	}
	want := []string{
		"tests/test_math.py|test_add/[1-2]|pass",
		"tests/test_math.py|test_add/[3-4]|fail",
		"tests/test_math.py|TestMath/test_mul/[a]|pass",
	}
	if !slices.Equal(seenTests, want) {
		t.Fatalf("parametrized test events = %v, want %v", seenTests, want)
	}

	// Doctest target detection
	src := `def square(x):
    """
    >>> square(3)
    9
    """
    return x * x
`
	targets := FindPythonRunnableTargets("math_utils.py", src)
	if len(targets) != 1 || targets[0].Kind != PythonRunnableDoctest || targets[0].Name != "square" || targets[0].Line != 0 {
		t.Fatalf("doctest targets = %+v", targets)
	}
}

func TestCoveragePyJSONAndCoberturaXMLImport(t *testing.T) {
	root := t.TempDir()
	writePyDSFixture(t, root, "pkg/app.py", "def f(x):\n    if x > 0:\n        return 1\n    return -1\n")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. coverage.py JSON
	jsonPath := writePyDSFixture(t, root, "coverage.json", `{
  "meta": {"version": "7.6.0"},
  "files": {
    "pkg/app.py": {
      "executed_lines": [1, 2, 3],
      "missing_lines": [4],
      "executed_branches": [[2, 3]],
      "missing_branches": [[2, 4]]
    }
  }
}`)
	jsonReport, err := folder.ReadCoverage(context.Background(), jsonPath)
	if err != nil {
		t.Fatalf("ReadCoverage(json): %v", err)
	}
	fJSON := jsonReport["pkg/app.py"]
	if fJSON == nil || fJSON.Covered != 3 || len(fJSON.Lines) != 4 || fJSON.Lines[4] || fJSON.Branches != 2 || fJSON.CoveredBranches != 1 {
		t.Fatalf("unexpected coverage.py JSON report: %+v", fJSON)
	}

	// 2. Cobertura XML
	xmlPath := writePyDSFixture(t, root, "coverage.xml", `<?xml version="1.0" ?>
<coverage version="7.6.0" line-rate="0.75" branch-rate="0.5">
  <packages>
    <package name="pkg">
      <classes>
        <class name="app.py" filename="pkg/app.py">
          <lines>
            <line number="1" hits="1"/>
            <line number="2" hits="1" branch="true" condition-coverage="50% (1/2)"/>
            <line number="3" hits="1"/>
            <line number="4" hits="0"/>
          </lines>
        </class>
      </classes>
    </package>
  </packages>
</coverage>`)
	xmlReport, err := folder.ReadCoverage(context.Background(), xmlPath)
	if err != nil {
		t.Fatalf("ReadCoverage(xml): %v", err)
	}
	fXML := xmlReport["pkg/app.py"]
	if fXML == nil || fXML.Covered != 3 || len(fXML.Lines) != 4 || fXML.Lines[4] || fXML.Branches != 2 || fXML.CoveredBranches != 1 {
		t.Fatalf("unexpected Cobertura XML report: %+v", fXML)
	}
}

func TestPythonChangeSignatureMoveRenameCommentsAndAutoImport(t *testing.T) {
	root := t.TempDir()
	libSrc := `def greet(first: str, second: str = "world") -> str:
    return first + second
`
	callerSrc := `from lib import greet

# greet is called below
msg = "calling greet now"
res = greet("hi", "there")
`
	writePyDSFixture(t, root, "lib.py", libSrc)
	writePyDSFixture(t, root, "caller.py", callerSrc)

	// 1. Change Signature: swap params and add default param
	oldSig, ok := ParsePythonFunctionSignatureAt(libSrc, 0)
	if !ok || oldSig.Name != "greet" || len(oldSig.Params) != 2 {
		t.Fatalf("ParsePythonFunctionSignatureAt = (%+v, %v)", oldSig, ok)
	}
	newSig := oldSig
	newSig.Params = []PythonParamSpec{
		{Name: "second", OrigName: "second", Annotation: "str"},
		{Name: "first", OrigName: "first", Annotation: "str"},
		{Name: "loud", Annotation: "bool", Default: "False"},
	}
	edits, err := PlanPythonChangeSignature(context.Background(), root, "", false, "lib.py", libSrc, oldSig, newSig, nil)
	if err != nil || len(edits) != 2 {
		t.Fatalf("PlanPythonChangeSignature = (%+v, %v)", edits, err)
	}
	for _, fe := range edits {
		raw, _ := os.ReadFile(filepath.Join(root, fe.Path))
		updated, err := ApplyTextEdits(string(raw), fe.Edits)
		if err != nil {
			t.Fatal(err)
		}
		if fe.Path == "lib.py" && !strings.Contains(updated, "def greet(second: str, first: str, loud: bool = False) -> str:") {
			t.Fatalf("unexpected updated lib.py:\n%s", updated)
		}
		if fe.Path == "caller.py" && !strings.Contains(updated, `res = greet("there", "hi", False)`) {
			t.Fatalf("unexpected updated caller.py:\n%s", updated)
		}
	}

	// 2. Rename in comments and strings
	csEdits := FindPythonCommentAndStringOccurrences(root, "greet", "salute", nil)
	if len(csEdits) != 1 || csEdits[0].Path != "caller.py" || len(csEdits[0].Edits) != 2 {
		t.Fatalf("comment/string edits = %+v, want 2 edits in caller.py", csEdits)
	}

	// 3. Move Symbol
	writePyDSFixture(t, root, "helpers.py", "")
	sym, moveEdits, err := PlanPythonMoveSymbol(context.Background(), root, "", false, "lib.py", libSrc, "helpers.py", "", 0, nil)
	if err != nil || sym != "greet" || len(moveEdits) < 3 {
		t.Fatalf("PlanPythonMoveSymbol = (%q, %+v, %v)", sym, moveEdits, err)
	}
	for _, fe := range moveEdits {
		raw, _ := os.ReadFile(filepath.Join(root, fe.Path))
		updated, err := ApplyTextEdits(string(raw), fe.Edits)
		if err != nil {
			t.Fatal(err)
		}
		if fe.Path == "helpers.py" && !strings.Contains(updated, "def greet(") {
			t.Fatalf("expected greet moved into helpers.py, got:\n%s", updated)
		}
		if fe.Path == "caller.py" && !strings.Contains(updated, "from helpers import greet") {
			t.Fatalf("expected caller.py import updated, got:\n%s", updated)
		}
	}

	// 4. Auto-import from .dist-info package + stdlib
	spDir := filepath.Join(root, "site-packages")
	writePyDSFixture(t, spDir, "pandas-2.2.0.dist-info/top_level.txt", "pandas\n")
	writePyDSFixture(t, spDir, "pandas/__init__.py", "class DataFrame:\n    pass\n")
	code := "df = DataFrame()\n"
	cands := PythonAutoImportCandidates(root, []string{spDir}, "analysis.py", code, Position{Line: 0, Column: 8})
	if len(cands) == 0 || cands[0].ImportStmt != "from pandas import DataFrame" {
		t.Fatalf("auto-import candidates = %+v, want from pandas import DataFrame", cands)
	}
	ins := ComputePythonImportInsertion(code, cands[0].ImportStmt)
	withImport, err := ApplyTextEdits(code, []TextEdit{ins})
	if err != nil || !strings.HasPrefix(withImport, "from pandas import DataFrame\n") {
		t.Fatalf("unexpected code after import insertion:\n%s (err=%v)", withImport, err)
	}
}

func TestCondaCommandsVenvOptionsVCSInstallAndPlotsModel(t *testing.T) {
	// 1. Conda command builders
	createSpec, err := BuildCondaCreateCommand(CondaCreateOptions{
		CondaExecutable: "/opt/conda/bin/conda",
		EnvName:         "ds312",
		PythonVersion:   "3.12",
		Packages:        []string{"numpy"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCreate := []string{"create", "-y", "-n", "ds312", "python=3.12", "numpy"}
	if !slices.Equal(createSpec.Args, wantCreate) {
		t.Fatalf("conda create args = %v, want %v", createSpec.Args, wantCreate)
	}

	instSpec, err := BuildCondaInstallCommand("/opt/conda/bin/conda", "/opt/conda/envs/ds312", "scipy")
	if err != nil || !slices.Equal(instSpec.Args, []string{"install", "-y", "-p", filepath.Clean("/opt/conda/envs/ds312"), "scipy"}) {
		t.Fatalf("conda install = (%+v, %v)", instSpec, err)
	}
	rmSpec, err := BuildCondaUninstallCommand("/opt/conda/bin/conda", "/opt/conda/envs/ds312", "scipy")
	if err != nil || !slices.Equal(rmSpec.Args, []string{"remove", "-y", "-p", filepath.Clean("/opt/conda/envs/ds312"), "scipy"}) {
		t.Fatalf("conda remove = (%+v, %v)", rmSpec, err)
	}
	listSpec, err := BuildCondaListCommand("/opt/conda/bin/conda", "/opt/conda/envs/ds312")
	if err != nil || !slices.Equal(listSpec.Args, []string{"list", "-p", filepath.Clean("/opt/conda/envs/ds312"), "--json"}) {
		t.Fatalf("conda list = (%+v, %v)", listSpec, err)
	}
	pkgs, err := ParseCondaListJSON([]byte(`[{"name":"numpy","version":"2.1.0","channel":"conda-forge"}]`), "/opt/conda/envs/ds312")
	if err != nil || len(pkgs) != 1 || pkgs[0].Name != "numpy" || pkgs[0].Summary != "conda:conda-forge" {
		t.Fatalf("ParseCondaListJSON = (%+v, %v)", pkgs, err)
	}

	// 2. Conda activation in BuildPythonEnvironment
	condaRoot := filepath.Join(t.TempDir(), "myconda")
	if err := os.MkdirAll(filepath.Join(condaRoot, "conda-meta"), 0o755); err != nil {
		t.Fatal(err)
	}
	pyBin := filepath.Join(condaRoot, "bin", "python")
	env := BuildPythonEnvironment([]string{"PATH=/usr/bin"}, "", pyBin, condaRoot, nil, nil)
	if !slices.Contains(env, "CONDA_PREFIX="+condaRoot) || !slices.Contains(env, "CONDA_DEFAULT_ENV=myconda") {
		t.Fatalf("expected Conda activation env vars, got %v", env)
	}

	// 3. Virtualenv --system-site-packages args
	venvArgs := BuildPythonVenvArgs(CreatePythonVenvOptions{TargetDir: "/tmp/myvenv", SystemSitePackages: true})
	if !slices.Equal(venvArgs, []string{"-m", "venv", "--system-site-packages", filepath.Clean("/tmp/myvenv")}) {
		t.Fatalf("venv args = %v", venvArgs)
	}

	// 4. VCS URL & local directory editable pip install args
	vcsPip, _, err := BuildPythonPackageInstallArgs("/usr/bin/python3", PythonPackageInstallOptions{
		Spec: "git+https://github.com/example/pkg.git@main",
	})
	if err != nil || !slices.Equal(vcsPip, []string{"-m", "pip", "install", "git+https://github.com/example/pkg.git@main"}) {
		t.Fatalf("VCS pip args = (%v, %v)", vcsPip, err)
	}
	localPip, _, err := BuildPythonPackageInstallArgs("/usr/bin/python3", PythonPackageInstallOptions{
		Spec:     "./local-pkg",
		Editable: true,
	})
	if err != nil || !slices.Equal(localPip, []string{"-m", "pip", "install", "-e", "./local-pkg"}) {
		t.Fatalf("local editable pip args = (%v, %v)", localPip, err)
	}

	// 5. Plots capture shim + marker parsing + PNG load
	shimDir, plotsDir, err := PreparePlotCaptureDir()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(shimDir)
	pngPath := filepath.Join(plotsDir, "plot_1.png")
	if err := os.WriteFile(pngPath, sampleTestPNGBytes(t, 12, 8), 0o644); err != nil {
		t.Fatal(err)
	}
	parsedPath, parsedTitle, ok := ParsePlotMarkerLine(PlotMarkerPrefix + pngPath + "|Loss Curve\n")
	if !ok || parsedPath != pngPath || parsedTitle != "Loss Curve" {
		t.Fatalf("ParsePlotMarkerLine = (%q, %q, %v)", parsedPath, parsedTitle, ok)
	}
	fig, err := LoadPlotFigureFromFile(parsedPath, parsedTitle, "train.py")
	if err != nil || fig.Format != "png" || len(fig.Data) == 0 || fig.Title != "Loss Curve" {
		t.Fatalf("LoadPlotFigureFromFile = (%+v, %v)", fig, err)
	}
}

func TestJupyterRoundTripAndRemoteServerDAPClient(t *testing.T) {
	// 1. Lossless .ipynb <-> .py (# %%) round-trip
	orig := JupyterNotebook{
		NBFormat:      4,
		NBFormatMinor: 5,
		Cells: []JupyterCell{
			{ID: "c1", CellType: "markdown", Source: "# Analysis\nFirst section"},
			{ID: "c2", CellType: "code", Source: "x = 42\nprint(x * 2)"},
			{ID: "c3", CellType: "raw", Source: "raw metadata line"},
		},
	}
	pyScript := NotebookToPythonScript(orig)
	if !strings.Contains(pyScript, "# %% [markdown]") || !strings.Contains(pyScript, "# %%") || !strings.Contains(pyScript, "# %% [raw]") {
		t.Fatalf("unexpected converted python script:\n%s", pyScript)
	}
	roundTripped := PythonScriptToNotebook(pyScript)
	if len(roundTripped.Cells) != 3 {
		t.Fatalf("round-trip cell count = %d, want 3", len(roundTripped.Cells))
	}
	for i := range orig.Cells {
		if roundTripped.Cells[i].CellType != orig.Cells[i].CellType || roundTripped.Cells[i].Source != orig.Cells[i].Source {
			t.Fatalf("cell %d mismatch: got (%q, %q), want (%q, %q)", i, roundTripped.Cells[i].CellType, roundTripped.Cells[i].Source, orig.Cells[i].CellType, orig.Cells[i].Source)
		}
	}

	// Extract plot from notebook display_data
	pngB64 := base64.StdEncoding.EncodeToString(sampleTestPNGBytes(t, 10, 10))
	orig.Cells[1].Outputs = []JupyterOutput{{
		OutputType: "display_data",
		Data:       map[string]string{"image/png": pngB64},
	}}
	nbPlots := ExtractNotebookPlotFigures(orig, "demo.ipynb")
	if len(nbPlots) != 1 || nbPlots[0].Format != "png" {
		t.Fatalf("ExtractNotebookPlotFigures = %+v", nbPlots)
	}

	// 2. Mock remote Jupyter Server HTTP + WebSocket (ExecuteCell + InspectVariables + Debug Cell DAP debug_request)
	const wantToken = "secret-token-123"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/kernels", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token "+wantToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(JupyterKernelInfo{ID: "kern-1", Name: "python3", ExecutionState: "idle"})
			return
		}
		_ = json.NewEncoder(w).Encode([]JupyterKernelInfo{{ID: "kern-1", Name: "python3", ExecutionState: "idle"}})
	})
	mux.Handle("/api/kernels/kern-1/channels", websocket.Handler(func(ws *websocket.Conn) {
		var req JupyterWireMessage
		if err := websocket.JSON.Receive(ws, &req); err != nil {
			return
		}
		switch req.Header.MsgType {
		case "execute_request":
			code, _ := req.Content["code"].(string)
			outText := "84\n"
			if strings.Contains(code, "__NATIVEIDEA_VARS__") {
				outText = `__NATIVEIDEA_VARS__:[{"name":"df","type":"DataFrame","shape":"(100, 4)","size":"100","value":"<DataFrame>"}]` + "\n"
			}
			_ = websocket.JSON.Send(ws, JupyterWireMessage{
				Channel:      "iopub",
				Header:       JupyterWireHeader{MsgID: "m1", MsgType: "stream"},
				ParentHeader: &req.Header,
				Content:      map[string]any{"name": "stdout", "text": outText},
			})
			_ = websocket.JSON.Send(ws, JupyterWireMessage{
				Channel:      "shell",
				Header:       JupyterWireHeader{MsgID: "m2", MsgType: "execute_reply"},
				ParentHeader: &req.Header,
				Content:      map[string]any{"status": "ok", "execution_count": 1},
			})
		case "debug_request":
			cmd, _ := req.Content["command"].(string)
			body := map[string]any{}
			if cmd == "dumpCell" {
				body["sourcePath"] = "/tmp/ipykernel_1/12345.py"
			}
			_ = websocket.JSON.Send(ws, JupyterWireMessage{
				Channel:      "control",
				Header:       JupyterWireHeader{MsgID: "d1", MsgType: "debug_reply"},
				ParentHeader: &req.Header,
				Content:      map[string]any{"type": "response", "command": cmd, "success": true, "body": body},
			})
		}
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, err := NewJupyterClient(JupyterServerConfig{URL: srv.URL, Token: wantToken})
	if err != nil {
		t.Fatal(err)
	}
	kernels, err := client.ListKernels(context.Background())
	if err != nil || len(kernels) != 1 || kernels[0].ID != "kern-1" {
		t.Fatalf("ListKernels = (%+v, %v)", kernels, err)
	}
	outputs, count, err := client.ExecuteCell(context.Background(), "kern-1", "print(42*2)")
	if err != nil || count != 1 || len(outputs) != 1 || strings.TrimSpace(outputs[0].Text) != "84" {
		t.Fatalf("ExecuteCell = (%+v, %d, %v)", outputs, count, err)
	}
	vars, err := client.InspectVariables(context.Background(), "kern-1")
	if err != nil || len(vars) != 1 || vars[0].Name != "df" || vars[0].Shape != "(100, 4)" {
		t.Fatalf("InspectVariables = (%+v, %v)", vars, err)
	}
	dumpReply, err := client.SendDebugRequest(context.Background(), "kern-1", 2, "dumpCell", map[string]any{"code": "x = 1"})
	if err != nil {
		t.Fatalf("SendDebugRequest(dumpCell): %v", err)
	}
	if body, ok := dumpReply["body"].(map[string]any); !ok || body["sourcePath"] != "/tmp/ipykernel_1/12345.py" {
		t.Fatalf("unexpected debug_reply body: %+v", dumpReply)
	}
}
