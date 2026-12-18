//go:build !(windows && arm64 && !exp.winarm64)

package remoteserver

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/go-delve/delve/service"
	delvedap "github.com/go-delve/delve/service/dap"
	"github.com/go-delve/delve/service/debugger"
)

// ServeDAP starts Delve's DAP server on a specific loopback address. The
// caller owns this process and stops it when the remote debug session ends.
func ServeDAP(address string) error {
	host, portText, err := net.SplitHostPort(address)
	port, parseErr := strconv.Atoi(portText)
	if err != nil || parseErr != nil || port < 1 || port > 65535 || host != "127.0.0.1" || strings.ContainsAny(address, "\x00\r\n") {
		return errors.New("remote DAP listener must use an IPv4 loopback address and a valid port")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	disconnected := make(chan struct{})
	server := delvedap.NewServer(&service.Config{
		Debugger: debugger.Config{Backend: "default", CheckGoVersion: true},
		Listener: listener, DisconnectChan: disconnected,
	})
	server.Run()
	if _, err := fmt.Fprintln(os.Stdout, "NATIVEIDEA_DAP_READY"); err != nil {
		server.Stop()
		return err
	}
	<-disconnected
	server.Stop()
	return nil
}
