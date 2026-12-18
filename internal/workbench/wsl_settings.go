package workbench

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (w *workbench) refreshWSLDistros() {
	if w.cx.Env().OS() != core.OSWindows || w.wslLoading.Get() {
		return
	}
	w.wslRequest++
	request := w.wslRequest
	w.wslLoading.Set(true)
	w.wslError.Set("")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		defer cancel()
		distros, err := workspace.ListWSLDistros(ctx, "wsl.exe")
		w.cx.Post(func() {
			if request != w.wslRequest || w.closing.Get() {
				return
			}
			w.wslLoading.Set(false)
			if err != nil {
				w.wslError.Set(err.Error())
				return
			}
			w.wslDistros.Set(distros)
		})
	}()
}
