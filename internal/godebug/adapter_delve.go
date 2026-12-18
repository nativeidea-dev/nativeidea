//go:build !(windows && arm64 && !exp.winarm64)

package godebug

import (
	"net"

	"github.com/go-delve/delve/service"
	delvedap "github.com/go-delve/delve/service/dap"
	"github.com/go-delve/delve/service/debugger"
)

func startLocalAdapter(peer net.Conn) (func(), error) {
	adapter := delvedap.NewServer(&service.Config{
		Debugger:       debugger.Config{Backend: "default", CheckGoVersion: true},
		DisconnectChan: make(chan struct{}),
	})
	adapter.RunWithClient(peer)
	return adapter.Stop, nil
}
