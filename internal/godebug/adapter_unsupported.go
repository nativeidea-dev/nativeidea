//go:build windows && arm64 && !exp.winarm64

package godebug

import "net"

func startLocalAdapter(net.Conn) (func(), error) {
	return nil, ErrLocalDebugUnsupported
}
