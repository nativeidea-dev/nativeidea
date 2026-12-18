package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func isMultiLangRunConfig(c goRunConfig) bool {
	switch c.TypeID {
	case "cargo-run", "cargo-test",
		"zig-run", "zig-test",
		"swift-run", "swift-test", "xcode-build",
		"php-script", "phpunit", "symfony-server",
		"ruby-script", "rspec", "rake",
		"dart-run", "dart-test", "flutter",
		"cmake-app", "ctest",
		"kotlin", "kotlin-test",
		"odin-run", "odin-test",
		"unreal-build", "unreal-editor":
		return true
	default:
		return false
	}
}

// multiLangRunCommand holds a direct-argv command constructed for a multi-language
// Run/Test configuration without involving a shell.
type multiLangRunCommand struct {
	Executable string
	Args       []string
	WorkingDir string
	Env        []string
}

func (w *workbench) buildMultiLangRunCommand(tree *projectTree, config goRunConfig) (multiLangRunCommand, error) {
	if tree == nil || tree.root == nil {
		return multiLangRunCommand{}, errors.New("no project open")
	}
	if err := tree.root.RequireTrust(); err != nil {
		return multiLangRunCommand{}, err
	}
	args, err := parseRunArguments(config.ArgumentsText)
	if err != nil {
		return multiLangRunCommand{}, err
	}
	env, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return multiLangRunCommand{}, err
	}
	root := tree.root.Path
	workingDir := strings.TrimSpace(config.WorkingDirectory)
	if workingDir == "" {
		workingDir = "."
	}
	if !filepath.IsLocal(workingDir) {
		return multiLangRunCommand{}, errors.New("working directory must stay inside project root")
	}
	execName := strings.TrimSpace(config.Executable)

	switch config.TypeID {
	case "cargo-run", "cargo-test":
		if execName == "" || execName == "cargo" {
			rustPrefs := w.effectiveRustSettings(root)
			if rustPrefs.ToolchainLocation != "" {
				if cand := findBinaryInToolchainDir(rustPrefs.ToolchainLocation, "cargo"); cand != "" {
					execName = cand
				}
			}
			if execName == "" {
				execName = "cargo"
			}
		}
		if len(args) == 0 {
			if config.TypeID == "cargo-test" {
				args = []string{"test"}
			} else {
				args = []string{"run"}
			}
		}

	case "zig-run", "zig-test":
		if execName == "" || execName == "zig" {
			zigPrefs := w.effectiveZigSettings(root)
			if zigPrefs.ExecutablePath != "" {
				execName = zigPrefs.ExecutablePath
			} else {
				execName = "zig"
			}
		}
		if len(args) == 0 {
			if config.TypeID == "zig-test" {
				args = []string{"build", "test"}
			} else {
				args = []string{"build", "run"}
			}
		}

	case "swift-run", "swift-test":
		if execName == "" || execName == "swift" {
			swiftPrefs := w.effectiveSwiftSettings(root)
			if swiftPrefs.ToolchainPath != "" {
				if cand := findBinaryInToolchainDir(swiftPrefs.ToolchainPath, "swift"); cand != "" {
					execName = cand
				}
			}
			if execName == "" {
				execName = "swift"
			}
		}
		if len(args) == 0 {
			if config.TypeID == "swift-test" {
				args = []string{"test"}
			} else {
				args = []string{"run"}
			}
		}

	case "php-script":
		phpPrefs := w.effectivePHPPreferences(root)
		if execName == "" || execName == "php" {
			if phpPrefs.InterpreterPath != "" {
				execName = phpPrefs.InterpreterPath
			} else {
				execName = "php"
			}
		}

	case "phpunit":
		if execName == "" || execName == "phpunit" {
			localBin := filepath.Join(root, workingDir, "vendor", "bin", "phpunit")
			if _, statErr := os.Stat(localBin); statErr == nil {
				execName = localBin
			} else {
				execName = "phpunit"
			}
		}

	case "symfony-server":
		if execName == "" {
			execName = "symfony"
		}
		if len(args) == 0 {
			if execName == "php" {
				args = []string{"-S", "127.0.0.1:8000", "-t", "public"}
			} else {
				args = []string{"server:start"}
			}
		}

	case "odin-run", "odin-test":
		if execName == "" {
			execName = "odin"
		}
		if len(args) == 0 {
			if config.TypeID == "odin-test" {
				args = []string{"test", "."}
			} else {
				args = []string{"run", "."}
			}
		}

	case "xcode-build":
		if execName == "" {
			execName = "xcodebuild"
		}
		if len(args) == 0 {
			args = []string{"build"}
		}

	case "unreal-build":
		if execName == "" {
			execName = "UnrealBuildTool"
		}

	case "unreal-editor":
		if execName == "" {
			execName = "UnrealEditor"
		}

	case "ruby-script", "rspec", "rake":
		rubyPrefs := w.effectiveRubyPreferences(root)
		hasGemfile := fileExistsAt(filepath.Join(root, workingDir, "Gemfile")) || fileExistsAt(filepath.Join(root, "Gemfile"))
		switch config.TypeID {
		case "ruby-script":
			if execName == "" || execName == "ruby" {
				if rubyPrefs.InterpreterPath != "" {
					execName = rubyPrefs.InterpreterPath
				} else {
					execName = "ruby"
				}
			}
		case "rspec":
			if execName == "" {
				execName = "rspec"
			}
			if execName == "rspec" && rubyPrefs.UseBundleExec && hasGemfile {
				bundler := rubyPrefs.BundlerPath
				if bundler == "" {
					bundler = "bundle"
				}
				execName = bundler
				args = append([]string{"exec", "rspec"}, args...)
			}
		case "rake":
			if execName == "" {
				execName = "rake"
			}
			if execName == "rake" && rubyPrefs.UseBundleExec && hasGemfile {
				bundler := rubyPrefs.BundlerPath
				if bundler == "" {
					bundler = "bundle"
				}
				execName = bundler
				args = append([]string{"exec", "rake"}, args...)
			} else if execName == "rake" && rubyPrefs.RakePath != "" {
				execName = rubyPrefs.RakePath
			}
		}

	case "dart-run", "dart-test":
		dartPrefs := w.effectiveFlutterDartPreferences(root)
		if execName == "" || execName == "dart" {
			if dartBin := workspace.ResolveDartExecutable(root, dartPrefs.FlutterSDKPath, dartPrefs.DartSDKPath); dartBin != "" {
				execName = dartBin
			} else {
				execName = "dart"
			}
		}
		if len(args) == 0 {
			if config.TypeID == "dart-test" {
				args = []string{"test"}
			} else {
				args = []string{"run"}
			}
		}

	case "flutter":
		dartPrefs := w.effectiveFlutterDartPreferences(root)
		if execName == "" || execName == "flutter" {
			if dartPrefs.FlutterSDKPath != "" {
				if cand := findBinaryInToolchainDir(dartPrefs.FlutterSDKPath, "flutter"); cand != "" {
					execName = cand
				}
			}
			if execName == "" {
				execName = "flutter"
			}
		}
		if len(args) == 0 {
			args = []string{"run"}
		}

	case "cmake-app":
		if execName == "" {
			return multiLangRunCommand{}, errors.New("CMake application requires a target binary executable")
		}

	case "ctest":
		if execName == "" {
			execName = "ctest"
		}
		if len(args) == 0 {
			args = []string{"--output-on-failure"}
		}

	case "kotlin", "kotlin-test":
		ktPrefs := w.effectiveKotlinSettings(root)
		javaPrefs := w.effectiveJavaPreferences(root)
		if javaPrefs.JDKHome != "" {
			env = appendEnvIfUnset(env, "JAVA_HOME", javaPrefs.JDKHome)
		}
		if ktPrefs.ToolchainPath != "" {
			env = appendEnvIfUnset(env, "KOTLIN_HOME", ktPrefs.ToolchainPath)
		}
		if execName == "" || execName == "gradle" {
			gradleSettings := w.effectiveGradleExecutionSettings(root)
			if gradleSettings.Distribution != "local" {
				wrapper := filepath.Join(root, workingDir, "gradlew")
				if fileExistsAt(wrapper) {
					execName = wrapper
				}
			}
			if execName == "" {
				execName = "gradle"
			}
		} else if execName == "kotlinc" && ktPrefs.ToolchainPath != "" {
			if cand := findBinaryInToolchainDir(ktPrefs.ToolchainPath, "kotlinc"); cand != "" {
				execName = cand
			}
		}
		if len(args) == 0 {
			if config.TypeID == "kotlin-test" {
				args = []string{"test"}
			} else {
				args = []string{"run"}
			}
		}
	}

	if strings.TrimSpace(execName) == "" {
		return multiLangRunCommand{}, errors.New("executable is required")
	}
	return multiLangRunCommand{
		Executable: execName,
		Args:       slices.Clone(args),
		WorkingDir: workingDir,
		Env:        slices.Clone(env),
	}, nil
}

