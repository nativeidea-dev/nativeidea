package workbench

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	defaultPluginRunOutputWindow        = 40 * time.Millisecond
	maxPluginRunOutputChunkBytes        = 64 << 10
	maxPluginRunOutputQueueChunks       = 256
	maxPluginFileIconSVGCacheEntries    = 256
	maxPluginFileIconOverridesPerPlugin = 10_000
	maxPluginFileIconDefsPerRequest     = 1024
)

type pluginRunOutputSub struct {
	id          uint64
	pluginID    string
	configTypes []string
	streams     []string
	cb          *nativeext.Callback
	active      bool
}

type runOutputBufferedChunk struct {
	sessionID   string
	configName  string
	configType  string
	stream      string
	text        string
	timestampMS int64
}

type pluginHoverProvider struct {
	pluginID  string
	id        string
	languages []string
	priority  int
	cb        *nativeext.Callback
	gen       uint64
}

type pluginFormattingProvider struct {
	pluginID  string
	id        string
	languages []string
	priority  int
	cb        *nativeext.Callback
	gen       uint64
}

type resolvedPluginFileIcon struct {
	lightSVG *core.SVG
	darkSVG  *core.SVG
}

type pluginFileIconOverrideSet struct {
	pluginID  string
	namespace string
	icons     map[string]resolvedPluginFileIcon
	pathIcons map[string]string
	handle    nativeext.Handle
	gen       uint64
}

type pluginFileIconSVGCacheEntry struct {
	key string
	svg *core.SVG
}

func (s *pluginExtV1State) stopRunOutputCoalescer() {
	if s == nil {
		return
	}
	s.runOutputMu.Lock()
	s.runOutputStopped = true
	if s.runOutputTimer != nil {
		s.runOutputTimer.Stop()
		s.runOutputTimer = nil
	}
	s.runOutputPostScheduled = false
	s.runOutputQueue = nil
	s.runOutputMu.Unlock()
}

func (s *pluginExtV1State) cachedSanitizedFileIconSVG(raw string) (*core.SVG, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if s.fileIconSVGCache == nil {
		s.fileIconSVGCache = make(map[string]*list.Element)
	}
	if s.fileIconSVGLRU == nil {
		s.fileIconSVGLRU = list.New()
	}
	sum := sha256.Sum256([]byte(trimmed))
	key := hex.EncodeToString(sum[:])
	if elem, ok := s.fileIconSVGCache[key]; ok {
		s.fileIconSVGLRU.MoveToFront(elem)
		return elem.Value.(*pluginFileIconSVGCacheEntry).svg, nil
	}
	parsed, err := icons.ParseSanitizedSVG([]byte(trimmed))
	if err != nil {
		return nil, err
	}
	elem := s.fileIconSVGLRU.PushFront(&pluginFileIconSVGCacheEntry{key: key, svg: parsed})
	s.fileIconSVGCache[key] = elem
	for s.fileIconSVGLRU.Len() > maxPluginFileIconSVGCacheEntries {
		back := s.fileIconSVGLRU.Back()
		if back == nil {
			break
		}
		evicted := back.Value.(*pluginFileIconSVGCacheEntry)
		s.fileIconSVGLRU.Remove(back)
		delete(s.fileIconSVGCache, evicted.key)
	}
	return parsed, nil
}

func normalizePluginFileIconPath(projectRoot, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &fs.PathError{Op: "fileIconPath", Path: raw, Err: fs.ErrInvalid}
	}
	if projectRoot != "" {
		return normalizePluginProjectRelPath(projectRoot, trimmed)
	}
	replaced := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(replaced, "/") || (len(replaced) >= 2 && replaced[1] == ':') {
		return "", &fs.PathError{Op: "fileIconPath", Path: raw, Err: fs.ErrInvalid}
	}
	cleanLocal := filepath.Clean(filepath.FromSlash(replaced))
	cleanSlash := filepath.ToSlash(cleanLocal)
	if cleanSlash == "" || cleanSlash == "." || !filepath.IsLocal(cleanLocal) || !fs.ValidPath(cleanSlash) {
		return "", &fs.PathError{Op: "fileIconPath", Path: raw, Err: fs.ErrInvalid}
	}
	return cleanSlash, nil
}

