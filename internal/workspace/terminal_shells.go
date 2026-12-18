package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func TerminalShellName(path string) string {
	base := filepath.Base(path)
	if strings.HasSuffix(strings.ToLower(base), ".exe") {
		return base[:len(base)-4]
	}
	return base
}

// TerminalShells returns executable shells in the order used by the session menu.
func TerminalShells() []string {
	var shells []string
	seen := make(map[string]bool)
	add := func(path string) {
		resolved, err := exec.LookPath(path)
		if err != nil || !filepath.IsAbs(resolved) {
			return
		}
		key, err := filepath.EvalSymlinks(resolved)
		if err == nil && !seen[key] {
			shells = append(shells, resolved)
			seen[key] = true
		}
	}
	if runtime.GOOS == "windows" {
		for _, shell := range []string{"pwsh.exe", "powershell.exe", "cmd.exe", "wsl.exe"} {
			add(shell)
		}
		if comspec := os.Getenv("COMSPEC"); comspec != "" {
			add(comspec)
		}
		for _, variable := range []string{"ProgramFiles", "ProgramW6432"} {
			if dir := os.Getenv(variable); dir != "" {
				add(filepath.Join(dir, "Git", "bin", "bash.exe"))
			}
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			add(filepath.Join(local, "Programs", "Git", "bin", "bash.exe"))
		}
		return shells
	}
	login := os.Getenv("SHELL")
	if login == "" {
		if runtime.GOOS == "darwin" {
			login = "/bin/zsh"
		} else if bash, err := exec.LookPath("/bin/bash"); err == nil {
			login = bash
		} else {
			login = "/bin/sh"
		}
	}
	add(login)
	listed, _ := os.ReadFile("/etc/shells")
	for _, name := range []string{"zsh", "bash", "fish", "nu", "pwsh"} {
		for line := range strings.SplitSeq(string(listed), "\n") {
			path := strings.TrimSpace(line)
			if filepath.IsAbs(path) && TerminalShellName(path) == name {
				add(path)
			}
		}
		add(name)
	}
	return shells
}
