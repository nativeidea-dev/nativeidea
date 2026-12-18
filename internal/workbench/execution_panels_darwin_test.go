package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func init() {
	takeExecutionScreenshot = func(t *testing.T, app *nsgotest.App, name string) {
		t.Helper()
		if nsgotest.Target() != "macos" {
			return
		}
		if captureIsBlack(app.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		if captureIsBlack(app.Capture()) {
			t.Fatalf("the workbench returned a black bitmap for %s", name)
		}
		app.Screenshot(name)
	}
}
