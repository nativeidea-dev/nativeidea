//go:build windows && arm64 && !exp.winarm64

package remoteserver

import "errors"

// ServeDAP reports that in-process Delve DAP serving is unavailable on
// windows/arm64 unless built with -tags exp.winarm64.
func ServeDAP(string) error {
	return errors.New("in-process Delve DAP server is not supported on windows/arm64 unless built with -tags exp.winarm64")
}
