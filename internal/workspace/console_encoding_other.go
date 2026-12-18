//go:build !windows

package workspace

import "os"

func platformFallbackConsoleEncoding() string {
	return LocaleFallbackConsoleEncoding(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG"))
}
