package dap

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
)

// DefaultJSSkipFiles are the default library globs skipped when SkipLibraryCode is enabled.
var DefaultJSSkipFiles = []string{
	"<node_internals>/**",
	"**/node_modules/**",
}

// DefaultAdapters returns the 12 built-in DebugAdapter specs across major ecosystems,
// each backed by ToolSpec entries in internal/toolchain.
func DefaultAdapters() []AdapterSpec {
	return []AdapterSpec{
		// 1. Go (Delve)
		{
			ID:        "dlv",
			AdapterID: "go",
			Name:      "Delve (Go)",
			Languages: []string{"go"},
			ToolID:    "dlv",
			Command:   "dlv",
			Args:      []string{"dap"},
			Transport: TransportTCP,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
				SupportsDataBreakpoints:        true,
				SupportsPathMappings:           true,
			},
			SettingsPageID:  "build.debugger",
			BuildLaunchArgs: buildDelveLaunchArgs,
			BuildAttachArgs: buildDelveAttachArgs,
		},
		// 2. Python (debugpy)
		{
			ID:        "debugpy",
			AdapterID: "python",
			Name:      "debugpy (Python)",
			Languages: []string{"python"},
			ToolID:    "debugpy",
			Command:   "python3",
			Args:      []string{"-m", "debugpy.adapter"},
			Transport: TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsJustMyCode:             true,
				SupportsSubProcess:             true,
				SupportsConditionalBreakpoints: true,
				SupportsPathMappings:           true,
			},
			SettingsPageID:  "build.debugger.python",
			BuildLaunchArgs: buildDebugpyLaunchArgs,
			BuildAttachArgs: buildDebugpyAttachArgs,
		},
		// 3. JavaScript / TypeScript / Node (js-debug)
		{
			ID:        "js-debug",
			AdapterID: "pwa-node",
			Name:      "js-debug (JavaScript / TypeScript / Node)",
			Languages: []string{"javascript", "javascriptreact", "typescript", "typescriptreact"},
			ToolID:    "js-debug",
			Command:   "js-debug-adapter",
			Transport: TransportTCP,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsLiveWatches:            true,
				SupportsSkipFiles:              true,
				SupportsConditionalBreakpoints: true,
				SupportsPathMappings:           true,
			},
			SettingsPageID:  "languages.javascript.runtime",
			BuildLaunchArgs: buildJSDebugLaunchArgs,
			BuildAttachArgs: buildJSDebugAttachArgs,
		},
		// 4. Rust (codelldb / lldb-dap)
		{
			ID:              "rust-codelldb",
			AdapterID:       "lldb",
			Name:            "CodeLLDB / LLDB-DAP (Rust)",
			Languages:       []string{"rust"},
			ToolID:          "codelldb",
			FallbackToolIDs: []string{"lldb-dap"},
			Command:         "codelldb",
			Transport:       TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
				SupportsDataBreakpoints:        true,
				SupportsPathMappings:           true,
				SupportsReadMemory:             true,
				SupportsDisassemble:            true,
				SupportsInstructionStepping:    true,
			},
			SettingsPageID:  "languages.rust",
			BuildLaunchArgs: buildRustLLDBLaunchArgs,
			BuildAttachArgs: buildNativeLLDBAttachArgs("lldb"),
		},
		// 5. C / C++ / Objective-C (codelldb / lldb-dap)
		{
			ID:              "cpp-codelldb",
			AdapterID:       "lldb",
			Name:            "CodeLLDB / LLDB-DAP (C / C++ / Objective-C)",
			Languages:       []string{"c", "cpp", "objective-c", "objective-cpp"},
			ToolID:          "codelldb",
			FallbackToolIDs: []string{"lldb-dap", "gdb"},
			Command:         "codelldb",
			Transport:       TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
				SupportsDataBreakpoints:        true,
				SupportsPathMappings:           true,
				SupportsReadMemory:             true,
				SupportsDisassemble:            true,
				SupportsInstructionStepping:    true,
			},
			SettingsPageID:  "languages.cpp",
			BuildLaunchArgs: buildCppLLDBLaunchArgs,
			BuildAttachArgs: buildNativeLLDBAttachArgs("lldb"),
		},
		// 6. Zig (codelldb / lldb-dap)
		{
			ID:              "zig-codelldb",
			AdapterID:       "lldb",
			Name:            "CodeLLDB / LLDB-DAP (Zig)",
			Languages:       []string{"zig"},
			ToolID:          "codelldb",
			FallbackToolIDs: []string{"lldb-dap"},
			Command:         "codelldb",
			Transport:       TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
				SupportsDataBreakpoints:        true,
				SupportsPathMappings:           true,
				SupportsReadMemory:             true,
				SupportsDisassemble:            true,
				SupportsInstructionStepping:    true,
			},
			SettingsPageID:  "languages.zig",
			BuildLaunchArgs: buildZigLLDBLaunchArgs,
			BuildAttachArgs: buildNativeLLDBAttachArgs("lldb"),
		},
		// 7. Java / Kotlin (java-debug)
		{
			ID:        "java-debug",
			AdapterID: "java",
			Name:      "Java Debug Adapter (JDWP)",
			Languages: []string{"java", "kotlin"},
			ToolID:    "java-debug",
			Command:   "java-debug-adapter",
			Transport: TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
				SupportsDataBreakpoints:        true,
				SupportsPathMappings:           true,
			},
			SettingsPageID:  "languages.java",
			BuildLaunchArgs: buildJavaDebugLaunchArgs,
			BuildAttachArgs: buildJavaDebugAttachArgs,
		},
		// 8. .NET / C# / F# (netcoredbg)
		{
			ID:        "netcoredbg",
			AdapterID: "coreclr",
			Name:      "netcoredbg (.NET)",
			Languages: []string{"csharp", "fsharp"},
			ToolID:    "netcoredbg",
			Command:   "netcoredbg",
			Args:      []string{"--interpreter=vscode"},
			Transport: TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsJustMyCode:             true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
			},
			SettingsPageID:  "languages.dotnet",
			BuildLaunchArgs: buildNetCoreDbgLaunchArgs,
			BuildAttachArgs: buildNetCoreDbgAttachArgs,
		},
		// 9. PHP (php-debug / Xdebug)
		{
			ID:        "php-debug",
			AdapterID: "php",
			Name:      "PHP Debug (Xdebug)",
			Languages: []string{"php"},
			ToolID:    "php-debug",
			Command:   "php-debug-adapter",
			Transport: TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsPathMappings:           true,
			},
			SettingsPageID:  "languages.php",
			BuildLaunchArgs: buildPHPDebugLaunchArgs,
			BuildAttachArgs: buildPHPDebugAttachArgs,
		},
		// 10. Ruby (rdbg)
		{
			ID:        "rdbg",
			AdapterID: "rdbg",
			Name:      "rdbg (Ruby Debug)",
			Languages: []string{"ruby"},
			ToolID:    "rdbg",
			Command:   "rdbg",
			Args:      []string{"--open", "--nonstop"},
			Transport: TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
			},
			SettingsPageID:  "languages.ruby",
			BuildLaunchArgs: buildRdbgLaunchArgs,
			BuildAttachArgs: buildRdbgAttachArgs,
		},
		// 11. Dart / Flutter (dart debug_adapter / flutter debug_adapter)
		{
			ID:              "dart-debug",
			AdapterID:       "dart",
			Name:            "Dart / Flutter Debug Adapter",
			Languages:       []string{"dart"},
			ToolID:          "dart-debug",
			FallbackToolIDs: []string{"flutter-debug"},
			Command:         "dart",
			Args:            []string{"debug_adapter"},
			Transport:       TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsJustMyCode:             true,
				SupportsConditionalBreakpoints: true,
			},
			SettingsPageID:  "languages.flutter",
			BuildLaunchArgs: buildDartDebugLaunchArgs,
			BuildAttachArgs: buildDartDebugAttachArgs,
		},
		// 12. Swift (lldb-dap)
		{
			ID:              "swift-lldb",
			AdapterID:       "lldb-dap",
			Name:            "LLDB-DAP (Swift)",
			Languages:       []string{"swift"},
			ToolID:          "lldb-dap",
			FallbackToolIDs: []string{"codelldb"},
			Command:         "lldb-dap",
			Transport:       TransportStdio,
			Capabilities: Capabilities{
				SupportsLaunch:                 true,
				SupportsAttach:                 true,
				SupportsConditionalBreakpoints: true,
				SupportsFunctionBreakpoints:    true,
				SupportsDataBreakpoints:        true,
				SupportsPathMappings:           true,
				SupportsReadMemory:             true,
				SupportsDisassemble:            true,
				SupportsInstructionStepping:    true,
			},
			SettingsPageID:  "languages.swift",
			BuildLaunchArgs: buildSwiftLLDBLaunchArgs,
			BuildAttachArgs: buildNativeLLDBAttachArgs("lldb-dap"),
		},
	}
}

func buildDelveLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	mode := strings.TrimSpace(opts.Mode)
	if mode == "" || mode == "launch" {
		mode = "exec"
	}
	args := map[string]any{
		"mode":        mode,
		"program":     opts.Program,
		"cwd":         opts.Directory,
		"outputMode":  "remote",
		"args":        slices.Clone(opts.Arguments),
		"env":         envSliceToMap(opts.Environment),
		"stopOnEntry": opts.StopOnEntry,
	}
	if opts.LocalRoot != "" && opts.RemoteRoot != "" {
		args["substitutePath"] = []map[string]string{{"from": opts.LocalRoot, "to": opts.RemoteRoot}}
	}
	return "go", "launch", args, nil
}

func buildDelveAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		return "", "", nil, fmt.Errorf("invalid Delve remote port: %d", opts.Port)
	}
	args := map[string]any{
		"mode":        "remote",
		"host":        host,
		"port":        opts.Port,
		"stopOnEntry": opts.StopOnEntry,
	}
	if opts.RemoteRoot != "" {
		args["substitutePath"] = []map[string]string{{"from": opts.LocalRoot, "to": opts.RemoteRoot}}
	}
	return "go", "attach", args, nil
}

func buildDebugpyLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	args := map[string]any{
		"request":        "launch",
		"type":           "python",
		"cwd":            opts.Directory,
		"args":           slices.Clone(opts.Arguments),
		"env":            envSliceToMap(opts.Environment),
		"console":        "internalConsole",
		"redirectOutput": true,
		"stopOnEntry":    opts.StopOnEntry,
		"justMyCode":     opts.JustMyCode,
		"subProcess":     opts.SubProcess,
		"gevent":         opts.Gevent,
	}
	if opts.Module != "" {
		args["module"] = opts.Module
	} else {
		args["program"] = opts.Program
	}
	if opts.RuntimeExecutable != "" {
		args["python"] = []string{opts.RuntimeExecutable}
	}
	if opts.Django {
		args["django"] = true
	}
	if opts.Jinja {
		args["jinja"] = true
	}
	return "python", "launch", args, nil
}

func buildDebugpyAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		return "", "", nil, fmt.Errorf("invalid debugpy remote port: %d", opts.Port)
	}
	args := map[string]any{
		"request":        "attach",
		"type":           "python",
		"redirectOutput": true,
		"justMyCode":     opts.JustMyCode,
		"subProcess":     opts.SubProcess,
		"gevent":         opts.Gevent,
	}
	if opts.Listen {
		args["listen"] = map[string]any{"host": host, "port": opts.Port}
	} else {
		args["connect"] = map[string]any{"host": host, "port": opts.Port}
	}
	if opts.Django {
		args["django"] = true
	}
	if opts.Jinja {
		args["jinja"] = true
	}
	if opts.LocalRoot != "" && opts.RemoteRoot != "" {
		args["pathMappings"] = []map[string]string{{
			"localRoot":  opts.LocalRoot,
			"remoteRoot": opts.RemoteRoot,
		}}
	}
	return "python", "attach", args, nil
}

func mergeJSSkipFiles(skipLibrary bool, custom []string) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if skipLibrary {
		for _, p := range DefaultJSSkipFiles {
			add(p)
		}
	}
	for _, p := range custom {
		add(p)
	}
	return out
}

func buildJSDebugLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	sourceMaps := !opts.DisableSourceMaps
	skipFiles := mergeJSSkipFiles(opts.SkipLibraryCode, opts.SkipFiles)
	if strings.EqualFold(strings.TrimSpace(opts.Mode), "browser") || opts.URL != "" {
		reqType := "launch"
		if opts.URL == "" {
			reqType = "attach"
		}
		args := map[string]any{
			"type":       "pwa-chrome",
			"request":    reqType,
			"webRoot":    opts.LocalRoot,
			"sourceMaps": sourceMaps,
		}
		if opts.URL != "" {
			args["url"] = opts.URL
		}
		if opts.Host != "" {
			args["address"] = opts.Host
		}
		if opts.Port > 0 {
			args["port"] = opts.Port
		}
		if len(skipFiles) > 0 {
			args["skipFiles"] = skipFiles
		}
		return "pwa-chrome", reqType, args, nil
	}
	if strings.TrimSpace(opts.Program) == "" {
		return "", "", nil, errors.New("JavaScript debug launch requires a program path")
	}
	args := map[string]any{
		"type":        "pwa-node",
		"request":     "launch",
		"program":     opts.Program,
		"cwd":         opts.Directory,
		"sourceMaps":  sourceMaps,
		"console":     "internalConsole",
		"stopOnEntry": opts.StopOnEntry,
	}
	if len(opts.Arguments) > 0 {
		args["args"] = slices.Clone(opts.Arguments)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	if opts.RuntimeExecutable != "" {
		args["runtimeExecutable"] = opts.RuntimeExecutable
	}
	if len(skipFiles) > 0 {
		args["skipFiles"] = skipFiles
	}
	return "pwa-node", "launch", args, nil
}

func buildJSDebugAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		return "", "", nil, fmt.Errorf("invalid JS debug attach port: %d", opts.Port)
	}
	args := map[string]any{
		"type":       "pwa-node",
		"request":    "attach",
		"address":    host,
		"port":       opts.Port,
		"localRoot":  opts.LocalRoot,
		"sourceMaps": !opts.DisableSourceMaps,
	}
	if opts.RemoteRoot != "" {
		args["remoteRoot"] = opts.RemoteRoot
	}
	if skipFiles := mergeJSSkipFiles(opts.SkipLibraryCode, opts.SkipFiles); len(skipFiles) > 0 {
		args["skipFiles"] = skipFiles
	}
	return "pwa-node", "attach", args, nil
}

func buildNativeLLDBLaunchArgs(adapterID string, sourceLanguages []string, opts LaunchOptions) (string, string, map[string]any, error) {
	program := strings.TrimSpace(opts.Program)
	if program == "" {
		if _, hasCargo := opts.Extra["cargo"]; !hasCargo {
			return "", "", nil, fmt.Errorf("%s debug launch requires a binary program path", adapterID)
		}
	}
	args := map[string]any{
		"type":            adapterID,
		"request":         "launch",
		"cwd":             opts.Directory,
		"stopOnEntry":     opts.StopOnEntry,
		"sourceLanguages": slices.Clone(sourceLanguages),
	}
	if program != "" {
		args["program"] = program
	}
	if len(opts.Arguments) > 0 {
		args["args"] = slices.Clone(opts.Arguments)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	if len(opts.PathMappings) > 0 {
		args["sourceMap"] = maps.Clone(opts.PathMappings)
	}
	if opts.ToolchainPath != "" {
		args["toolchainPath"] = opts.ToolchainPath
	}
	for k, v := range opts.Extra {
		args[k] = v
	}
	return adapterID, "launch", args, nil
}

func buildNativeLLDBAttachArgs(adapterID string) ArgBuilder {
	return func(opts LaunchOptions) (string, string, map[string]any, error) {
		if opts.ProcessID <= 0 && strings.TrimSpace(opts.Program) == "" {
			return "", "", nil, fmt.Errorf("%s attach requires a process ID or program name", adapterID)
		}
		args := map[string]any{
			"type":    adapterID,
			"request": "attach",
		}
		if opts.ProcessID > 0 {
			args["pid"] = opts.ProcessID
		}
		if opts.Program != "" {
			args["program"] = opts.Program
		}
		if opts.Directory != "" {
			args["cwd"] = opts.Directory
		}
		return adapterID, "attach", args, nil
	}
}

func buildRustLLDBLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	return buildNativeLLDBLaunchArgs("lldb", []string{"rust"}, opts)
}

func buildCppLLDBLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	return buildNativeLLDBLaunchArgs("lldb", []string{"cpp", "c"}, opts)
}

func buildZigLLDBLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	return buildNativeLLDBLaunchArgs("lldb", []string{"zig"}, opts)
}

func buildSwiftLLDBLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	return buildNativeLLDBLaunchArgs("lldb-dap", []string{"swift"}, opts)
}

func buildJavaDebugLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	mainClass := strings.TrimSpace(opts.MainClass)
	if mainClass == "" {
		mainClass = strings.TrimSpace(opts.Program)
	}
	if mainClass == "" {
		return "", "", nil, errors.New("Java/Kotlin debug launch requires a mainClass or jar program")
	}
	args := map[string]any{
		"type":        "java",
		"request":     "launch",
		"mainClass":   mainClass,
		"cwd":         opts.Directory,
		"stopOnEntry": opts.StopOnEntry,
		"console":     "internalConsole",
	}
	if len(opts.Classpath) > 0 {
		args["classPaths"] = slices.Clone(opts.Classpath)
	}
	if opts.ProjectName != "" {
		args["projectName"] = opts.ProjectName
	}
	if opts.RuntimeExecutable != "" {
		args["javaExec"] = opts.RuntimeExecutable
	}
	if opts.VMArgs != "" {
		args["vmArgs"] = opts.VMArgs
	}
	if len(opts.Arguments) > 0 {
		args["args"] = slices.Clone(opts.Arguments)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	return "java", "launch", args, nil
}

func buildJavaDebugAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	port := opts.Port
	if port <= 0 {
		port = 5005
	}
	if port > 65535 {
		return "", "", nil, fmt.Errorf("invalid JDWP port: %d", port)
	}
	args := map[string]any{
		"type":     "java",
		"request":  "attach",
		"hostName": host,
		"port":     port,
	}
	if opts.ProjectName != "" {
		args["projectName"] = opts.ProjectName
	}
	return "java", "attach", args, nil
}

func buildNetCoreDbgLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	program := strings.TrimSpace(opts.Program)
	if program == "" {
		return "", "", nil, errors.New(".NET debug launch requires a target assembly (.dll) path")
	}
	args := map[string]any{
		"type":        "coreclr",
		"request":     "launch",
		"program":     program,
		"cwd":         opts.Directory,
		"stopAtEntry": opts.StopOnEntry,
		"justMyCode":  opts.JustMyCode,
		"console":     "internalConsole",
	}
	if len(opts.Arguments) > 0 {
		args["args"] = slices.Clone(opts.Arguments)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	return "coreclr", "launch", args, nil
}

func buildNetCoreDbgAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	if opts.ProcessID <= 0 {
		return "", "", nil, errors.New(".NET debug attach requires a positive processId")
	}
	return "coreclr", "attach", map[string]any{
		"type":       "coreclr",
		"request":    "attach",
		"processId":  opts.ProcessID,
		"justMyCode": opts.JustMyCode,
	}, nil
}

func buildPHPDebugLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	port := opts.Port
	if port <= 0 {
		port = 9003
	}
	if port > 65535 {
		return "", "", nil, fmt.Errorf("invalid Xdebug port: %d", port)
	}
	args := map[string]any{
		"type":        "php",
		"request":     "launch",
		"port":        port,
		"stopOnEntry": opts.StopOnEntry,
		"cwd":         opts.Directory,
	}
	if opts.Host != "" {
		args["hostname"] = opts.Host
	}
	if opts.Program != "" {
		args["program"] = opts.Program
	}
	if opts.RuntimeExecutable != "" {
		args["runtimeExecutable"] = opts.RuntimeExecutable
	}
	if len(opts.Arguments) > 0 {
		args["runtimeArgs"] = slices.Clone(opts.Arguments)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	if opts.MaxConnections > 0 {
		args["maxConnections"] = opts.MaxConnections
	}
	if len(opts.PathMappings) > 0 {
		args["pathMappings"] = maps.Clone(opts.PathMappings)
	}
	return "php", "launch", args, nil
}

func buildPHPDebugAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	// Xdebug DAP listens for incoming connections via a "launch" request with port & pathMappings.
	port := opts.Port
	if port <= 0 {
		port = 9003
	}
	if port > 65535 {
		return "", "", nil, fmt.Errorf("invalid Xdebug port: %d", port)
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	args := map[string]any{
		"type":        "php",
		"request":     "launch",
		"hostname":    host,
		"port":        port,
		"stopOnEntry": opts.StopOnEntry,
	}
	if opts.MaxConnections > 0 {
		args["maxConnections"] = opts.MaxConnections
	}
	if len(opts.PathMappings) > 0 {
		args["pathMappings"] = maps.Clone(opts.PathMappings)
	}
	return "php", "launch", args, nil
}

func buildRdbgLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	if strings.TrimSpace(opts.Program) == "" {
		return "", "", nil, errors.New("Ruby debug launch requires a script path")
	}
	cmd := strings.TrimSpace(opts.RuntimeExecutable)
	if cmd == "" {
		cmd = "ruby"
	}
	args := map[string]any{
		"type":        "rdbg",
		"request":     "launch",
		"script":      opts.Program,
		"command":     cmd,
		"cwd":         opts.Directory,
		"useBundler":  opts.UseBundler,
		"stopOnEntry": opts.StopOnEntry,
	}
	if len(opts.Arguments) > 0 {
		args["args"] = slices.Clone(opts.Arguments)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	return "rdbg", "launch", args, nil
}

func buildRdbgAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		return "", "", nil, fmt.Errorf("invalid rdbg attach port: %d", opts.Port)
	}
	return "rdbg", "attach", map[string]any{
		"type":      "rdbg",
		"request":   "attach",
		"debugPort": net.JoinHostPort(host, strconv.Itoa(opts.Port)),
		"localfs":   true,
	}, nil
}

func buildDartDebugLaunchArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	if strings.TrimSpace(opts.Program) == "" && !opts.Flutter {
		return "", "", nil, errors.New("Dart debug launch requires a program path")
	}
	args := map[string]any{
		"type":                          "dart",
		"request":                       "launch",
		"cwd":                           opts.Directory,
		"stopOnEntry":                   opts.StopOnEntry,
		"debugExternalPackageLibraries": !opts.JustMyCode,
		"debugSdkLibraries":             !opts.JustMyCode,
	}
	if opts.Program != "" {
		args["program"] = opts.Program
	}
	if len(opts.Arguments) > 0 {
		args["args"] = slices.Clone(opts.Arguments)
	}
	if len(opts.RuntimeArgs) > 0 {
		args["toolArgs"] = slices.Clone(opts.RuntimeArgs)
	}
	if env := envSliceToMap(opts.Environment); len(env) > 0 {
		args["env"] = env
	}
	if opts.DartSDKPath != "" {
		args["dartSdkPath"] = opts.DartSDKPath
	}
	if opts.FlutterSDKPath != "" {
		args["flutterSdkPath"] = opts.FlutterSDKPath
	}
	return "dart", "launch", args, nil
}

func buildDartDebugAttachArgs(opts LaunchOptions) (string, string, map[string]any, error) {
	args := map[string]any{
		"type":                          "dart",
		"request":                       "attach",
		"cwd":                           opts.Directory,
		"debugExternalPackageLibraries": !opts.JustMyCode,
		"debugSdkLibraries":             !opts.JustMyCode,
	}
	if opts.URL != "" {
		args["vmServiceUri"] = opts.URL
	} else if opts.Port > 0 {
		host := strings.TrimSpace(opts.Host)
		if host == "" {
			host = "127.0.0.1"
		}
		args["vmServiceUri"] = fmt.Sprintf("http://%s:%d/", host, opts.Port)
	}
	if opts.DartSDKPath != "" {
		args["dartSdkPath"] = opts.DartSDKPath
	}
	if opts.FlutterSDKPath != "" {
		args["flutterSdkPath"] = opts.FlutterSDKPath
	}
	return "dart", "attach", args, nil
}
