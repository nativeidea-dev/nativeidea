package godebug

import (
	"context"
	"errors"
	"io"
	"net"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
)

// ErrLocalDebugUnsupported reports that in-process Delve debugging is not built
// for the current OS/architecture combination (such as windows/arm64 without
// -tags exp.winarm64). Remote DAP sessions via ConnectRemote remain available.
var ErrLocalDebugUnsupported = errors.New("in-process Delve debugging is not supported on this platform; use a remote debug target or build with -tags exp.winarm64")

// Client is a compatibility facade over internal/dap.Client providing Go Delve
// and Python debugpy helpers while preserving the existing godebug API.
type Client struct {
	*dapclient.Client
}

// FromDAP wraps a language-neutral internal/dap.Client as a godebug.Client facade.
func FromDAP(c *dapclient.Client) *Client {
	if c == nil {
		return nil
	}
	return &Client{Client: c}
}

// Unwrap returns the underlying language-neutral internal/dap.Client.
func (c *Client) Unwrap() *dapclient.Client {
	if c == nil {
		return nil
	}
	return c.Client
}

type Launch struct {
	Directory, Program string
	Arguments          []string
	Environment        []string
	Breakpoints        Breakpoints
}

type RemoteLaunch struct {
	Directory, Program, LocalRoot, RemoteRoot string
	Arguments                                 []string
	Environment                               []string
	Breakpoints                               Breakpoints
}

type RemoteAttach struct {
	Host, LocalRoot, RemoteRoot string
	Port                        int
	Breakpoints                 Breakpoints
}

// New starts an in-process Delve DAP server connected over an in-memory pipe.
func New(owner context.Context) *Client {
	if owner == nil {
		owner = context.Background()
	}
	local, peer := net.Pipe()
	stopAdapter, err := startLocalAdapter(peer)
	if err != nil {
		_ = local.Close()
		_ = peer.Close()
		return &Client{Client: dapclient.NewFailed(err)}
	}
	return &Client{Client: dapclient.NewTransport(owner, local, local, local, stopAdapter, nil)}
}

// NewStdio creates a DAP client speaking over arbitrary read/write streams (e.g. a stdio adapter subprocess).
func NewStdio(owner context.Context, r io.ReadCloser, w io.WriteCloser, onClose func()) *Client {
	return &Client{Client: dapclient.NewStdio(owner, r, w, onClose)}
}

// ConnectRemote opens a DAP connection to a remote DAP server (Delve or debugpy).
// The caller should forward any remote loopback listener through an authenticated
// transport before connecting.
func ConnectRemote(owner context.Context, address string) (*Client, error) {
	c, err := dapclient.ConnectTCP(owner, address)
	if err != nil {
		return nil, err
	}
	return &Client{Client: c}, nil
}

func (c *Client) Launch(ctx context.Context, cfg Launch) error {
	spec, _ := dapclient.DefaultRegistry().ByID("dlv")
	adapterID, reqType, args, err := spec.BuildLaunchArgs(dapclient.LaunchOptions{
		Mode:        "exec",
		Program:     cfg.Program,
		Directory:   cfg.Directory,
		Arguments:   cfg.Arguments,
		Environment: cfg.Environment,
		StopOnEntry: false,
	})
	if err != nil {
		return err
	}
	return c.Client.StartSession(ctx, adapterID, reqType, args, cfg.Breakpoints)
}

// LaunchRemote starts an already-built target through a remote Delve DAP
// server and maps cached local source paths to the remote workspace.
func (c *Client) LaunchRemote(ctx context.Context, cfg RemoteLaunch) error {
	spec, _ := dapclient.DefaultRegistry().ByID("dlv")
	adapterID, reqType, args, err := spec.BuildLaunchArgs(dapclient.LaunchOptions{
		Mode:        "exec",
		Program:     cfg.Program,
		Directory:   cfg.Directory,
		LocalRoot:   cfg.LocalRoot,
		RemoteRoot:  cfg.RemoteRoot,
		Arguments:   cfg.Arguments,
		Environment: cfg.Environment,
		StopOnEntry: false,
	})
	if err != nil {
		return err
	}
	return c.Client.StartSession(ctx, adapterID, reqType, args, cfg.Breakpoints)
}

func (c *Client) AttachRemote(ctx context.Context, cfg RemoteAttach) error {
	spec, _ := dapclient.DefaultRegistry().ByID("dlv")
	adapterID, reqType, args, err := spec.BuildAttachArgs(dapclient.LaunchOptions{
		Host:        cfg.Host,
		Port:        cfg.Port,
		LocalRoot:   cfg.LocalRoot,
		RemoteRoot:  cfg.RemoteRoot,
		StopOnEntry: false,
	})
	if err != nil {
		return err
	}
	return c.Client.StartSession(ctx, adapterID, reqType, args, cfg.Breakpoints)
}
