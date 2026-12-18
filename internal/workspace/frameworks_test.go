package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFrameworkFixtureFile(t *testing.T, root, rel, content string) string {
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

func writeFrameworkStubScript(t *testing.T, dir, name, logPath string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, name)
	script := "#!/bin/sh\n" +
		"printf 'PWD=%s\\n' \"$PWD\" >> " + singleQuoteShell(logPath) + "\n" +
		"printf 'RAILS_ENV=%s\\n' \"$RAILS_ENV\" >> " + singleQuoteShell(logPath) + "\n" +
		"printf 'PORT=%s\\n' \"$PORT\" >> " + singleQuoteShell(logPath) + "\n" +
		"for arg in \"$@\"; do printf '<%s>\\n' \"$arg\" >> " + singleQuoteShell(logPath) + "; done\n" +
		"printf 'stub-ok:%s\\n' \"$*\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func singleQuoteShell(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func TestFrameworkDetectionPlainGoProjectEmpty(t *testing.T) {
	dir := t.TempDir()
	writeFrameworkFixtureFile(t, dir, "go.mod", "module example.com/plain\n\ngo 1.24\n")
	writeFrameworkFixtureFile(t, dir, "main.go", "package main\nfunc main() {}\n")

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)

	snap, err := folder.DiscoverFrameworks(context.Background(), DefaultFrameworkSettings())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Any() {
		t.Fatalf("expected no frameworks on plain Go project, got %v", snap.DetectedNames())
	}
}

