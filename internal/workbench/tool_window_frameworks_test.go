package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func createMultiFrameworkFixture(t *testing.T) (root, stubPath, logPath string) {
	t.Helper()
	root = t.TempDir()
	binDir := t.TempDir()
	logPath = filepath.Join(t.TempDir(), "framework-runner.log")
	stubPath = filepath.Join(binDir, "stub-runner.sh")
	script := "#!/bin/sh\n" +
		"printf 'RAILS_ENV=%s\\n' \"$RAILS_ENV\" >> '" + logPath + "'\n" +
		"for arg in \"$@\"; do printf '<%s>\\n' \"$arg\" >> '" + logPath + "'; done\n" +
		"printf 'framework-stub-ran:%s\\n' \"$*\"\n"
	if err := os.WriteFile(stubPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	// Web
	writeSearchFixture(t, root, "package.json", `{
  "name": "fw-demo",
  "scripts": {
    "dev": "vite"
  },
  "dependencies": {
    "react": "^19.0.0"
  },
  "devDependencies": {
    "vite": "^6.0.0"
  }
}
`)
	writeSearchFixture(t, root, "vite.config.ts", "export default {}\n")
	writeSearchFixture(t, root, "index.html", "<!doctype html><html><body></body></html>\n")

	// Cucumber
	writeSearchFixture(t, root, "features/checkout.feature", `@smoke
Feature: Checkout flow

  @fast
  Scenario: Complete purchase
    Given a cart with 2 items
    When the customer pays
    Then an order confirmation is shown
`)
	writeSearchFixture(t, root, "features/step_definitions/checkout_steps.rb", "Given('a cart with 2 items') {}\n")

	// Rails
	writeSearchFixture(t, root, "Gemfile", "gem 'rails', '~> 8.0'\n")
	writeSearchFixture(t, root, "bin/rails", "#!/bin/sh\n")
	writeSearchFixture(t, root, "config/routes.rb", `Rails.application.routes.draw do
  root "home#index"
  get "/health", to: "health#show"
end
`)
	writeSearchFixture(t, root, "app/controllers/orders_controller.rb", "class OrdersController < ApplicationController\n  def index\n  end\nend\n")
	writeSearchFixture(t, root, "app/models/order.rb", "class Order < ApplicationRecord\n  has_many :items\nend\n")

	// Thymeleaf
	writeSearchFixture(t, root, "pom.xml", "<project><dependencies><dependency><artifactId>spring-boot-starter-thymeleaf</artifactId></dependency></dependencies></project>\n")
	writeSearchFixture(t, root, "src/main/resources/templates/fragments/header.html", `<!doctype html>
<html xmlns:th="http://www.thymeleaf.org">
<body>
  <header th:fragment="navbar(title)">
    <span th:text="${title}">Shop</span>
  </header>
</body>
</html>
`)
	writeSearchFixture(t, root, "src/main/resources/templates/home.html", `<!doctype html>
<html xmlns:th="http://www.thymeleaf.org">
<body>
  <div th:replace="~{fragments/header :: navbar('Shop')}"></div>
  <p th:text="${user.name}">Guest</p>
</body>
</html>
`)
	return root, stubPath, logPath
}

func TestFrameworksToolWindowHiddenOnPlainGoProject(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/plain\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitUntil(uiWait, func() bool {
		tree := w.project.Get()
		return tree != nil && !tree.frameworks.discovering.Get()
	})
	if app.Exists("id:frameworks.toggle") {
		t.Fatal("Frameworks stripe button should be hidden on a plain Go project")
	}
	if app.Exists("id:frameworks-tool-window") {
		t.Fatal("Frameworks tool window should not be open on a plain Go project")
	}
	app.Press("id:toolwindow.more")
	app.WaitFor("id:"+popupMenuID, uiWait)
	if app.Exists("id:" + popupMenuID + " >> text:Frameworks") {
		t.Fatal("Frameworks should not appear in More Tool Windows on a plain Go project")
	}
	app.Key("Escape")
}

func TestFrameworksToolWindowNavigationAndTrustedExecution(t *testing.T) {
	root, stubPath, logPath := createMultiFrameworkFixture(t)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		settings := defaultFrameworkSettingsStore()
		settings.Global.Web.PackageManagerBin = stubPath
		settings.Global.Cucumber.RunnerCommand = stubPath
		settings.Global.Cucumber.TagsFilter = "@smoke"
		settings.Global.Rails.RunnerCommand = stubPath
		settings.Global.Rails.Environment = "test"
		if err := w.frameworkPreferences.Set(settings); err != nil {
			t.Fatal(err)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	// Stripe button appears automatically once frameworks are detected.
	app.WaitFor("id:right-tool-stripe >> id:frameworks.toggle", uiWait)
	app.Press("id:frameworks.toggle")
	app.WaitFor("id:frameworks-tool-window", uiWait)
	app.WaitFor("id:frameworks-tree >> text:Scenario: Complete purchase", uiWait)
	app.WaitFor("id:frameworks-tree >> text:GET /health → health#show", uiWait)
	app.WaitFor("id:frameworks-tree >> text:th:replace ~{fragments/header :: navbar('Shop')}", uiWait)

	// Jump to resolved Thymeleaf fragment target (fragments/header.html line 3) before bottom Run dock shrinks tree height.
	app.DoublePress("id:frameworks-tree >> text:th:replace ~{fragments/header :: navbar('Shop')}")
	app.WaitFor("id:document-editor >> text:th:fragment=\"navbar(title)\"", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && strings.HasSuffix(tab.path.Get(), "header.html") && tab.caret.Get().Line == 3
	})

	// Jump to Rails route line (0-based line 2 -> get "/health", to: "health#show").
	app.DoublePress("id:frameworks-tree >> text:GET /health → health#show")
	app.WaitFor("id:document-editor >> text:health#show", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && strings.HasSuffix(tab.path.Get(), "routes.rb") && tab.caret.Get().Line == 2
	})

	// Jump to Cucumber scenario line (0-based line 4 -> Scenario: Complete purchase).
	app.DoublePress("id:frameworks-tree >> text:Scenario: Complete purchase")
	app.WaitFor("id:document-editor >> text:Scenario: Complete purchase", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && strings.HasSuffix(tab.path.Get(), "checkout.feature") && tab.caret.Get().Line == 4
	})

	// Run selected Cucumber scenario in trusted mode.
	app.Press("id:frameworks.run-selected")
	app.WaitFor("id:run-output >> text:framework-stub-ran:", executionWait)

	// Run Rails routes command via toolbar button.
	app.Press("id:frameworks.rails.routes")
	app.WaitUntil(executionWait, func() bool {
		data, err := os.ReadFile(logPath)
		return err == nil && strings.Contains(string(data), "<routes>") && strings.Contains(string(data), "RAILS_ENV=test")
	})

	// Select and run Web script.
	app.Press("id:frameworks-tree >> text:dev — vite")
	app.Press("id:frameworks.run-selected")
	app.WaitUntil(executionWait, func() bool {
		data, err := os.ReadFile(logPath)
		return err == nil && strings.Contains(string(data), "<run>") && strings.Contains(string(data), "<dev>")
	})

	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<--tags>", "<@smoke>", "<features/checkout.feature:5>",
		"RAILS_ENV=test", "<routes>",
		"<run>", "<dev>",
	} {
		if !strings.Contains(string(rawLog), want) {
			t.Errorf("runner log missing %q:\n%s", want, rawLog)
		}
	}
}

