package procutil

// closeState coordinates one-time Close execution across concurrent and
// sequential callers: the first caller runs fn outside any lock and broadcasts
// completion and its combined error via a done channel (always closed via defer
// so waiters never deadlock), while concurrent and subsequent callers wait on
// <-done outside any lock and receive the exact same saved error (P2-E).
type closeState struct {
	started bool
	done    chan struct{}
	err     error
}

// beginLocked must be called with the owning struct's state lock held.
// The first caller receives (done, true); concurrent and subsequent callers
// receive (done, false).
func (c *closeState) beginLocked() (done chan struct{}, isFirst bool) {
	if c.started {
		return c.done, false
	}
	c.started = true
	c.done = make(chan struct{})
	return c.done, true
}

// complete runs fn outside any lock, stores its error before closing done
// (establishing a happens-before edge for all waiters), and guarantees done is
// closed even if fn panics.
func (c *closeState) complete(done chan struct{}, fn func() error) (retErr error) {
	defer func() {
		c.err = retErr
		close(done)
	}()
	retErr = fn()
	return retErr
}

// wait blocks outside any lock until the first caller finishes complete and
// returns the saved close error.
func (c *closeState) wait(done chan struct{}) error {
	if done != nil {
		<-done
	}
	return c.err
}
