//go:build !darwin || ios

package workbench

import "github.com/nsgo-dev/nsgo/core"

func observeNativeModifierTaps(*core.Scope, func(string, string)) bool { return false }
