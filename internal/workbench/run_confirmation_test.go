package workbench

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestRerunWaitsForPreviousProcessExit(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	firstStarted := make(chan struct{})
	firstCancelled := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstExited := make(chan struct{})
	secondStarted := make(chan struct{})
	secondExited := make(chan struct{})
	overlapped := make(chan struct{}, 1)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	t.Cleanup(release)
	var invocation atomic.Int32
	run := func(ctx context.Context, _ func(workspace.GoEvent)) (func(), error) {
		switch invocation.Add(1) {
		case 1:
			close(firstStarted)
			<-ctx.Done()
			close(firstCancelled)
			<-releaseFirst
			close(firstExited)
		case 2:
			select {
			case <-firstExited:
			default:
				overlapped <- struct{}{}
			}
			close(secondStarted)
			<-ctx.Done()
			close(secondExited)
		default:
			t.Errorf("unexpected run invocation %d", invocation.Load())
		}
		return nil, nil
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	config := goRunConfig{ID: "rerun-fixture", Name: "Rerun fixture", Task: workspace.GoTask{Kind: workspace.GoRun, Directory: "."}}
	app.Post(func() { w.launchExecution(w.project.Get(), config, run, nil) })
	app.Settle()
	select {
	case <-firstStarted:
	case <-time.After(executionWait):
		t.Fatal("the initial process did not start")
	}
	app.Post(func() { w.launchExecution(w.project.Get(), config, run, w.project.Get().executions.run.Get()) })
	app.WaitFor("id:run.confirmRerun", uiWait)
	app.Press("id:run.confirmRerun.confirm")
	select {
	case <-firstCancelled:
	case <-time.After(executionWait):
		t.Fatal("confirming rerun did not stop the previous process")
	}
	select {
	case <-secondStarted:
		t.Fatal("the replacement process started before the previous process exited")
	case <-time.After(100 * time.Millisecond):
	}

	release()
	started := false
	app.WaitUntil(executionWait, func() bool {
		app.Settle()
		select {
		case <-secondStarted:
			started = true
		default:
		}
		return started
	})
	select {
	case <-overlapped:
		t.Fatal("the replacement process overlapped with the previous process")
	default:
	}
	app.Post(func() {
		if session := w.project.Get().executions.run.Get(); session != nil {
			session.cancel()
		}
	})
	app.Settle()
	select {
	case <-secondExited:
	case <-time.After(executionWait):
		t.Fatal("the replacement process did not stop during test cleanup")
	}
}