func TestFrameworkDetectionWebCucumberRailsThymeleafInRestrictedMode(t *testing.T) {
	dir := t.TempDir()

	// Web (Vite + React + HTML/CSS + scripts + asset root)
	writeFrameworkFixtureFile(t, dir, "package.json", `{
  "name": "demo-web",
  "packageManager": "pnpm@9.0.0",
  "scripts": {
    "dev": "vite",
    "build": "vite build"
  },
  "dependencies": {
    "react": "^19.0.0"
  },
  "devDependencies": {
    "vite": "^6.0.0"
  }
}
`)
	writeFrameworkFixtureFile(t, dir, "vite.config.ts", "export default {}\n")
	writeFrameworkFixtureFile(t, dir, "index.html", "<!doctype html><html><body><div id=\"root\"></div></body></html>\n")
	writeFrameworkFixtureFile(t, dir, "src/main.tsx", "console.log('hi')\n")
	writeFrameworkFixtureFile(t, dir, "public/logo.svg", "<svg/>\n")

	// Cucumber (.feature + step definitions)
	writeFrameworkFixtureFile(t, dir, "features/checkout.feature", `@smoke
Feature: Checkout flow

  @fast
  Scenario: Complete purchase
    Given a cart with 2 items
    When the customer pays
    Then an order confirmation is shown

  Scenario Outline: Apply coupon
    Given coupon <code>
    Then discount is <pct>
`)
	writeFrameworkFixtureFile(t, dir, "features/step_definitions/checkout_steps.rb", `Given('a cart with 2 items') do
  @cart = 2
end
When("the customer pays") do
  @paid = true
end
`)

	// Ruby on Rails
	writeFrameworkFixtureFile(t, dir, "Gemfile", "source 'https://rubygems.org'\ngem 'rails', '~> 8.0.0'\n")
	writeFrameworkFixtureFile(t, dir, "bin/rails", "#!/usr/bin/env ruby\n")
	writeFrameworkFixtureFile(t, dir, "config/routes.rb", `Rails.application.routes.draw do
  root "home#index"
  get "/health", to: "health#show"
  namespace :api do
    resources :orders
  end
end
`)
	writeFrameworkFixtureFile(t, dir, "app/controllers/orders_controller.rb", `class OrdersController < ApplicationController
  def index
  end

  def create
  end

  private

  def order_params
  end
end
`)
	writeFrameworkFixtureFile(t, dir, "app/models/order.rb", `class Order < ApplicationRecord
  belongs_to :customer
  has_many :line_items
end
`)
	writeFrameworkFixtureFile(t, dir, "db/migrate/20260101120000_create_orders.rb", `class CreateOrders < ActiveRecord::Migration[8.0]
  def change
  end
end
`)

	// Thymeleaf
	writeFrameworkFixtureFile(t, dir, "pom.xml", `<project><dependencies><dependency><artifactId>spring-boot-starter-thymeleaf</artifactId></dependency></dependencies></project>`)
	writeFrameworkFixtureFile(t, dir, "src/main/resources/templates/fragments/header.html", `<!doctype html>
<html xmlns:th="http://www.thymeleaf.org">
<body>
  <header th:fragment="navbar(title)">
    <span th:text="${title}">App</span>
  </header>
</body>
</html>
`)
	writeFrameworkFixtureFile(t, dir, "src/main/resources/templates/home.html", `<!doctype html>
<html xmlns:th="http://www.thymeleaf.org">
<body>
  <div th:replace="~{fragments/header :: navbar('Shop')}"></div>
  <div th:insert="~{fragments/header :: missingFrag}"></div>
  <p th:text="${user.name}">Guest</p>
  <p th:text="${unclosed">Broken</p>
</body>
</html>
`)

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Discovery MUST succeed in Restricted Mode without executing anything.
	folder.SetRestricted(true)

	settings := DefaultFrameworkSettings()
	settings.Web.TemplateRoots = "custom_assets"
	snap, err := folder.DiscoverFrameworks(context.Background(), settings)
	if err != nil {
		t.Fatalf("DiscoverFrameworks failed in restricted mode: %v", err)
	}
	wantNames := []string{"Web", "Cucumber", "Rails", "Thymeleaf"}
	if !slices.Equal(snap.DetectedNames(), wantNames) {
		t.Fatalf("DetectedNames = %v, want %v", snap.DetectedNames(), wantNames)
	}

	// Verify Web facet.
	if snap.Web.PackageManager != "pnpm" {
		t.Errorf("Web.PackageManager = %q, want pnpm", snap.Web.PackageManager)
	}
	if !slices.Contains(snap.Web.Frameworks, "React") || !slices.Contains(snap.Web.Frameworks, "Vite") {
		t.Errorf("Web.Frameworks = %v, want React and Vite", snap.Web.Frameworks)
	}
	if len(snap.Web.Scripts) != 2 || snap.Web.Scripts[1].Name != "dev" || snap.Web.Scripts[1].Line != 4 {
		t.Errorf("Web.Scripts = %+v", snap.Web.Scripts)
	}
	if !slices.Contains(snap.Web.AssetRoots, "public") || !slices.Contains(snap.Web.AssetRoots, "custom_assets") {
		t.Errorf("Web.AssetRoots = %v", snap.Web.AssetRoots)
	}

	// Verify Cucumber facet.
	if len(snap.Cucumber.Features) != 1 {
		t.Fatalf("Cucumber.Features = %d, want 1", len(snap.Cucumber.Features))
	}
	feat := snap.Cucumber.Features[0]
	if feat.Name != "Checkout flow" || feat.Line != 1 || !slices.Equal(feat.Tags, []string{"@smoke"}) {
		t.Errorf("Feature header = %+v", feat)
	}
	if len(feat.Scenarios) != 2 {
		t.Fatalf("Scenarios = %d, want 2", len(feat.Scenarios))
	}
	if feat.Scenarios[0].Kind != "Scenario" || feat.Scenarios[0].Name != "Complete purchase" || feat.Scenarios[0].Line != 4 || len(feat.Scenarios[0].Steps) != 3 {
		t.Errorf("Scenario[0] = %+v", feat.Scenarios[0])
	}
	if feat.Scenarios[1].Kind != "Scenario Outline" || feat.Scenarios[1].Name != "Apply coupon" || len(feat.Scenarios[1].Steps) != 2 {
		t.Errorf("Scenario[1] = %+v", feat.Scenarios[1])
	}
	if len(snap.Cucumber.GlueFiles) != 1 || snap.Cucumber.GlueFiles[0].Language != "ruby" || len(snap.Cucumber.GlueFiles[0].StepPatterns) != 2 {
		t.Errorf("Cucumber.GlueFiles = %+v", snap.Cucumber.GlueFiles)
	}

	// Verify Rails facet.
	if !snap.Rails.HasGemfile || !snap.Rails.HasBinRails || snap.Rails.RailsVersion != "~> 8.0.0" {
		t.Errorf("Rails metadata = %+v", snap.Rails)
	}
	if len(snap.Rails.Routes) != 3 {
		t.Fatalf("Rails.Routes = %+v, want 3", snap.Rails.Routes)
	}
	if snap.Rails.Routes[0].Verb != "ROOT" || snap.Rails.Routes[0].Target != "home#index" {
		t.Errorf("Route[0] = %+v", snap.Rails.Routes[0])
	}
	if snap.Rails.Routes[1].Verb != "GET" || snap.Rails.Routes[1].Path != "/health" || snap.Rails.Routes[1].Target != "health#show" {
		t.Errorf("Route[1] = %+v", snap.Rails.Routes[1])
	}
	if snap.Rails.Routes[2].Verb != "RESOURCES" || snap.Rails.Routes[2].Path != "/api/orders" {
		t.Errorf("Route[2] = %+v", snap.Rails.Routes[2])
	}
	if len(snap.Rails.Controllers) != 1 || snap.Rails.Controllers[0].Name != "OrdersController" || len(snap.Rails.Controllers[0].Actions) != 2 {
		t.Errorf("Rails.Controllers = %+v", snap.Rails.Controllers)
	}
	if len(snap.Rails.Models) != 1 || snap.Rails.Models[0].Name != "Order" || len(snap.Rails.Models[0].Associations) != 2 {
		t.Errorf("Rails.Models = %+v", snap.Rails.Models)
	}
	if len(snap.Rails.Migrations) != 1 || snap.Rails.Migrations[0].Version != "20260101120000" || snap.Rails.Migrations[0].Name != "CreateOrders" {
		t.Errorf("Rails.Migrations = %+v", snap.Rails.Migrations)
	}

	// Verify Thymeleaf facet.
	if !snap.Thymeleaf.HasBuildDependency || len(snap.Thymeleaf.Templates) != 2 {
		t.Fatalf("Thymeleaf = %+v", snap.Thymeleaf)
	}
	var homeTpl, headerTpl *ThymeleafTemplate
	for i := range snap.Thymeleaf.Templates {
		tpl := &snap.Thymeleaf.Templates[i]
		switch tpl.LogicalName {
		case "home":
			homeTpl = tpl
		case "fragments/header":
			headerTpl = tpl
		}
	}
	if homeTpl == nil || headerTpl == nil {
		t.Fatalf("expected home and fragments/header templates, got %+v", snap.Thymeleaf.Templates)
	}
	if len(headerTpl.Fragments) != 1 || headerTpl.Fragments[0].Name != "navbar" || headerTpl.Fragments[0].Line != 3 {
		t.Errorf("header fragments = %+v", headerTpl.Fragments)
	}
	if len(homeTpl.References) != 2 {
		t.Fatalf("home refs = %+v", homeTpl.References)
	}
	targetPath, targetLine, ok := ResolveThymeleafFragment(snap.Thymeleaf, homeTpl.References[0])
	if !ok || targetPath != "src/main/resources/templates/fragments/header.html" || targetLine != 3 {
		t.Errorf("ResolveThymeleafFragment = (%q, %d, %v)", targetPath, targetLine, ok)
	}
	if len(homeTpl.Variables) == 0 || homeTpl.Variables[0].Expression != "user.name" || homeTpl.Variables[0].Root != "user" {
		t.Errorf("home variables = %+v", homeTpl.Variables)
	}
	if len(homeTpl.Issues) != 2 {
		t.Errorf("expected 2 static validation issues (unresolved-fragment + unbalanced-expression), got %+v", homeTpl.Issues)
	}
}

