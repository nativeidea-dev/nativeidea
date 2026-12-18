// Command nativeidea-server is the headless Go workbench service deployed to remote hosts.
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Printf("nativeidea-server %s (protocol %d)\n", remoteserver.Version, remoteserver.ProtocolVersion)
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "--connect" {
		port, err := strconv.Atoi(os.Args[3])
		if err != nil || port < 1 || port > 65535 {
			fmt.Fprintln(os.Stderr, "usage: nativeidea-server --connect <host> <port>")
			os.Exit(2)
		}
		if err := remoteserver.Connect(context.Background(), os.Args[2], port, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--dap" {
		if err := remoteserver.ServeDAP(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 2 || os.Args[1] != "--stdio" {
		fmt.Fprintln(os.Stderr, "usage: nativeidea-server --stdio | --version | --connect <host> <port> | --dap <127.0.0.1:port>")
		os.Exit(2)
	}
	if err := remoteserver.Serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
