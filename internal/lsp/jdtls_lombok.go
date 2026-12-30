package lsp

import (
	"path/filepath"
	"slices"
	"strings"
)

const (
	jdtlsJVMArgPrefix   = "--jvm-arg="
	javaAgentFlagPrefix = "-javaagent:"
)

// FormatJDTLSJVMArg formats a single JVM option for Eclipse JDT.LS's launcher
// (`--jvm-arg=<opt>`), preserving spaces and leading dashes cleanly across
// macOS, Linux, and Windows.
func FormatJDTLSJVMArg(opt string) string {
	return jdtlsJVMArgPrefix + opt
}

// InjectJDTLSLombokArg returns a copy of args configured with
// `--jvm-arg=-javaagent:<jarPath>` for Eclipse JDT.LS.
// Any prior Lombok `-javaagent` argument is replaced so repeated injections are
// idempotent and never duplicate the agent flag. Empty paths or paths containing
// control characters (NUL, CR, LF) are ignored safely.
func InjectJDTLSLombokArg(args []string, jarPath string) []string {
	out := make([]string, 0, len(args)+1)
	for _, arg := range args {
		if isLombokJavaAgentArg(arg) {
			continue
		}
		out = append(out, arg)
	}
	trimmed := strings.TrimSpace(jarPath)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n=") {
		if len(out) == 0 {
			return nil
		}
		return out
	}
	out = append(out, FormatJDTLSJVMArg(javaAgentFlagPrefix+trimmed))
	return out
}

// JDTLSLombokAgentPath extracts the Lombok JAR path from a JDT.LS argument slice
// if a Lombok `-javaagent` option is present.
func JDTLSLombokAgentPath(args []string) string {
	for _, arg := range args {
		if path, ok := extractLombokJavaAgentPath(arg); ok {
			return path
		}
	}
	return ""
}

// HasLombokJavaAgentArg reports whether args already contain a Lombok `-javaagent`
// option (either `--jvm-arg=-javaagent:...` or bare `-javaagent:...`).
func HasLombokJavaAgentArg(args []string) bool {
	return slices.ContainsFunc(args, isLombokJavaAgentArg)
}

func isLombokJavaAgentArg(arg string) bool {
	_, ok := extractLombokJavaAgentPath(arg)
	return ok
}

func extractLombokJavaAgentPath(arg string) (string, bool) {
	val := strings.TrimSpace(arg)
	if strings.HasPrefix(val, jdtlsJVMArgPrefix) {
		val = strings.TrimPrefix(val, jdtlsJVMArgPrefix)
	}
	if !strings.HasPrefix(val, javaAgentFlagPrefix) {
		return "", false
	}
	jar := strings.TrimPrefix(val, javaAgentFlagPrefix)
	// JVM `-javaagent:<jarpath>[=<options>]` splits agent options at `=`; strip
	// any trailing `=<options>` after `.jar` when parsing existing user args.
	// InjectJDTLSLombokArg and ValidateLombokAgentJAR reject JAR paths containing `=`.
	if idx := strings.LastIndex(strings.ToLower(jar), ".jar="); idx >= 0 {
		jar = jar[:idx+4]
	}
	jar = strings.TrimSpace(jar)
	if jar == "" {
		return "", false
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(jar, "\\", "/")))
	if strings.HasPrefix(base, "lombok") && strings.HasSuffix(base, ".jar") {
		return jar, true
	}
	return "", false
}