func TestFrameworksToolWindowRestrictedModeBlocksExecution(t *testing.T) {
	root, stubPath, logPath := createMultiFrameworkFixture(t)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		settings := defaultFrameworkSettingsStore()
		settings.Global.Web.PackageManagerBin = stubPath
		settings.Global.Cucumber.RunnerCommand = stubPath
		settings.Global.Rails.RunnerCommand = stubPath
		if err := w.frameworkPreferences.Set(settings); err != nil {
			t.Fatal(err)
		}
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	// Open the fixture project in Restricted Mode through the trust dialog.
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	// Read-only detection & navigation MUST work in Restricted Mode.
	app.WaitFor("id:right-tool-stripe >> id:frameworks.toggle", uiWait)
	app.Press("id:frameworks.toggle")
	app.WaitFor("id:frameworks-tool-window", uiWait)
	app.WaitFor("id:frameworks-tree >> text:Scenario: Complete purchase", uiWait)

	app.DoublePress("id:frameworks-tree >> text:Scenario: Complete purchase")
	app.WaitFor("id:document-editor >> text:Scenario: Complete purchase", uiWait)

	// Executing Cucumber scenario MUST be blocked by RequireTrust.
	app.Press("id:frameworks.run-selected")
	app.WaitFor("id:frameworks-status", uiWait)
	if got := app.Find("id:frameworks-status").Text; !strings.Contains(got, "Trust this project") {
		t.Fatalf("frameworks-status = %q, want trust warning", got)
	}

	// Executing Rails routes MUST be blocked by RequireTrust.
	app.Press("id:frameworks.rails.routes")
	app.WaitFor("id:frameworks-status", uiWait)
	if got := app.Find("id:frameworks-status").Text; !strings.Contains(got, "Trust this project") {
		t.Fatalf("frameworks-status after Rails routes = %q, want trust warning", got)
	}

	if app.Exists("id:run-output") {
		t.Fatal("Run output opened despite Restricted Mode")
	}
	if _, err := os.Stat(logPath); err == nil {
		t.Fatal("stub framework runner executed in Restricted Mode")
	}
	if err := w.project.Get().root.RequireTrust(); err != workspace.ErrRestricted {
		t.Fatalf("expected ErrRestricted on restricted project root, got %v", err)
	}
}
