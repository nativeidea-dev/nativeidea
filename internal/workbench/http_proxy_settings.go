package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const httpProxyPasswordAccount = "http-proxy-password"

// httpProxyRuntime keeps a thread-safe snapshot of the persisted HTTP proxy
// configuration plus its lazily-loaded keychain password so background HTTP
// transports (toolchain downloads, plugins marketplace, updates, GitHub API)
// can resolve proxies off the UI goroutine without touching reactive signals.
type httpProxyRuntime struct {
	mu             sync.RWMutex
	settings       workspace.HTTPProxySettings
	passwordLoaded bool
	hasSecrets     bool
	secrets        core.Secrets
	transports     []*http.Transport
}

func newHTTPProxyRuntime(cx *core.Scope, persisted *core.Persisted[workspace.HTTPProxySettings]) *httpProxyRuntime {
	rt := &httpProxyRuntime{
		settings:   persisted.Get(),
		hasSecrets: true,
		secrets:    cx.Secrets(),
	}
	cx.Effect(func() {
		next := persisted.Get()
		rt.mu.Lock()
		changed := rt.settings != next
		sameCreds := rt.settings.Host == next.Host &&
			rt.settings.Port == next.Port &&
			rt.settings.Login == next.Login &&
			rt.settings.Authenticate == next.Authenticate
		if sameCreds && rt.passwordLoaded {
			next.Password = rt.settings.Password
		} else {
			rt.passwordLoaded = false
		}
		rt.settings = next
		var transports []*http.Transport
		if changed && len(rt.transports) > 0 {
			transports = append(transports, rt.transports...)
		}
		rt.mu.Unlock()
		for _, tr := range transports {
			tr.CloseIdleConnections()
		}
	})
	return rt
}

func (r *httpProxyRuntime) update(saved workspace.HTTPProxySettings) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.settings = saved
	r.passwordLoaded = true
	transports := append([]*http.Transport(nil), r.transports...)
	r.mu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

func (r *httpProxyRuntime) registerTransport(tr *http.Transport) {
	if r == nil || tr == nil {
		return
	}
	r.mu.Lock()
	if len(r.transports) >= 32 {
		r.transports = r.transports[1:]
	}
	r.transports = append(r.transports, tr)
	r.mu.Unlock()
}

func (r *httpProxyRuntime) snapshot() workspace.HTTPProxySettings {
	if r == nil {
		return workspace.HTTPProxySettings{}
	}
	r.mu.RLock()
	cfg := r.settings
	needsPassword := cfg.Mode == workspace.HTTPProxyManual && cfg.Authenticate && !r.passwordLoaded && r.hasSecrets
	secrets := r.secrets
	r.mu.RUnlock()

	if needsPassword {
		password, _, err := secrets.Get(httpProxyPasswordAccount)
		r.mu.Lock()
		if err == nil && r.settings.Mode == workspace.HTTPProxyManual && r.settings.Authenticate &&
			r.settings.Host == cfg.Host && r.settings.Login == cfg.Login {
			r.settings.Password = password
			r.passwordLoaded = true
			cfg.Password = password
		}
		r.mu.Unlock()
	}
	return cfg
}

func (w *workbench) proxyHTTPTransport() *http.Transport {
	tr := workspace.NewProxyTransport(func() workspace.HTTPProxySettings {
		if w == nil || w.httpProxyRuntime == nil {
			return workspace.HTTPProxySettings{}
		}
		return w.httpProxyRuntime.snapshot()
	})
	if w != nil && w.httpProxyRuntime != nil {
		w.httpProxyRuntime.registerTransport(tr)
	}
	return tr
}

func (w *workbench) proxyHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: w.proxyHTTPTransport(),
	}
}

// proxyDownloadHTTPClient returns a dynamic proxy-aware HTTP client suited for
// streaming large release downloads. Total duration is bounded by request
// context cancellation while transport handshake/header timeouts guard stalls.
func (w *workbench) proxyDownloadHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       0,
		Transport:     w.proxyHTTPTransport(),
		CheckRedirect: toolchain.SafeRedirectPolicy,
	}
}