func TestFrameworkRunnersRequireTrustAndExecuteWhenTrusted(t *testing.T) {
	dir := t.TempDir()
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "framework.log")
	stub := writeFrameworkStubScript(t, binDir, "runner.sh", logPath)

	writeFrameworkFixtureFile(t, dir, "features/login.feature", "Feature: Login\n  Scenario: Valid\n    Given a user\n")

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	webSettings := DefaultWebFrameworkSettings()
	webSettings.PackageManagerBin = stub
	webSettings.DevServerPort = 4321

	cukeSettings := DefaultCucumberFrameworkSettings()
	cukeSettings.RunnerCommand = stub
	cukeSettings.TagsFilter = "@smoke"
	cukeSettings.GluePaths = "features/step_definitions"

	railsSettings := DefaultRailsFrameworkSettings()
	railsSettings.RunnerCommand = stub
	railsSettings.Environment = "test"

	// Restricted Mode MUST block all external framework CLI runners.
	folder.SetRestricted(true)
	if err := folder.RunWebScript(context.Background(), webSettings, "npm", "dev", ".", "", func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunWebScript in restricted mode = %v, want ErrRestricted", err)
	}
	if err := folder.RunCucumber(context.Background(), cukeSettings, "features/login.feature", 1, "", func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunCucumber in restricted mode = %v, want ErrRestricted", err)
	}
	if err := folder.RunRailsCommand(context.Background(), railsSettings, true, "routes", nil, "", func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunRailsCommand in restricted mode = %v, want ErrRestricted", err)
	}

	// Trusted Mode MUST invoke the runners with exact arguments and environment.
	folder.SetRestricted(false)
	var outputs []string
	collect := func(ev GoEvent) {
		if ev.Output != "" {
			outputs = append(outputs, ev.Output)
		}
	}
	if err := folder.RunWebScript(context.Background(), webSettings, "npm", "dev", ".", "", collect); err != nil {
		t.Fatalf("RunWebScript trusted failed: %v", err)
	}
	if err := folder.RunCucumber(context.Background(), cukeSettings, "features/login.feature", 1, "", collect); err != nil {
		t.Fatalf("RunCucumber trusted failed: %v", err)
	}
	if err := folder.RunRailsCommand(context.Background(), railsSettings, true, "db:migrate:status", nil, "", collect); err != nil {
		t.Fatalf("RunRailsCommand trusted failed: %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	for _, want := range []string{
		"PORT=4321",
		"<run>", "<dev>",
		"<--tags>", "<@smoke>", "<--require>", "<features/step_definitions>", "<features/login.feature:2>",
		"RAILS_ENV=test", "<db:migrate:status>",
	} {
		if !strings.Contains(logText, want) {
			t.Errorf("runner log missing %q:\n%s", want, logText)
		}
	}
}
