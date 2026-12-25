package workspace

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// GoSDKVersion reports the version selected by this project's Go settings.
func (f *Folder) GoSDKVersion(ctx context.Context) (string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	tool := f.GoSettings().Config(f.Path, f.Path)
	binary, err := tool.Executable()
	if err != nil {
		return "", err
	}
	tool.Env["GOPROXY"] = "off"
	tool.Env["GOTOOLCHAIN"] = "local"
	command := procutil.CommandContext(ctx, binary, "env", "GOVERSION")
	command.Dir = f.Path
	command.Env = tool.CommandEnvironment(os.Environ(), "")
	output, err := command.Output()
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(output))
	return strings.TrimPrefix(version, "go"), nil
}
