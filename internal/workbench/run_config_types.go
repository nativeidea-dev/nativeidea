package workbench

import (
	"crypto/rand"
	"slices"
	"strings"
	"sync"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type runConfigTypeEntry struct {
	id, label, group           string
	icon                       icons.Name
	executable, arguments      string
	goKind                     workspace.GoTaskKind
	goConfiguration, debugOnly bool
}

func genericRunConfigID(typeID string) string {
	return "generic:" + typeID + ":" + rand.Text()
}

func genericRunConfigTypeFromID(id string) (string, bool) {
	value, ok := strings.CutPrefix(id, "generic:")
	if !ok {
		return "", false
	}
	typeID, _, ok := strings.Cut(value, ":")
	return typeID, ok
}

func runConfigTypeOptions(tr locales.Messages) []runConfigTypeEntry {
	options := []runConfigTypeEntry{
		{id: "application", label: tr.RunConfigTypeApplication(), icon: icons.Class, executable: "java"},
		{id: "bun", label: tr.RunConfigTypeBun(), icon: "nativeidea/fileTypes/bun", executable: "bun"},
		{id: "cargo-run", label: tr.RunConfigTypeCargoRun(), icon: icons.File("main.rs"), executable: "cargo", arguments: "run"},
		{id: "cargo-test", label: tr.RunConfigTypeCargoTest(), icon: icons.File("main.rs"), executable: "cargo", arguments: "test"},
		{id: "celery", label: tr.RunConfigTypeCelery(), icon: icons.File("main.py"), executable: "python"},
		{id: "cmake-app", label: tr.RunConfigTypeCMakeApp(), icon: icons.File("CMakeLists.txt"), executable: "cmake"},
		{id: "compound", label: tr.RunConfigTypeCompound(), icon: icons.RunAll},
		{id: "ctest", label: tr.RunConfigTypeCTest(), icon: icons.File("CMakeLists.txt"), executable: "ctest", arguments: "--output-on-failure"},
		{id: "cypress", label: tr.RunConfigTypeCypress(), icon: "expui/nodes/test", executable: "cypress"},
		{id: "dart-run", label: tr.RunConfigTypeDartRun(), icon: icons.File("main.dart"), executable: "dart", arguments: "run"},
		{id: "dart-test", label: tr.RunConfigTypeDartTest(), icon: icons.File("main.dart"), executable: "dart", arguments: "test"},
		{id: "django-server", label: tr.RunConfigTypeDjangoServer(), icon: "brands/django", executable: "python"},
		{id: "django-test", label: tr.RunConfigTypeDjangoTests(), icon: icons.File("main.py"), executable: "python"},
		{id: "doctest", label: tr.RunConfigTypeDoctest(), icon: icons.File("main.py"), executable: "python"},
		{id: "docker-compose", label: tr.RunConfigTypeDockerCompose(), group: tr.RunConfigGroupDocker(), icon: icons.File("Dockerfile"), executable: "docker", arguments: "compose up"},
		{id: "docker-image", label: tr.RunConfigTypeDockerImage(), group: tr.RunConfigGroupDocker(), icon: icons.File("Dockerfile"), executable: "docker", arguments: "run --rm"},
		{id: "docker-dockerfile", label: tr.RunConfigTypeDockerfile(), group: tr.RunConfigGroupDocker(), icon: icons.File("Dockerfile"), executable: "docker", arguments: "build ."},
		{id: "dotnet-project", label: tr.RunConfigTypeDotnetProject(), icon: icons.File("Program.cs"), executable: "dotnet"},
		{id: "dotnet-test", label: tr.RunConfigTypeDotnetTest(), icon: icons.File("Program.cs"), executable: "dotnet", arguments: "test"},
		{id: "dotnet-watch", label: tr.RunConfigTypeDotnetWatch(), icon: icons.File("Program.cs"), executable: "dotnet", arguments: "watch run"},
		{id: "dotnet-publish", label: tr.RunConfigTypeDotnetPublish(), icon: icons.File("Program.cs"), executable: "dotnet", arguments: "publish"},
		{id: "fastapi", label: tr.RunConfigTypeFastAPI(), icon: "brands/fastapi", executable: "python"},
		{id: "flask", label: tr.RunConfigTypeFlask(), icon: "brands/flask", executable: "python"},
		{id: "flutter", label: tr.RunConfigTypeFlutter(), icon: "brands/flutter", executable: "flutter", arguments: "run"},
		{id: "go", label: tr.GoBuildConfiguration(), icon: icons.File("main.go"), goConfiguration: true, goKind: workspace.GoRun},
		{id: "go-test", label: tr.GoTestConfiguration(), icon: icons.File("main.go"), goConfiguration: true, goKind: workspace.GoTest},
		{id: "go-remote", label: tr.RunConfigTypeGoRemote(), icon: icons.File("main.go"), debugOnly: true},
		{id: "godot", label: tr.RunConfigTypeGodot(), icon: "nativeidea/fileTypes/gdscript", executable: "godot", arguments: "--path ."},
		{id: "godot-attach", label: tr.RunConfigTypeGodotAttach(), icon: "nativeidea/fileTypes/gdscript", debugOnly: true},
		{id: "gradle", label: tr.RunConfigTypeGradle(), icon: icons.File("build.gradle"), executable: "gradle"},
		{id: "jasmine", label: tr.RunConfigTypeJasmine(), icon: "expui/nodes/test", executable: "jasmine"},
		{id: "jest", label: tr.RunConfigTypeJest(), icon: "expui/nodes/test", executable: "jest"},
		{id: "junit", label: tr.RunConfigTypeJUnit(), icon: "expui/nodes/test", executable: "mvn", arguments: "test"},
		{id: "jar-application", label: tr.RunConfigTypeJarApplication(), icon: icons.File("program.bin"), executable: "java", arguments: "-jar"},
		{id: "js-browser", label: tr.RunConfigTypeJavaScriptDebug(), icon: "nativeidea/browsers/chrome", debugOnly: true},
		{id: "kotlin", label: tr.RunConfigTypeKotlin(), icon: icons.File("Main.kt"), executable: "gradle", arguments: "run"},
		{id: "kotlin-test", label: tr.RunConfigTypeKotlinTest(), icon: icons.File("Main.kt"), executable: "gradle", arguments: "test"},
		{id: "maven", label: tr.RunConfigTypeMaven(), icon: icons.File("pom.xml"), executable: "mvn"},
		{id: "node", label: tr.RunConfigTypeNode(), icon: icons.File("app.js"), executable: "node"},
		{id: "node-remote", label: tr.RunConfigTypeNodeRemote(), icon: icons.File("app.js"), debugOnly: true},
		{id: "npm", label: tr.RunConfigTypeNpm(), icon: icons.File("package.json"), executable: "npm"},
		{id: "odin-run", label: tr.RunConfigTypeOdinRun(), icon: icons.File("main.odin"), executable: "odin", arguments: "run ."},
		{id: "odin-test", label: tr.RunConfigTypeOdinTest(), icon: icons.File("main.odin"), executable: "odin", arguments: "test ."},
		{id: "php-remote", label: tr.RunConfigTypePhpRemote(), icon: icons.File("index.php"), debugOnly: true},
		{id: "php-script", label: tr.RunConfigTypePhpScript(), icon: icons.File("index.php"), executable: "php"},
		{id: "phpunit", label: tr.RunConfigTypePhpunit(), icon: icons.File("index.php"), executable: "phpunit"},
		{id: "symfony-server", label: tr.RunConfigTypeSymfonyServer(), group: tr.RunConfigGroupServers(), icon: icons.File("index.php"), executable: "symfony", arguments: "server:start"},
		{id: "program", label: tr.RunConfigTypeProgram(), icon: icons.File("program.bin")},
		{id: "python", label: tr.RunConfigTypePython(), icon: icons.File("main.py"), executable: "python"},
		{id: "python-debug-server", label: tr.RunConfigTypePythonDebugServer(), icon: icons.File("main.py"), debugOnly: true},
		{id: "python-remote", label: tr.RunConfigTypePythonRemote(), icon: icons.File("main.py"), debugOnly: true},
		{id: "python-unittest", label: tr.RunConfigTypePythonUnittest(), icon: icons.File("main.py"), executable: "python"},
		{id: "pytest", label: tr.RunConfigTypePytest(), icon: icons.File("main.py"), executable: "pytest"},
		{id: "remote-jvm", label: tr.RunConfigTypeRemoteJVM(), icon: "expui/run/attachToProcess", debugOnly: true},
		{id: "rake", label: tr.RunConfigTypeRake(), icon: icons.File("Rakefile"), executable: "rake"},
		{id: "rspec", label: tr.RunConfigTypeRspec(), icon: icons.File("main.rb"), executable: "rspec"},
		{id: "ruby-script", label: tr.RunConfigTypeRuby(), icon: icons.File("main.rb"), executable: "ruby"},
		{id: "shell", label: tr.RunConfigTypeShellScript(), icon: icons.File("script.sh"), executable: "sh", arguments: "-c"},
		{id: "spring-boot", label: tr.RunConfigTypeSpringBoot(), icon: icons.SpringBoot, executable: "java"},
		{id: "swift-run", label: tr.RunConfigTypeSwiftRun(), icon: icons.File("main.swift"), executable: "swift", arguments: "run"},
		{id: "swift-test", label: tr.RunConfigTypeSwiftTest(), icon: icons.File("main.swift"), executable: "swift", arguments: "test"},
		{id: "tomcat", label: tr.RunConfigTypeTomcatServer(), group: tr.RunConfigGroupServers(), icon: "nativeidea/runConfigurations/tomcat", executable: "catalina.sh", arguments: "run"},
		{id: "unity-editor", label: tr.RunConfigTypeUnityEditor(), icon: "expui/run/attachToProcess"},
		{id: "unreal-build", label: tr.RunConfigTypeUnrealBuild(), icon: icons.File("Game.uproject"), executable: "UnrealBuildTool"},
		{id: "unreal-editor", label: tr.RunConfigTypeUnrealEditor(), icon: icons.File("Game.uproject"), executable: "UnrealEditor"},
		{id: "vitest", label: tr.RunConfigTypeVitest(), icon: "expui/nodes/test", executable: "vitest"},
		{id: "xcode-build", label: tr.RunConfigTypeXcodeBuild(), icon: icons.File("main.swift"), executable: "xcodebuild", arguments: "build"},
		{id: "zig-run", label: tr.RunConfigTypeZigRun(), icon: icons.File("main.zig"), executable: "zig", arguments: "build run"},
		{id: "zig-test", label: tr.RunConfigTypeZigTest(), icon: icons.File("main.zig"), executable: "zig", arguments: "build test"},
	}
	slices.SortFunc(options, func(a, b runConfigTypeEntry) int {
		left, right := a.label, b.label
		if a.group != "" {
			left = a.group
		}
		if b.group != "" {
			right = b.group
		}
		if order := strings.Compare(strings.ToLower(left), strings.ToLower(right)); order != 0 {
			return order
		}
		return strings.Compare(strings.ToLower(a.label), strings.ToLower(b.label))
	})
	return options
}

var (
	runConfigTypeEnglishOnce sync.Once
	runConfigTypeEnglishMap  map[string]runConfigTypeEntry
)

func runConfigTypeOption(typeID string) (runConfigTypeEntry, bool) {
	if typeID == "" {
		return runConfigTypeEntry{}, false
	}
	runConfigTypeEnglishOnce.Do(func() {
		opts := runConfigTypeOptions(locales.In("en"))
		runConfigTypeEnglishMap = make(map[string]runConfigTypeEntry, len(opts))
		for _, option := range opts {
			runConfigTypeEnglishMap[option.id] = option
		}
	})
	option, ok := runConfigTypeEnglishMap[typeID]
	return option, ok
}

func runConfigTypeIcon(typeID string) icons.Name {
	if option, ok := runConfigTypeOption(typeID); ok {
		return option.icon
	}
	return icons.File("main.go")
}

func runConfigTypeLabel(tr locales.Messages, typeID string) string {
	for _, option := range runConfigTypeOptions(tr) {
		if option.id == typeID {
			return option.label
		}
	}
	return tr.RunConfigTypeProgram()
}

func compoundRunConfigurations(config goRunConfig, items []goRunConfig) []goRunConfig {
	var out []goRunConfig
	seen := map[string]bool{config.ID: true}
	var visit func([]string)
	visit = func(ids []string) {
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			index := slices.IndexFunc(items, func(candidate goRunConfig) bool { return candidate.ID == id })
			if index < 0 {
				continue
			}
			child := items[index]
			if child.TypeID == "compound" {
				visit(child.CompoundIDs)
				continue
			}
			out = append(out, child)
		}
	}
	visit(config.CompoundIDs)
	return out
}

func runConfigGlyph(config goRunConfig) glyph {
	if config.TypeID != "" {
		return runConfigTypeIcon(config.TypeID)
	}
	return goConfigIcon()
}