func (w *workbench) proxyProcessEnv(ctx context.Context) []string {
	var settings workspace.HTTPProxySettings
	if w != nil && w.httpProxyRuntime != nil {
		settings = w.httpProxyRuntime.snapshot()
	}
	return workspace.ApplyProxyEnv(os.Environ(), settings, ctx)
}

func (w *workbench) proxyRouteLabel(ctx context.Context, rawURL string) string {
	var settings workspace.HTTPProxySettings
	if w != nil && w.httpProxyRuntime != nil {
		settings = w.httpProxyRuntime.snapshot()
	}
	return settings.ProxyRouteLabel(ctx, rawURL)
}

func (w *workbench) httpRequestSender() func(context.Context, workspace.HTTPRequest) (workspace.HTTPResponse, error) {
	config, secrets := w.httpProxy.Get(), w.cx.Secrets()
	return func(ctx context.Context, request workspace.HTTPRequest) (workspace.HTTPResponse, error) {
		settings := config
		if settings.Mode == workspace.HTTPProxyManual && settings.Authenticate {
			password, _, err := secrets.Get(httpProxyPasswordAccount)
			if err != nil {
				return workspace.HTTPResponse{}, err
			}
			settings.Password = password
		}
		return settings.Send(ctx, request)
	}
}

type httpProxyCheckPhase uint8

const (
	httpProxyCheckIdle httpProxyCheckPhase = iota
	httpProxyCheckRunning
	httpProxyCheckOK
	httpProxyCheckError
)

type httpProxyAutoStatus struct {
	detecting bool
	summary   string
}

func httpProxyValidationText(tr locales.Messages, err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, workspace.ErrProxyEmptyHost):
		return tr.HttpProxyEmptyHost()
	case errors.Is(err, workspace.ErrProxyInvalidHost):
		return tr.HttpProxyInvalidHost()
	case errors.Is(err, workspace.ErrProxyInvalidPort):
		return tr.HttpProxyInvalidPort()
	case errors.Is(err, workspace.ErrProxyEmptyLogin):
		return tr.HttpProxyEmptyLogin()
	default:
		return err.Error()
	}
}

