//go:build darwin || linux

package workspace

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestOpenTerminalIntegrationPreservesShellArgumentsAndReportsDirectory(t *testing.T) {
	tests := []struct {
		name       string
		command    []string
		files      []string
		need       string
		wantPrefix []string
	}{
		{name: "zsh", command: []string{"/bin/zsh", "--login"}, files: []string{".zshrc"}, need: "file://localhost%s", wantPrefix: []string{"/bin/zsh", "--login"}},
		{name: "bash", command: []string{"/bin/bash", "--noprofile"}, files: []string{"bashrc"}, need: "\\033]7;file://localhost%s\\007", wantPrefix: []string{"/bin/bash", "--noprofile", "--init-file"}},
		{name: "fish", command: []string{"/bin/fish", "--private"}, files: nil, need: "file://localhost%s", wantPrefix: []string{"/bin/fish", "--private", "--init-command"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			integration, err := OpenTerminalIntegration(test.command, []string{"TERM=xterm-256color"})
			if err != nil {
				t.Fatal(err)
			}
			if integration == nil {
				t.Fatal("shell integration was not created")
			}
			t.Cleanup(integration.Close)
			if len(integration.Command) < len(test.wantPrefix) || !slices.Equal(integration.Command[:len(test.wantPrefix)], test.wantPrefix) {
				t.Fatalf("command = %#v, want prefix %#v", integration.Command, test.wantPrefix)
			}
			for _, name := range test.files {
				body, err := readIntegrationFile(integration, name)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(body, test.need) {
					t.Fatalf("%s does not report OSC 7 directory: %q", name, body)
				}
			}
			if test.name == "fish" && !slices.ContainsFunc(integration.Command, func(argument string) bool {
				return strings.Contains(argument, test.need)
			}) {
				t.Fatalf("fish command does not report OSC 7 directory: %#v", integration.Command)
			}
		})
	}
}

func readIntegrationFile(integration *TerminalIntegration, name string) (string, error) {
	data, err := os.ReadFile(integration.directory + "/" + name)
	return string(data), err
}