func (w *workbench) startMultiLangExecution(tree *projectTree, config goRunConfig) {
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	cmd, buildErr := w.buildMultiLangRunCommand(tree, config)
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		if buildErr != nil {
			return nil, buildErr
		}
		switch config.TypeID {
		case "ctest", "cmake-app":
			parser := workspace.NewCppTestStreamParser()
			err := tree.root.RunExecutableWithEncoding(ctx, cmd.Executable, cmd.Args, cmd.WorkingDir, cmd.Env, encoding, func(ev workspace.GoEvent) {
				if ev.Action == "command" {
					emit(ev)
					return
				}
				for _, parsed := range parser.Feed(ev) {
					emit(parsed)
				}
			})
			for _, parsed := range parser.Flush() {
				emit(parsed)
			}
			return nil, err
		case "swift-test":
			parser := workspace.NewSwiftTestStreamParser()
			err := tree.root.RunExecutableWithEncoding(ctx, cmd.Executable, cmd.Args, cmd.WorkingDir, cmd.Env, encoding, func(ev workspace.GoEvent) {
				if ev.Action == "command" {
					emit(ev)
					return
				}
				for _, parsed := range parser.Feed(ev) {
					emit(parsed)
				}
			})
			for _, parsed := range parser.Flush() {
				emit(parsed)
			}
			return nil, err
		default:
			return nil, tree.root.RunExecutableWithEncoding(ctx, cmd.Executable, cmd.Args, cmd.WorkingDir, cmd.Env, encoding, emit)
		}
	})
}

