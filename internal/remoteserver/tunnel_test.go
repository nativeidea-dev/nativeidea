package remoteserver

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestConnectPipesAFullDuplexTCPStream(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer connection.Close()
		request, err := io.ReadAll(connection)
		if err == nil {
			_, err = connection.Write(append([]byte("reply:"), request...))
		}
		serverDone <- err
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var output strings.Builder
	if err := Connect(ctx, "127.0.0.1", port, strings.NewReader("request"), &output); err != nil {
		t.Fatalf("pipe connection: %v", err)
	}
	if output.String() != "reply:request" {
		t.Fatalf("forwarded response = %q", output.String())
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("echo service: %v", err)
	}
}
