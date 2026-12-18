//go:build !darwin

package workbench

import "testing"

func orderWelcomeCaptureWindow(t *testing.T, previous uintptr, _ string) uintptr {
	t.Helper()
	return previous
}
