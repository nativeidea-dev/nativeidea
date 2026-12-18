//go:build !darwin && !linux

package workspace

func OpenTerminalIntegration(command, env []string) (*TerminalIntegration, error) {
	return nil, nil
}
