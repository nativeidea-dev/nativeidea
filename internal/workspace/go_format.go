package workspace

import (
	"go/format"

	gofumpt "mvdan.cc/gofumpt/format"
)

func FormatGoSource(source string, strict bool) (string, error) {
	var formatted []byte
	var err error
	if strict {
		formatted, err = gofumpt.Source([]byte(source), gofumpt.Options{})
	} else {
		formatted, err = format.Source([]byte(source))
	}
	return string(formatted), err
}
