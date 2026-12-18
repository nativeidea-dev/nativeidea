package godebug

import (
	"context"
	"net"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
)

// NewWithConn creates a DAP client over an established stream connection.
func NewWithConn(owner context.Context, conn net.Conn, terminateOnClose bool) *Client {
	return &Client{Client: dapclient.NewWithConn(owner, conn, terminateOnClose)}
}