func (w *workbench) httpProxySettingsForm(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draftChanged := func(change func(*workspace.HTTPProxySettings)) {
		d.draft.Update(func(value workspace.HTTPProxySettings) workspace.HTTPProxySettings {
			change(&value)
			return value
		})
		d.message.Set("")
	}

	autoStatus := core.NewSignal(cx, httpProxyAutoStatus{detecting: true})
	var detectSeq uint64
	refreshAutoProxy := func() {
		detectSeq++
		seq := detectSeq
		autoStatus.Set(httpProxyAutoStatus{detecting: true})
		parentCtx := cx.Context()
		go func() {
			ctx, cancel := context.WithTimeout(parentCtx, 3*time.Second)
			defer cancel()
			detected := workspace.DetectAutoProxy(ctx)
			summary := detected.Summary()
			cx.Post(func() {
				if w.settings != d || detectSeq != seq {
					return
				}
				autoStatus.Set(httpProxyAutoStatus{detecting: false, summary: summary})
			})
		}()
	}
	refreshAutoProxy()

	checkShown := core.NewSignal(cx, false)
	link := core.NewSignal(cx, "")
	checkRun := core.NewSignal(cx, (*requestRun)(nil))
	checkPhase := core.NewSignal(cx, httpProxyCheckPhase(httpProxyCheckIdle))
	checkMessage := core.NewSignal(cx, "")

	invalid := func() bool { return d.draft.Get().Validate() != nil }
	manualDisabled := func() bool { return d.busy.Get() || d.draft.Get().Mode != workspace.HTTPProxyManual }
	authDisabled := func() bool { return manualDisabled() || !d.draft.Get().Authenticate }

	check := func() {
		if invalid() || checkRun.Get() != nil || strings.TrimSpace(link.Get()) == "" {
			return
		}
		settings, target := d.draft.Get(), link.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		run := &requestRun{cancel: cancel}
		checkPhase.Set(httpProxyCheckRunning)
		checkMessage.Set(tr.HttpProxyChecking())
		checkRun.Set(run)
		go func() {
			status, via, err := settings.CheckConnectionDetail(ctx, target)
			cx.Post(func() {
				if ctx.Err() != nil || w.settings != d || checkRun.Get() != run {
					return
				}
				cancel()
				checkRun.Set(nil)
				if err != nil {
					checkPhase.Set(httpProxyCheckError)
					checkMessage.Set(tr.HttpProxyError(w.reason(err)))
				} else {
					checkPhase.Set(httpProxyCheckOK)
					if via != "" {
						checkMessage.Set(tr.HttpProxyConnectedVia(status, via))
					} else {
						checkMessage.Set(tr.HttpProxyConnectedDirect(status))
					}
				}
			})
		}()
	}
	closeCheck := func() {
		if run := checkRun.Get(); run != nil {
			run.cancel()
			checkRun.Set(nil)
		}
		checkPhase.Set(httpProxyCheckIdle)
		checkShown.Set(false)
	}

	modeRadio := func(mode workspace.HTTPProxyMode, id string, label func() string) core.Node {
		return settingsRadio(cx, id, label,
			func() bool { return d.draft.Get().Mode == mode },
			d.busy.Get,
			func() {
				draftChanged(func(p *workspace.HTTPProxySettings) { p.Mode = mode })
				if mode == workspace.HTTPProxyAuto {
					refreshAutoProxy()
				}
			})
	}

	kindRadio := func(socks bool, id, text string) core.Node {
		label := func() string { return text }
		return settingsRadio(cx, id, label,
			func() bool { return d.draft.Get().SOCKS == socks },
			manualDisabled,
			func() {
				draftChanged(func(p *workspace.HTTPProxySettings) {
					if p.SOCKS == socks {
						return
					}
					p.SOCKS = socks
					if socks && (p.Port == 0 || p.Port == 80) {
						p.Port = 1080
					} else if !socks && (p.Port == 0 || p.Port == 1080) {
						p.Port = 80
					}
				})
			})
	}

	fieldRow := func(labelWidth core.Points, id string, label func() string,
		value func(workspace.HTTPProxySettings) string,
		assign func(*workspace.HTTPProxySettings, string),
		off func() bool, masked bool, hint func() string) core.Node {
		input := ui.Input{
			TestID:        id,
			Label:         label(),
			Masked:        masked,
			Disabled:      off,
			NoAutoCorrect: true,
			Style:         core.Style{Width: core.Pt(300), MaxWidth: core.Pct(100)},
			Value:         func() string { return value(d.draft.Get()) },
			OnChange: func(text string) {
				draftChanged(func(settings *workspace.HTTPProxySettings) { assign(settings, text) })
			},
		}
		var control core.Node = input
		if hint != nil {
			control = core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pt(380)}, Children: []core.Node{
				input,
				core.Text{
					ContentFunc: hint,
					Style:       core.Style{FontSize: labelSize},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				},
			}}
		}
		return core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignStart, MaxWidth: core.Pct(100)}), Children: []core.Node{
			core.Text{
				ContentFunc: label,
				Style:       core.Style{Width: core.Pt(labelWidth), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 5}},
				StyleFunc: func() core.Style {
					if off != nil && off() {
						return core.Style{Color: role(cx, "textMuted")()}
					}
					return core.Style{}
				},
			},
			control,
		}}
	}

	autoHintBlock := core.View{Style: core.Style{Gap: 2, Padding: core.Edges{Left: 22}}, Children: []core.Node{
		core.Text{
			ContentFunc: tr.HttpProxyAutoHint,
			Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(480)},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		},
		core.Text{
			TestID: "http-proxy.auto-detected",
			ContentFunc: func() string {
				st := autoStatus.Get()
				if st.detecting {
					return tr.HttpProxyDetecting()
				}
				if st.summary == "" {
					return tr.HttpProxyDetectedDirect()
				}
				return tr.HttpProxyDetected(st.summary)
			},
			Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(480)},
			StyleFunc: func() core.Style {
				st := autoStatus.Get()
				if !st.detecting && st.summary != "" {
					return core.Style{Color: role(cx, "success")()}
				}
				return core.Style{Color: role(cx, "textMuted")()}
			},
		},
	}}

	manualSection := core.View{
		Style: core.Style{Gap: 8, Padding: core.Edges{Left: 22}, AlignItems: core.AlignStart, MaxWidth: core.Pct(100)},
		Children: []core.Node{
			base.RadioGroup{
				TestID:   "http-proxy.type",
				Label:    tr.HttpProxyType(),
				Style:    row.Merge(core.Style{Gap: 16, Wrap: core.Wrap}),
				Children: []core.Node{kindRadio(false, "http-proxy.type.http", "HTTP"), kindRadio(true, "http-proxy.type.socks", "SOCKS")},
			},
			fieldRow(148, "http-proxy.host", tr.HttpProxyHost,
				func(p workspace.HTTPProxySettings) string { return p.Host },
				func(p *workspace.HTTPProxySettings, text string) { p.Host = text },
				manualDisabled, false, nil),
			core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter, MaxWidth: core.Pct(100)}), Children: []core.Node{
				core.Text{
					ContentFunc: tr.HttpProxyPort,
					Style:       core.Style{Width: core.Pt(148), FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						if manualDisabled() {
							return core.Style{Color: role(cx, "textMuted")()}
						}
						return core.Style{}
					},
				},
				ui.NumberInput{
					TestID:   "http-proxy.port",
					Label:    tr.HttpProxyPort(),
					Min:      1,
					Max:      65535,
					Disabled: manualDisabled,
					Style:    core.Style{Width: core.Pt(120)},
					Value:    func() float64 { return float64(d.draft.Get().Port) },
					OnChange: func(port float64) { draftChanged(func(p *workspace.HTTPProxySettings) { p.Port = int(port) }) },
				},
			}},
			fieldRow(148, "http-proxy.exceptions", tr.HttpProxyExceptions,
				func(p workspace.HTTPProxySettings) string { return p.Exceptions },
				func(p *workspace.HTTPProxySettings, text string) { p.Exceptions = text },
				manualDisabled, false, tr.HttpProxyExceptionsHint),
			settingsDependentCheckbox(cx,
				settingsCheckbox(cx, "http-proxy.authentication", tr.HttpProxyAuthentication,
					func() bool { return d.draft.Get().Authenticate },
					func(value bool) { draftChanged(func(p *workspace.HTTPProxySettings) { p.Authenticate = value }) }),
				manualDisabled),
			core.View{
				Style: core.Style{Gap: 8, Padding: core.Edges{Left: 22}, AlignItems: core.AlignStart, MaxWidth: core.Pct(100)},
				Children: []core.Node{
					fieldRow(126, "http-proxy.login", tr.HttpProxyLogin,
						func(p workspace.HTTPProxySettings) string { return p.Login },
						func(p *workspace.HTTPProxySettings, text string) { p.Login = text },
						authDisabled, false, nil),
					fieldRow(126, "http-proxy.password", tr.HttpProxyPassword,
						func(p workspace.HTTPProxySettings) string { return p.Password },
						func(p *workspace.HTTPProxySettings, text string) { p.Password = text },
						authDisabled, true, nil),
				},
			},
		},
	}

	validationNotice := core.Show{
		When: invalid,
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID:      "http-proxy.validation",
				ContentFunc: func() string { return httpProxyValidationText(tr, d.draft.Get().Validate()) },
				Style:       core.Style{FontSize: labelSize, Padding: core.Edges{Left: 22}},
				StyleFunc:   ui.Colored(role(cx, "danger")),
			}
		},
	}

	checkPanel := core.Show{
		When: checkShown.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "http-proxy.check-panel",
				Style: core.Style{
					Gap:          8,
					MaxWidth:     core.Pt(480),
					Width:        core.Pct(100),
					Padding:      core.Symmetric(10, 14),
					BorderWidth:  1,
					CornerRadius: 6,
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.HttpProxyTarget},
					core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: []core.Node{
						ui.Input{
							TestID:        "http-proxy.target",
							Label:         tr.HttpProxyTarget(),
							Placeholder:   "http://",
							Value:         link.Get,
							OnChange:      link.Set,
							AutoFocus:     true,
							NoAutoCorrect: true,
							Style:         core.Style{FlexGrow: 1, MinWidth: core.Pt(180)},
							OnSubmit:      func(string) { check() },
						},
						ui.Button{
							TestID:   "http-proxy.check",
							Text:     tr.HttpProxyCheck(),
							Disabled: func() bool { return invalid() || checkRun.Get() != nil || strings.TrimSpace(link.Get()) == "" },
							OnPress:  check,
						},
						ui.Button{
							TestID:  "http-proxy.check-close",
							Text:    tr.Close(),
							Variant: ui.ButtonOutline,
							OnPress: closeCheck,
						},
					}},
					core.Text{
						TestID:      "http-proxy.check-status",
						LiveRegion:  core.LiveRegionPolite,
						ContentFunc: checkMessage.Get,
						Style:       core.Style{FontSize: labelSize},
						StyleFunc: func() core.Style {
							switch checkPhase.Get() {
							case httpProxyCheckOK:
								return core.Style{Color: role(cx, "success")()}
							case httpProxyCheckError:
								return core.Style{Color: role(cx, "danger")()}
							default:
								return core.Style{Color: role(cx, "textMuted")()}
							}
						},
					},
				},
			}
		},
	}

	return core.Scroll{
		TestID: "settings.httpProxy",
		Style:  fill.Merge(core.Style{Padding: core.Edges{Top: 6, Left: 38, Right: 24, Bottom: 20}}),
		Children: []core.Node{
			core.View{Style: core.Style{Gap: 8, AlignItems: core.AlignStart}, Children: []core.Node{
				base.RadioGroup{
					TestID: "http-proxy.mode",
					Label:  tr.HttpProxy(),
					Style:  core.Style{Gap: 6, AlignItems: core.AlignStart},
					Children: []core.Node{
						modeRadio(workspace.HTTPProxyNone, "http-proxy.none", tr.HttpProxyNone),
						core.View{Style: core.Style{Gap: 4, AlignItems: core.AlignStart}, Children: []core.Node{
							modeRadio(workspace.HTTPProxyAuto, "http-proxy.auto", tr.HttpProxyAuto),
							autoHintBlock,
						}},
						modeRadio(workspace.HTTPProxyManual, "http-proxy.manual", tr.HttpProxyManual),
					},
				},
				manualSection,
				validationNotice,
				core.View{Style: core.Style{Margin: core.Edges{Top: 6}, Gap: 8, AlignItems: core.AlignStart, MaxWidth: core.Pt(480), Width: core.Pct(100)}, Children: []core.Node{
					ui.Button{
						TestID:   "http-proxy.check-open",
						Text:     tr.HttpProxyCheckConnection(),
						Variant:  ui.ButtonOutline,
						Disabled: func() bool { return invalid() || d.busy.Get() },
						OnPress: func() {
							if checkShown.Get() {
								closeCheck()
								return
							}
							checkPhase.Set(httpProxyCheckIdle)
							checkMessage.Set("")
							checkShown.Set(true)
						},
					},
					checkPanel,
				}},
			}},
		},
	}
}
