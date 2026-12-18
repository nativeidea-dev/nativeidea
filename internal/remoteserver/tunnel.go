package remoteserver

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
)

// Connect pipes its input and output to one TCP destination. It is used by
// container port forwarding, where docker exec supplies the two streams.
func Connect(ctx context.Context, host string, port int, input io.Reader, output io.Writer) error {
	if host == "" || port < 1 || port > 65535 {
		return errors.New("TCP destination is invalid")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer connection.Close()
	type transferResult struct {
		input bool
		err   error
	}
	completed := make(chan transferResult, 2)
	go func() {
		_, err := io.Copy(connection, input)
		if halfCloser, ok := connection.(interface{ CloseWrite() error }); ok {
			_ = halfCloser.CloseWrite()
		}
		completed <- transferResult{input: true, err: err}
	}()
	go func() {
		_, err := io.Copy(output, connection)
		completed <- transferResult{err: err}
	}()
	var first, second transferResult
	select {
	case first = <-completed:
		if first.input {
			select {
			case second = <-completed:
			case <-ctx.Done():
				_ = connection.Close()
				second = <-completed
			}
		} else {
			_ = connection.Close()
			second = <-completed
		}
	case <-ctx.Done():
		_ = connection.Close()
		first, second = <-completed, <-completed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if first.err != nil {
		return first.err
	}
	if second.err != nil {
		return second.err
	}
	return nil
}