func (ph *pluginHost) registerPhase2Services(opts nativeext.ServiceOptions) {
	ext := ph.ext

	// 1. nativeidea.tasks.v1.subscribeRunOutput
	_ = ph.host.RegisterService(pluginapi.ServiceTasks, pluginapi.MethodTasksSubscribeRunOutput, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RunOutputSubscribeRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid subscribeRunOutput payload: %w", err)
				}
			}
			if !req.HasCallback {
				return nil, fmt.Errorf("subscribeRunOutput requires a callback")
			}
			var streams []string
			for _, st := range payload.Streams {
				norm := strings.ToLower(strings.TrimSpace(st))
				if norm == "" {
					continue
				}
				if norm != pluginapi.RunOutputStreamStdout && norm != pluginapi.RunOutputStreamStderr {
					return nil, fmt.Errorf("unsupported run output stream %q", st)
				}
				if !slices.Contains(streams, norm) {
					streams = append(streams, norm)
				}
			}
			var configTypes []string
			for _, ct := range payload.ConfigTypes {
				if trimmed := strings.TrimSpace(ct); trimmed != "" {
					configTypes = append(configTypes, trimmed)
				}
			}
			ext.nextRunOutputSubID++
			subID := ext.nextRunOutputSubID
			var sub *pluginRunOutputSub
			_, cb, err := sctx.BindHandle(func() {
				if sub != nil {
					sub.active = false
					sub.cb = nil
				}
				if _, existed := ext.runOutputSubs[subID]; existed {
					delete(ext.runOutputSubs, subID)
					ext.runOutputSubCount.Store(int32(len(ext.runOutputSubs)))
				}
				if len(ext.runOutputSubs) == 0 {
					ext.runOutputMu.Lock()
					if ext.runOutputTimer != nil {
						ext.runOutputTimer.Stop()
						ext.runOutputTimer = nil
					}
					ext.runOutputPostScheduled = false
					ext.runOutputQueue = nil
					ext.runOutputMu.Unlock()
				}
			})
			if err != nil {
				return nil, err
			}
			sub = &pluginRunOutputSub{
				id:          subID,
				pluginID:    req.ExtensionID,
				configTypes: configTypes,
				streams:     streams,
				cb:          cb,
				active:      true,
			}
			ext.runOutputSubs[subID] = sub
			ext.runOutputSubCount.Store(int32(len(ext.runOutputSubs)))
			return nil, nil
		})

	// 2. nativeidea.languages.v1.registerHoverProvider
	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterHoverProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterHoverProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerHoverProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("hover provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			ext.providerNextGen++
			gen := ext.providerNextGen
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ext.hoverProviders[key]; ok && cur.gen == gen {
					delete(ext.hoverProviders, key)
					ext.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			ext.hoverProviders[key] = pluginHoverProvider{
				pluginID:  req.ExtensionID,
				id:        payload.ID,
				languages: slices.Clone(payload.Languages),
				priority:  payload.Priority,
				cb:        cb,
				gen:       gen,
			}
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	// 3. nativeidea.languages.v1.registerFormattingProvider
	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterFormattingProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterFormattingProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerFormattingProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("formatting provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			ext.providerNextGen++
			gen := ext.providerNextGen
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ext.formattingProviders[key]; ok && cur.gen == gen {
					delete(ext.formattingProviders, key)
					ext.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			ext.formattingProviders[key] = pluginFormattingProvider{
				pluginID:  req.ExtensionID,
				id:        payload.ID,
				languages: slices.Clone(payload.Languages),
				priority:  payload.Priority,
				cb:        cb,
				gen:       gen,
			}
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	// 4. nativeidea.projectview.v1.setFileIconOverrides
	_ = ph.host.RegisterService(pluginapi.ServiceProjectView, pluginapi.MethodProjectViewSetFileIconOverrides, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.FileIconOverridesRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setFileIconOverrides payload: %w", err)
			}
			ns := strings.TrimSpace(payload.Namespace)
			if ns == "" {
				ns = "default"
			}
			key := req.ExtensionID + "\x00" + ns

			// Empty PathIcons clears overrides for this (pluginID, Namespace) slot
			// idempotently without binding any additional nativeext handle.
			if len(payload.PathIcons) == 0 {
				if cur, exists := ext.fileIconOverrides[key]; exists {
					cur.icons = nil
					cur.pathIcons = nil
					ext.fileIconOverridesRev.Update(func(n uint64) uint64 { return n + 1 })
				}
				return nil, nil
			}

			// Fast pre-check per-plugin entry cap before SVG sanitization and path iteration.
			otherEntries := 0
			for otherKey, set := range ext.fileIconOverrides {
				if otherKey != key && set != nil && set.pluginID == req.ExtensionID {
					otherEntries += len(set.pathIcons)
				}
			}
			if otherEntries+len(payload.PathIcons) > maxPluginFileIconOverridesPerPlugin {
				return nil, fmt.Errorf("setFileIconOverrides exceeds maximum %d entries per plugin (%d)",
					maxPluginFileIconOverridesPerPlugin, otherEntries+len(payload.PathIcons))
			}

			if len(payload.Icons) == 0 {
				return nil, fmt.Errorf("setFileIconOverrides requires icons definitions when path_icons is non-empty")
			}
			if len(payload.Icons) > maxPluginFileIconDefsPerRequest {
				return nil, fmt.Errorf("setFileIconOverrides icons count %d exceeds limit %d",
					len(payload.Icons), maxPluginFileIconDefsPerRequest)
			}

			// Validate and strictly sanitize every SVG/SVGDark before mutating host state.
			resolvedIcons := make(map[string]resolvedPluginFileIcon, len(payload.Icons))
			for iconKey, iconDef := range payload.Icons {
				trimmedKey := strings.TrimSpace(iconKey)
				if trimmedKey == "" {
					return nil, fmt.Errorf("setFileIconOverrides contains empty icon key")
				}
				var (
					lightSVG *core.SVG
					darkSVG  *core.SVG
					err      error
				)
				if strings.TrimSpace(iconDef.SVG) != "" {
					lightSVG, err = ext.cachedSanitizedFileIconSVG(iconDef.SVG)
					if err != nil {
						return nil, fmt.Errorf("file icon %q svg rejected: %w", trimmedKey, err)
					}
				}
				if strings.TrimSpace(iconDef.SVGDark) != "" {
					darkSVG, err = ext.cachedSanitizedFileIconSVG(iconDef.SVGDark)
					if err != nil {
						return nil, fmt.Errorf("file icon %q svg_dark rejected: %w", trimmedKey, err)
					}
					if lightSVG == nil {
						lightSVG = darkSVG
					}
				}
				if lightSVG == nil {
					return nil, fmt.Errorf("file icon %q requires non-empty svg", trimmedKey)
				}
				resolvedIcons[trimmedKey] = resolvedPluginFileIcon{
					lightSVG: lightSVG,
					darkSVG:  darkSVG,
				}
			}

			projectRoot := ""
			if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
				projectRoot = tree.root.Path
			}
			normalizedPaths := make(map[string]string, len(payload.PathIcons))
			for rawPath, iconKey := range payload.PathIcons {
				normPath, err := normalizePluginFileIconPath(projectRoot, rawPath)
				if err != nil {
					return nil, fmt.Errorf("setFileIconOverrides invalid path %q: %w", rawPath, err)
				}
				trimmedIconKey := strings.TrimSpace(iconKey)
				if _, ok := resolvedIcons[trimmedIconKey]; !ok {
					return nil, fmt.Errorf("setFileIconOverrides path %q references unknown icon key %q", normPath, trimmedIconKey)
				}
				normalizedPaths[normPath] = trimmedIconKey
			}

			// Re-verify per-plugin total override entry cap after path normalization.
			if otherEntries+len(normalizedPaths) > maxPluginFileIconOverridesPerPlugin {
				return nil, fmt.Errorf("setFileIconOverrides exceeds maximum %d entries per plugin (%d)",
					maxPluginFileIconOverridesPerPlugin, otherEntries+len(normalizedPaths))
			}

			// Idempotent overwrite by (pluginID, Namespace): reuse the existing bound slot
			// Handle so repeated updates accumulate zero nativeext handles.
			if cur, exists := ext.fileIconOverrides[key]; exists {
				cur.icons = resolvedIcons
				cur.pathIcons = normalizedPaths
				ext.fileIconOverridesRev.Update(func(n uint64) uint64 { return n + 1 })
				return nil, nil
			}

			ext.fileIconNextGen++
			gen := ext.fileIconNextGen
			h, _, err := sctx.BindHandle(func() {
				if cur, ok := ext.fileIconOverrides[key]; ok && cur.gen == gen {
					delete(ext.fileIconOverrides, key)
					ext.fileIconOverridesRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			ext.fileIconBoundHandles++
			ext.fileIconOverrides[key] = &pluginFileIconOverrideSet{
				pluginID:  req.ExtensionID,
				namespace: ns,
				icons:     resolvedIcons,
				pathIcons: normalizedPaths,
				handle:    h,
				gen:       gen,
			}
			ext.fileIconOverridesRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})
}

// --- Run Output Coalescing & Engine-Thread Dispatch ---

func splitPluginRunOutputChunks(text string, maxBytes int) []string {
	if maxBytes <= 0 {
		maxBytes = maxPluginRunOutputChunkBytes
	}
	if len(text) <= maxBytes {
		return []string{text}
	}
	var parts []string
	for len(text) > 0 {
		if len(text) <= maxBytes {
			parts = append(parts, text)
			break
		}
		cut := maxBytes
		// Prefer splitting on a newline in the latter half of the chunk.
		if nl := strings.LastIndexByte(text[:cut], '\n'); nl >= maxBytes/2 {
			cut = nl + 1
		} else {
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			if cut == 0 {
				_, size := utf8.DecodeRuneInString(text)
				if size <= 0 {
					size = 1
				}
				cut = size
			}
		}
		parts = append(parts, text[:cut])
		text = text[cut:]
	}
	return parts
}

func (w *workbench) pluginRunOutputTap(config goRunConfig) func(chunks []runOutput) {
	sessionID := config.ID
	if sessionID == "" {
		sessionID = config.Name
	}
	configName := config.Name
	configType := config.TypeID
	if configType == "" {
		configType = config.BuildTool
	}
	return func(chunks []runOutput) {
		if w == nil || w.plugins == nil || w.plugins.ext == nil || w.plugins.ext.runOutputSubCount.Load() == 0 {
			return
		}
		for _, ch := range chunks {
			if ch.text == "" {
				continue
			}
			var stream string
			switch ch.stream {
			case workspace.GoStdout:
				stream = pluginapi.RunOutputStreamStdout
			case workspace.GoStderr:
				stream = pluginapi.RunOutputStreamStderr
			default:
				continue
			}
			w.emitPluginRunOutput(sessionID, configName, configType, stream, ch.text)
		}
	}
}

// emitPluginRunOutput is a lightweight, non-blocking, goroutine-safe tap that
// coalesces high-frequency stdout/stderr output into bounded (<= 64 KiB) chunks
// over a short window (40 ms default) and dispatches strictly serially on the
// NSGo engine goroutine via cx.Post.
func (w *workbench) emitPluginRunOutput(sessionID, configName, configType, stream, text string) {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || text == "" {
		return
	}
	ext := w.plugins.ext
	if ext.runOutputSubCount.Load() == 0 {
		return
	}
	normStream := strings.ToLower(strings.TrimSpace(stream))
	if normStream != pluginapi.RunOutputStreamStdout && normStream != pluginapi.RunOutputStreamStderr {
		return
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	pieces := splitPluginRunOutputChunks(normalized, maxPluginRunOutputChunkBytes)
	nowMS := time.Now().UnixMilli()

	ext.runOutputMu.Lock()
	if ext.runOutputStopped {
		ext.runOutputMu.Unlock()
		return
	}
	immediate := false
	for _, piece := range pieces {
		if n := len(ext.runOutputQueue); n > 0 {
			last := &ext.runOutputQueue[n-1]
			if last.sessionID == sessionID && last.configName == configName &&
				last.configType == configType && last.stream == normStream &&
				len(last.text)+len(piece) <= maxPluginRunOutputChunkBytes {
				last.text += piece
				last.timestampMS = nowMS
				if len(last.text) >= maxPluginRunOutputChunkBytes {
					immediate = true
				}
				continue
			}
		}
		ext.runOutputQueue = append(ext.runOutputQueue, runOutputBufferedChunk{
			sessionID:   sessionID,
			configName:  configName,
			configType:  configType,
			stream:      normStream,
			text:        piece,
			timestampMS: nowMS,
		})
		if len(piece) >= maxPluginRunOutputChunkBytes {
			immediate = true
		}
	}
	if len(ext.runOutputQueue) > maxPluginRunOutputQueueChunks {
		drop := len(ext.runOutputQueue) - maxPluginRunOutputQueueChunks
		ext.runOutputQueue = append([]runOutputBufferedChunk(nil), ext.runOutputQueue[drop:]...)
		immediate = true
	}

	cx := w.cx
	if cx == nil || cx.Disposed() {
		ext.runOutputQueue = nil
		ext.runOutputMu.Unlock()
		return
	}
	if immediate {
		if ext.runOutputTimer != nil {
			ext.runOutputTimer.Stop()
			ext.runOutputTimer = nil
		}
		if !ext.runOutputPostScheduled {
			ext.runOutputPostScheduled = true
			ext.runOutputMu.Unlock()
			cx.Post(w.flushPluginRunOutput)
			return
		}
		ext.runOutputMu.Unlock()
		return
	}
	if !ext.runOutputPostScheduled && ext.runOutputTimer == nil {
		window := ext.runOutputWindow
		if window <= 0 {
			window = defaultPluginRunOutputWindow
		}
		ext.runOutputTimer = time.AfterFunc(window, func() {
			ext.runOutputMu.Lock()
			ext.runOutputTimer = nil
			if ext.runOutputStopped || len(ext.runOutputQueue) == 0 || ext.runOutputPostScheduled {
				ext.runOutputMu.Unlock()
				return
			}
			ext.runOutputPostScheduled = true
			ext.runOutputMu.Unlock()
			if !cx.Disposed() {
				cx.Post(w.flushPluginRunOutput)
			}
		})
	}
	ext.runOutputMu.Unlock()
}

func (w *workbench) flushPluginRunOutput() {
	if w == nil || w.plugins == nil || w.plugins.ext == nil {
		return
	}
	ext := w.plugins.ext
	ext.runOutputMu.Lock()
	ext.runOutputPostScheduled = false
	if ext.runOutputTimer != nil {
		ext.runOutputTimer.Stop()
		ext.runOutputTimer = nil
	}
	if ext.runOutputStopped || len(ext.runOutputQueue) == 0 {
		ext.runOutputQueue = nil
		ext.runOutputMu.Unlock()
		return
	}
	batch := ext.runOutputQueue
	ext.runOutputQueue = nil
	ext.runOutputMu.Unlock()

	if w.disposed || w.cx == nil || w.cx.Disposed() || len(ext.runOutputSubs) == 0 {
		return
	}
	subIDs := make([]uint64, 0, len(ext.runOutputSubs))
	for id := range ext.runOutputSubs {
		subIDs = append(subIDs, id)
	}
	slices.Sort(subIDs)

	for _, chunk := range batch {
		if len(ext.runOutputSubs) == 0 {
			return
		}
		ev := pluginapi.RunOutputEvent{
			SessionID:   chunk.sessionID,
			ConfigName:  chunk.configName,
			Stream:      chunk.stream,
			Text:        chunk.text,
			TimestampMS: chunk.timestampMS,
		}
		payload, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		for _, id := range subIDs {
			sub := ext.runOutputSubs[id]
			if sub == nil || !sub.active || sub.cb == nil {
				continue
			}
			if len(sub.configTypes) > 0 && !slices.ContainsFunc(sub.configTypes, func(ct string) bool {
				return strings.EqualFold(ct, chunk.configType)
			}) {
				continue
			}
			if len(sub.streams) > 0 && !slices.Contains(sub.streams, chunk.stream) {
				continue
			}
			cur := pluginEngineCallbackInFlight.Add(1)
			for {
				prev := pluginEngineCallbackMaxConc.Load()
				if cur <= prev || pluginEngineCallbackMaxConc.CompareAndSwap(prev, cur) {
					break
				}
			}
			_, _ = sub.cb.InvokeOnce(payload, pluginEventReplyLimit)
			pluginEngineCallbackInFlight.Add(-1)
		}
	}
}

// --- Plugin Hover Providers ---

func (w *workbench) hasPluginHoverProviders(languageID string) bool {
	return len(w.matchingPluginHoverProviders(languageID)) > 0
}

func (w *workbench) matchingPluginHoverProviders(languageID string) []pluginHoverProvider {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.hoverProviders) == 0 {
		return nil
	}
	var out []pluginHoverProvider
	for _, prov := range w.plugins.ext.hoverProviders {
		if prov.cb != nil && pluginLanguageMatches(prov.languages, languageID) {
			out = append(out, prov)
		}
	}
	slices.SortStableFunc(out, func(a, b pluginHoverProvider) int {
		if a.priority != b.priority {
			if a.priority > b.priority {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.pluginID, b.pluginID); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func mergeHoverMarkdown(primary string, extras ...string) string {
	parts := make([]string, 0, 1+len(extras))
	add := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && !slices.Contains(parts, trimmed) {
			parts = append(parts, trimmed)
		}
	}
	add(primary)
	for _, extra := range extras {
		add(extra)
	}
	return strings.Join(parts, "\n\n---\n\n")
}

func invokePluginHoverProviders(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	providers []pluginHoverProvider,
	req pluginapi.HoverProviderRequest,
) (string, *baseeditor.Range, bool) {
	if len(providers) == 0 {
		return "", nil, false
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return "", nil, false
	}
	var (
		blocks []string
		rng    *baseeditor.Range
	)
	for _, prov := range providers {
		if ctx.Err() != nil {
			break
		}
		raw, callErr := invokeCallbackWithContext(ctx, cx, onEngine, stale, prov.cb, payload)
		if callErr != nil || len(raw) == 0 {
			continue
		}
		var resp pluginapi.HoverProviderResponse
		if json.Unmarshal(raw, &resp) != nil || !resp.Handled {
			continue
		}
		if md := strings.TrimSpace(resp.Markdown); md != "" {
			blocks = append(blocks, md)
		}
		if rng == nil && resp.Range != nil &&
			resp.Range.Start.Line >= 0 && resp.Range.Start.Column >= 0 &&
			resp.Range.End.Line >= 0 && resp.Range.End.Column >= 0 {
			r := baseeditor.Range{
				Start: baseeditor.Position{Line: resp.Range.Start.Line, Column: resp.Range.Start.Column},
				End:   baseeditor.Position{Line: resp.Range.End.Line, Column: resp.Range.End.Column},
			}
			if comparePosition(r.Start, r.End) < 0 {
				rng = &r
			}
		}
	}
	merged := mergeHoverMarkdown("", blocks...)
	return merged, rng, merged != ""
}

// --- Plugin Formatting Providers ---

func (w *workbench) hasPluginFormattingProviders(languageID string) bool {
	return len(w.matchingPluginFormattingProviders(languageID)) > 0
}

func (w *workbench) matchingPluginFormattingProviders(languageID string) []pluginFormattingProvider {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.formattingProviders) == 0 {
		return nil
	}
	var out []pluginFormattingProvider
	for _, prov := range w.plugins.ext.formattingProviders {
		if prov.cb != nil && pluginLanguageMatches(prov.languages, languageID) {
			out = append(out, prov)
		}
	}
	slices.SortStableFunc(out, func(a, b pluginFormattingProvider) int {
		if a.priority != b.priority {
			if a.priority > b.priority {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.pluginID, b.pluginID); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func validateAndConvertPluginFormatEdits(path, text string, rawEdits []pluginapi.LanguageTextEdit) ([]workspace.TextEdit, string, error) {
	if len(rawEdits) == 0 {
		return nil, text, nil
	}
	wsEdits := make([]workspace.TextEdit, 0, len(rawEdits))
	for _, e := range rawEdits {
		converted, err := validateLanguageTextEdit(path, e)
		if err != nil {
			return nil, "", err
		}
		wsEdits = append(wsEdits, converted)
	}
	merged, err := workspace.MergeFileEditsStrict(nil, []workspace.FileEdits{{
		Path:  path,
		Edits: wsEdits,
	}})
	if err != nil {
		return nil, "", err
	}
	validated := merged[0].Edits
	after, err := workspace.ApplyTextEdits(text, validated)
	if err != nil {
		return nil, "", fmt.Errorf("%s: formatting edit coordinates out of bounds: %w", path, err)
	}
	return validated, after, nil
}

func invokePluginFormattingProviders(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	providers []pluginFormattingProvider,
	req pluginapi.FormattingProviderRequest,
) ([]pluginapi.LanguageTextEdit, string, bool, error) {
	if len(providers) == 0 {
		return nil, "", false, nil
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, "", false, err
	}
	for _, prov := range providers {
		if ctx.Err() != nil {
			break
		}
		raw, callErr := invokeCallbackWithContext(ctx, cx, onEngine, stale, prov.cb, payload)
		if callErr != nil || len(raw) == 0 {
			continue
		}
		var resp pluginapi.FormattingProviderResponse
		if json.Unmarshal(raw, &resp) != nil || !resp.Handled {
			continue
		}
		_, after, valErr := validateAndConvertPluginFormatEdits(req.Path, req.Text, resp.Edits)
		if valErr != nil {
			return nil, "", true, valErr
		}
		return resp.Edits, after, true, nil
	}
	return nil, "", false, nil
}

// applyPluginFormattingEdits strictly verifies buffer version/content match and
// edit integrity (non-negative, ordered, strictly non-overlapping, valid bounds)
// before applying all edits atomically as a single editor Undo transaction.
func (w *workbench) applyPluginFormattingEdits(
	tree *projectTree,
	tab *buffer,
	expectedVersion uint64,
	expectedText string,
	rawEdits []pluginapi.LanguageTextEdit,
) (bool, error) {
	if w == nil || tab == nil || (tree != nil && w.project.Get() != tree) {
		return false, workspace.ErrChanged
	}
	if tab.isReadOnly() {
		return false, fmt.Errorf("document is read-only")
	}
	if tab.composing.Get() || w.closing.Get() || w.confirming {
		return false, workspace.ErrChanged
	}
	if tab.version.Get() != expectedVersion || tab.text != expectedText {
		return false, workspace.ErrChanged
	}
	edits, after, err := validateAndConvertPluginFormatEdits(filepath.ToSlash(bufferPluginPath(tab)), expectedText, rawEdits)
	if err != nil {
		return false, err
	}
	if len(edits) == 0 || after == expectedText {
		return false, nil
	}
	tab.ref.Edit(workbenchTextEdits(edits))
	if actual := tab.ref.Value(); actual != tab.text {
		w.editorChanged(tab, actual)
	}
	return true, nil
}

// --- Plugin Project View File Icon Overrides ---

func (w *workbench) pluginFileIconOverrideSVG(path string, dark bool) *core.SVG {
	if w == nil || w.plugins == nil || w.plugins.ext == nil {
		return nil
	}
	ext := w.plugins.ext
	if ext.fileIconOverridesRev != nil {
		ext.fileIconOverridesRev.Get()
	}
	if len(ext.fileIconOverrides) == 0 {
		return nil
	}
	projectRoot := ""
	if tree := w.project.Get(); tree != nil && tree.root != nil {
		projectRoot = tree.root.Path
	}
	normPath, err := normalizePluginFileIconPath(projectRoot, path)
	if err != nil {
		return nil
	}
	keys := make([]string, 0, len(ext.fileIconOverrides))
	for k, set := range ext.fileIconOverrides {
		if set != nil && len(set.pathIcons) > 0 {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	for _, k := range keys {
		set := ext.fileIconOverrides[k]
		iconKey, ok := set.pathIcons[normPath]
		if !ok {
			continue
		}
		icon, ok := set.icons[iconKey]
		if !ok {
			continue
		}
		if dark && icon.darkSVG != nil {
			return icon.darkSVG
		}
		if icon.lightSVG != nil {
			return icon.lightSVG
		}
	}
	return nil
}