func multiLangContextRunConfigForTab(tab *buffer) (goRunConfig, bool) {
	if tab == nil || tab.input != nil {
		return goRunConfig{}, false
	}
	path := tab.path.Get()
	if !filepath.IsLocal(path) {
		return goRunConfig{}, false
	}
	ext := strings.ToLower(filepath.Ext(path))
	base := filepath.Base(path)
	slashPath := filepath.ToSlash(filepath.Clean(path))
	switch ext {
	case ".rs":
		return goRunConfig{
			Name: base, TypeID: "cargo-run", Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
		}, true
	case ".zig":
		return goRunConfig{
			Name: base, TypeID: "zig-run", Executable: "zig", ArgumentsText: "build run", WorkingDirectory: ".",
		}, true
	case ".swift":
		if strings.HasSuffix(strings.ToLower(base), "tests.swift") {
			return goRunConfig{
				Name: base, TypeID: "swift-test", Executable: "swift", ArgumentsText: "test", WorkingDirectory: ".",
			}, true
		}
		return goRunConfig{
			Name: base, TypeID: "swift-run", Executable: "swift", ArgumentsText: "run", WorkingDirectory: ".",
		}, true
	case ".odin":
		if strings.HasSuffix(strings.ToLower(base), "_test.odin") {
			return goRunConfig{
				Name: base, TypeID: "odin-test", Executable: "odin", ArgumentsText: "test .", WorkingDirectory: ".",
			}, true
		}
		return goRunConfig{
			Name: base, TypeID: "odin-run", Executable: "odin", ArgumentsText: "run .", WorkingDirectory: ".",
		}, true
	case ".fs", ".fsx", ".vb":
		return goRunConfig{
			Name: base, TypeID: "dotnet-project", Executable: "dotnet", WorkingDirectory: ".",
		}, true
	case ".php":
		return goRunConfig{
			Name: base, TypeID: "php-script", Executable: "php", ArgumentsText: slashPath, WorkingDirectory: ".",
		}, true
	case ".rb":
		if strings.HasSuffix(strings.ToLower(base), "_spec.rb") {
			return goRunConfig{
				Name: base, TypeID: "rspec", Executable: "rspec", ArgumentsText: slashPath, WorkingDirectory: ".",
			}, true
		}
		return goRunConfig{
			Name: base, TypeID: "ruby-script", Executable: "ruby", ArgumentsText: slashPath, WorkingDirectory: ".",
		}, true
	case ".dart":
		if strings.HasSuffix(strings.ToLower(base), "_test.dart") {
			return goRunConfig{
				Name: base, TypeID: "dart-test", Executable: "dart", ArgumentsText: "test " + slashPath, WorkingDirectory: ".",
			}, true
		}
		return goRunConfig{
			Name: base, TypeID: "dart-run", Executable: "dart", ArgumentsText: "run " + slashPath, WorkingDirectory: ".",
		}, true
	case ".kt", ".kts":
		return goRunConfig{
			Name: base, TypeID: "kotlin", Executable: "gradle", ArgumentsText: "run", WorkingDirectory: ".",
		}, true
	}
	if cfg, ok := jsContextRunConfigForTab(tab); ok {
		return cfg, true
	}
	return goRunConfig{}, false
}

func fileExistsAt(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func appendEnvIfUnset(env []string, key, value string) []string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return env
		}
	}
	return append(env, prefix+value)
}
