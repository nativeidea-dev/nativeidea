package procutil

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestTwentyOneCloseCoordinator verifies P2-E (platform-neutral):
// Overlapping Close() calls MUST wait for the first Close() to finish its
// underlying close outside locks, return the exact same error (review-EIO),
// invoke the underlying close function exactly once, and return the same error
// on subsequent sequential Close() calls without closing again.
func TestTwentyOneCloseCoordinator(t *testing.T) {
	t.Run("overlapping-eio-and-sequential-third-close", func(t *testing.T) {
		errReviewEIO := errors.New("review-EIO")

		var (
			mu            sync.Mutex
			coord         closeState
			closeCalls    atomic.Int32
			closeFinished atomic.Bool
			closeEntered  = make(chan struct{})
			releaseClose  = make(chan struct{})
		)

		doClose := func() error {
			mu.Lock()
			done, isFirst := coord.beginLocked()
			mu.Unlock()
			if !isFirst {
				return coord.wait(done)
			}
			return coord.complete(done, func() error {
				closeCalls.Add(1)
				close(closeEntered)
				<-releaseClose
				time.Sleep(15 * time.Millisecond)
				closeFinished.Store(true)
				return errReviewEIO
			})
		}

		res1 := make(chan error, 1)
		res2 := make(chan error, 1)

		go func() { res1 <- doClose() }()
		<-closeEntered
		go func() { res2 <- doClose() }()

		// Neither overlapping Close() may return before the actual close finishes.
		select {
		case err := <-res1:
			t.Fatalf("first Close() returned early with %v before releaseClose", err)
		case err := <-res2:
			t.Fatalf("P2-E violated: second overlapping Close() returned early with %v before first Close() finished", err)
		case <-time.After(50 * time.Millisecond):
		}
		if closeFinished.Load() {
			t.Fatal("closeFinished became true before releaseClose")
		}

		close(releaseClose)

		err1 := <-res1
		if !closeFinished.Load() {
			t.Fatal("first Close() returned before closeFinished was set")
		}
		err2 := <-res2
		if !closeFinished.Load() {
			t.Fatal("second Close() returned before closeFinished was set")
		}
		if !errors.Is(err1, errReviewEIO) || !errors.Is(err2, errReviewEIO) || err1 != err2 {
			t.Fatalf("P2-E violated: err1=%v err2=%v, want both identical review-EIO", err1, err2)
		}
		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("underlying close called %d times, want exactly 1", got)
		}

		// Third sequential Close() after completion returns the same error without closing again.
		err3 := doClose()
		if !errors.Is(err3, errReviewEIO) || err3 != err1 {
			t.Fatalf("third sequential Close() = %v, want %v", err3, err1)
		}
		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("underlying close called %d times after 3rd Close(), want exactly 1", got)
		}
	})

	t.Run("many-concurrent-callers-under-race", func(t *testing.T) {
		errReviewEIO := errors.New("review-EIO")
		var (
			mu         sync.Mutex
			coord      closeState
			closeCalls atomic.Int32
			startCh    = make(chan struct{})
		)
		doClose := func() error {
			mu.Lock()
			done, isFirst := coord.beginLocked()
			mu.Unlock()
			if !isFirst {
				return coord.wait(done)
			}
			return coord.complete(done, func() error {
				closeCalls.Add(1)
				time.Sleep(25 * time.Millisecond)
				return errReviewEIO
			})
		}

		const n = 16
		errs := make([]error, n)
		var wg sync.WaitGroup
		wg.Add(n)
		for i := 0; i < n; i++ {
			go func(idx int) {
				defer wg.Done()
				<-startCh
				errs[idx] = doClose()
			}(i)
		}
		close(startCh)
		wg.Wait()

		if got := closeCalls.Load(); got != 1 {
			t.Fatalf("underlying close called %d times across %d concurrent callers, want 1", got, n)
		}
		for i, err := range errs {
			if !errors.Is(err, errReviewEIO) || err != errs[0] {
				t.Fatalf("caller %d got err=%v, want %v", i, err, errs[0])
			}
		}
	})

	t.Run("panic-in-close-still-unblocks-waiters", func(t *testing.T) {
		var (
			mu           sync.Mutex
			coord        closeState
			closeEntered = make(chan struct{})
			releasePanic = make(chan struct{})
		)
		doClose := func() error {
			mu.Lock()
			done, isFirst := coord.beginLocked()
			mu.Unlock()
			if !isFirst {
				return coord.wait(done)
			}
			return coord.complete(done, func() error {
				close(closeEntered)
				<-releasePanic
				panic("simulated close panic")
			})
		}

		panicCaught := make(chan any, 1)
		go func() {
			defer func() { panicCaught <- recover() }()
			_ = doClose()
		}()
		<-closeEntered

		waiterDone := make(chan error, 1)
		go func() { waiterDone <- doClose() }()
		time.Sleep(15 * time.Millisecond)
		close(releasePanic)

		if r := <-panicCaught; r == nil {
			t.Fatal("expected panic from first caller")
		}
		select {
		case <-waiterDone:
		case <-time.After(2 * time.Second):
			t.Fatal("P2-E violated: concurrent waiter deadlocked after panic in first Close()")
		}
	})
}
