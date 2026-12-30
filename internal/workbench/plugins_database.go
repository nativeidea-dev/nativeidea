package workbench

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

const (
	maxDatabaseDataSources           = 256
	maxDatabaseSchemas               = 1024
	maxDatabaseListTables            = 2000
	maxDatabaseListTotalColumns      = 20000
	maxDatabaseListColumnsBytes      = 3 << 20 // leave >= 1 MiB headroom for remaining table summaries
	maxDatabaseListResponseBytes     = 4 << 20 // hard cap well below 16 MiB C-ABI limit
	maxDatabaseDescribeResponseBytes = 6 << 20 // hard cap well below 16 MiB C-ABI limit while fitting 1000x4KB comments
	maxDatabaseTableColumns          = 1000
	maxDatabaseTableIndexes          = 256
	maxDatabaseTableForeignKeys      = 256
	maxDatabaseIndexColumns          = 32
	maxDatabaseForeignKeyColumns     = 32
	maxDatabaseCommentBytes          = 4096
	maxDatabaseProviderIDLen         = 256
	maxDatabaseIdentifierLen         = 256
	maxDatabaseTypeLen               = 256
	maxDatabaseDefaultExprLen        = 1024
	maxDatabaseFilterItems           = 256
	maxDatabaseQueuedEvents          = 1024
	maxDatabaseRequestPayloadBytes   = 256 << 10 // 256 KiB cap before JSON unmarshaling
)

type pluginDatabaseProvider struct {
	id         string
	pluginID   string
	engines    []string
	cb         *nativeext.Callback
	testInvoke func([]byte) ([]byte, error)
	active     atomic.Bool
	gen        uint64
}

func (p *pluginDatabaseProvider) isActive() bool {
	return p != nil && p.active.Load() && (p.cb != nil || p.testInvoke != nil)
}

type pluginDatabaseSub struct {
	id            uint64
	pluginID      string
	dataSourceIDs map[string]struct{}
	kinds         map[string]struct{}
	cb            *nativeext.Callback
	testInvoke    func([]byte) ([]byte, error)
	active        atomic.Bool
}

func (s *pluginDatabaseSub) isActive() bool {
	return s != nil && s.active.Load() && (s.cb != nil || s.testInvoke != nil)
}

type pluginDatabaseDSRoute struct {
	providerID string
	rawDSID    string
}

type pluginDatabaseTarget struct {
	provider   *pluginDatabaseProvider
	rawDSID    string
	publicDSID string
}

// pluginDatabaseState holds engine-goroutine-owned state for the
// nativeidea.database.v1 host-brokered read-only schema service.
type pluginDatabaseState struct {
	providers       map[string]*pluginDatabaseProvider
	providerOrder   []string
	nextProviderGen uint64

	subs      map[uint64]*pluginDatabaseSub
	nextSubID uint64

	dsRoutes map[string]pluginDatabaseDSRoute

	inProviderDispatch bool

	eventQueue       []pluginapi.DatabaseSchemaChangeEvent
	eventQueueRoot   string
	eventFlushQueued bool
	queueGen         uint64
	disposed         atomic.Bool

	lastProjectRoot    string
	lastProjectTrusted bool
}

func newPluginDatabaseState() *pluginDatabaseState {
	return &pluginDatabaseState{
		providers: make(map[string]*pluginDatabaseProvider),
		subs:      make(map[uint64]*pluginDatabaseSub),
		dsRoutes:  make(map[string]pluginDatabaseDSRoute),
	}
}

func (s *pluginDatabaseState) clearPendingEventsAndRoutes() {
	if s == nil {
		return
	}
	s.dsRoutes = make(map[string]pluginDatabaseDSRoute)
	s.eventQueue = s.eventQueue[:0]
	s.eventQueueRoot = ""
	s.eventFlushQueued = false
	s.queueGen++
}

func (s *pluginDatabaseState) reset() {
	if s == nil {
		return
	}
	for _, p := range s.providers {
		if p != nil {
			p.active.Store(false)
			p.cb = nil
			p.testInvoke = nil
		}
	}
	for _, sub := range s.subs {
		if sub != nil {
			sub.active.Store(false)
			sub.cb = nil
			sub.testInvoke = nil
		}
	}
	s.providers = make(map[string]*pluginDatabaseProvider)
	s.providerOrder = nil
	s.subs = make(map[uint64]*pluginDatabaseSub)
	s.dsRoutes = make(map[string]pluginDatabaseDSRoute)
	s.inProviderDispatch = false
	s.eventQueue = nil
	s.eventQueueRoot = ""
	s.eventFlushQueued = false
	s.queueGen++
	s.lastProjectRoot = ""
	s.lastProjectTrusted = false
	s.disposed.Store(false)
}

func (s *pluginDatabaseState) dispose() {
	if s == nil {
		return
	}
	s.reset()
	s.disposed.Store(true)
}

func (s *pluginDatabaseState) snapshotProviders() []*pluginDatabaseProvider {
	if s == nil || len(s.providerOrder) == 0 {
		return nil
	}
	out := make([]*pluginDatabaseProvider, 0, len(s.providerOrder))
	for _, id := range s.providerOrder {
		if p, ok := s.providers[id]; ok && p.isActive() {
			out = append(out, p)
		}
	}
	return out
}

func (s *pluginDatabaseState) removeRoutesForProvider(providerID string) {
	if s == nil || providerID == "" {
		return
	}
	for key, route := range s.dsRoutes {
		if route.providerID == providerID {
			delete(s.dsRoutes, key)
		}
	}
}

func (s *pluginDatabaseState) publicDataSourceID(providerID, rawDSID string) string {
	if rawDSID == "" {
		return ""
	}
	if s != nil {
		if route, ok := s.dsRoutes[rawDSID]; ok && route.providerID != providerID {
			if other, exists := s.providers[route.providerID]; exists && other.isActive() {
				return providerID + "::" + rawDSID
			}
		}
	}
	return rawDSID
}

func (ph *pluginHost) currentDatabaseWorkspace() (string, bool) {
	if ph == nil || ph.w == nil || ph.w.disposed {
		return "", false
	}
	tree := ph.w.project.GetUntracked()
	if tree == nil || tree.root == nil {
		return "", false
	}
	return tree.root.Path, tree.trusted.GetUntracked()
}

func (ph *pluginHost) isDatabaseWorkspaceTrusted() bool {
	root, trusted := ph.currentDatabaseWorkspace()
	return root != "" && trusted
}

func checkDatabaseRequestPayloadSize(op string, payload []byte) error {
	if len(payload) > maxDatabaseRequestPayloadBytes {
		return pluginInvalidArgError(op, fmt.Sprintf("request payload exceeds %d bytes", maxDatabaseRequestPayloadBytes))
	}
	return nil
}

func containsASCIIControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateDatabaseHostIdentifier(op, field, value string, required bool, maxLen int) (string, error) {
	if !utf8.ValidString(value) {
		return "", pluginInvalidArgError(op, fmt.Sprintf("%s must be valid UTF-8", field))
	}
	if containsASCIIControl(value) {
		return "", pluginInvalidArgError(op, fmt.Sprintf("%s must not contain control characters", field))
	}
	trimmed := strings.TrimSpace(value)
	if required && trimmed == "" {
		return "", pluginInvalidArgError(op, fmt.Sprintf("%s is required", field))
	}
	if maxLen > 0 && len(trimmed) > maxLen {
		return "", pluginInvalidArgError(op, fmt.Sprintf("%s length exceeds %d bytes", field, maxLen))
	}
	return trimmed, nil
}

func normalizeDatabaseFilterSlice(op, field string, values []string, lowercase bool, maxItemLen int) ([]string, error) {
	if len(values) > maxDatabaseFilterItems {
		return nil, pluginInvalidArgError(op, fmt.Sprintf("%s exceeds %d items", field, maxDatabaseFilterItems))
	}
	var out []string
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		if !utf8.ValidString(raw) {
			return nil, pluginInvalidArgError(op, fmt.Sprintf("%s must be valid UTF-8", field))
		}
		if containsASCIIControl(raw) {
			return nil, pluginInvalidArgError(op, fmt.Sprintf("%s must not contain control characters", field))
		}
		norm := strings.TrimSpace(raw)
		if norm == "" {
			continue
		}
		if maxItemLen > 0 && len(norm) > maxItemLen {
			return nil, pluginInvalidArgError(op, fmt.Sprintf("%s item length exceeds %d bytes", field, maxItemLen))
		}
		if lowercase {
			norm = strings.ToLower(norm)
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

func sliceToStringSet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		out[v] = struct{}{}
	}
	return out
}

func isAllowedProviderDatabaseEventKind(kind string) bool {
	switch kind {
	case pluginapi.DatabaseEventDataSourceConnected,
		pluginapi.DatabaseEventDataSourceDisconnected,
		pluginapi.DatabaseEventDataSourceRemoved,
		pluginapi.DatabaseEventActiveDataSourceChanged,
		pluginapi.DatabaseEventSchemaUpdated,
		pluginapi.DatabaseEventTableDetailsLoaded:
		return true
	default:
		return false
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// sanitizeDatabaseString strips invalid UTF-8 bytes and all ASCII control
// characters (0x00..0x1f and 0x7f) and caps the result to maxBytes on a UTF-8
// rune boundary.
func sanitizeDatabaseString(s string, maxBytes int) string {
	if s == "" || maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if containsASCIIControl(s) {
		var b strings.Builder
		b.Grow(min(len(s), maxBytes))
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c < 0x20 || c == 0x7f {
				continue
			}
			b.WriteByte(c)
		}
		s = b.String()
	}
	return truncateUTF8Bytes(s, maxBytes)
}

func sanitizeDatabaseComment(s string) string {
	return sanitizeDatabaseString(s, maxDatabaseCommentBytes)
}

// sanitizeDatabaseName applies unified path, URI, query, fragment, and
// credential stripping across ALL database engines so host OS paths and
// credentialed DSNs can never cross the schema firewall.
func sanitizeDatabaseName(raw string) string {
	s := strings.TrimSpace(sanitizeDatabaseString(raw, maxDatabaseDefaultExprLen))
	if s == "" {
		return ""
	}
	// Strip #fragment and ?query first (including for SQLite and all URI forms).
	if before, _, ok := strings.Cut(s, "#"); ok {
		s = before
	}
	if before, _, ok := strings.Cut(s, "?"); ok {
		s = before
	}
	// Strip trailing semicolon parameters (e.g., JDBC H2 / SQL Server options).
	if before, _, ok := strings.Cut(s, ";"); ok {
		s = before
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	// Reject key=value connection strings (space-, semicolon-, tab-, or
	// newline-delimited, or bare key=value); ?query, #fragment, and ;params
	// have already been stripped above.
	if strings.Contains(s, "=") {
		return ""
	}

	// Normalize Windows backslashes for uniform URI/path parsing.
	s = strings.ReplaceAll(s, "\\", "/")

	// Strip leading "jdbc:" prefix (e.g. jdbc:postgresql://..., jdbc:h2:file:..., jdbc:sqlite:...).
	if len(s) >= 5 && strings.EqualFold(s[:5], "jdbc:") {
		s = s[5:]
		if idx := strings.Index(s, "://"); idx > 0 {
			s = s[idx:]
		} else if colon := strings.IndexByte(s, ':'); colon > 0 {
			s = s[colon+1:]
		}
	}

	// Handle URI with authority ("scheme://[user[:pass]@]host[:port]/path") or "file://...".
	if idx := strings.Index(s, "://"); idx >= 0 {
		scheme := strings.ToLower(s[:idx])
		rest := s[idx+3:]
		if scheme == "file" {
			if !strings.HasPrefix(rest, "/") {
				if slash := strings.IndexByte(rest, '/'); slash >= 0 {
					rest = rest[slash:]
				} else {
					return ""
				}
			}
			s = rest
		} else {
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				s = rest[slash+1:]
			} else {
				return ""
			}
		}
	} else {
		if len(s) >= 5 && strings.EqualFold(s[:5], "file:") {
			s = s[5:]
		}
		if at := strings.IndexByte(s, '@'); at >= 0 {
			afterAt := s[at+1:]
			if slash := strings.IndexByte(afterAt, '/'); slash >= 0 {
				s = afterAt[slash+1:]
			} else {
				return ""
			}
		}
	}

	s = strings.TrimSpace(s)
	if strings.EqualFold(s, ":memory:") {
		return ":memory:"
	}

	// Strip Windows drive prefix (e.g. "C:/...", "/C:/...", "C:file.db").
	trimmedLeading := strings.TrimLeft(s, "/")
	if len(trimmedLeading) >= 2 && trimmedLeading[1] == ':' &&
		((trimmedLeading[0] >= 'a' && trimmedLeading[0] <= 'z') || (trimmedLeading[0] >= 'A' && trimmedLeading[0] <= 'Z')) {
		s = trimmedLeading[2:]
	}

	// Reduce any remaining path to a strict safe basename.
	if strings.Contains(s, "/") {
		if strings.HasSuffix(s, "/") {
			return ""
		}
		base := path.Base(s)
		if base == "" || base == "." || base == "/" || base == ".." {
			return ""
		}
		s = base
	}

	if s == "" || s == "." || s == ".." || s == "/" || strings.Contains(s, "@") {
		return ""
	}
	return truncateUTF8Bytes(s, maxDatabaseIdentifierLen)
}

func sanitizeDatabaseDataSourceInfo(
	raw pluginapi.DatabaseDataSourceInfo,
	providerID, providerPluginID string,
) (pluginapi.DatabaseDataSourceInfo, bool) {
	if !utf8.ValidString(raw.ID) || containsASCIIControl(raw.ID) {
		return pluginapi.DatabaseDataSourceInfo{}, false
	}
	id := strings.TrimSpace(raw.ID)
	if id == "" || len(id) > maxDatabaseIdentifierLen || strings.Contains(id, "::") {
		return pluginapi.DatabaseDataSourceInfo{}, false
	}
	engine := strings.TrimSpace(sanitizeDatabaseString(raw.Engine, maxDatabaseTypeLen))
	dbName := sanitizeDatabaseName(raw.Database)
	return pluginapi.DatabaseDataSourceInfo{
		ID:               id,
		Name:             strings.TrimSpace(sanitizeDatabaseString(raw.Name, maxDatabaseIdentifierLen)),
		Engine:           engine,
		IsSQL:            raw.IsSQL,
		Database:         dbName,
		DefaultSchema:    strings.TrimSpace(sanitizeDatabaseString(raw.DefaultSchema, maxDatabaseIdentifierLen)),
		Connected:        raw.Connected,
		ReadOnly:         raw.ReadOnly,
		IsActive:         raw.IsActive,
		ColorTag:         strings.TrimSpace(sanitizeDatabaseString(raw.ColorTag, maxDatabaseTypeLen)),
		ProviderID:       providerID,
		ProviderPluginID: providerPluginID,
	}, true
}

func sanitizeDatabaseColumns(raw []pluginapi.DatabaseColumnInfo, maxCols int) ([]pluginapi.DatabaseColumnInfo, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	if maxCols <= 0 {
		return nil, true
	}
	truncated := len(raw) > maxCols
	limit := min(len(raw), maxCols)
	out := make([]pluginapi.DatabaseColumnInfo, 0, limit)
	for i := range limit {
		c := raw[i]
		out = append(out, pluginapi.DatabaseColumnInfo{
			Name:          sanitizeDatabaseString(c.Name, maxDatabaseIdentifierLen),
			DataType:      sanitizeDatabaseString(c.DataType, maxDatabaseTypeLen),
			Nullable:      c.Nullable,
			DefaultExpr:   sanitizeDatabaseString(c.DefaultExpr, maxDatabaseDefaultExprLen),
			HasDefault:    c.HasDefault,
			PrimaryKey:    c.PrimaryKey,
			AutoIncrement: c.AutoIncrement,
			Comment:       sanitizeDatabaseComment(c.Comment),
			Ordinal:       c.Ordinal,
		})
	}
	return out, truncated
}

func sanitizeStringSliceCapped(raw []string, maxItems, maxItemBytes int) []string {
	if len(raw) == 0 || maxItems <= 0 {
		return nil
	}
	limit := min(len(raw), maxItems)
	out := make([]string, limit)
	for i := range limit {
		out[i] = sanitizeDatabaseString(raw[i], maxItemBytes)
	}
	return out
}

func sanitizeDatabaseIndexes(raw []pluginapi.DatabaseIndexInfo) []pluginapi.DatabaseIndexInfo {
	if len(raw) == 0 {
		return nil
	}
	limit := min(len(raw), maxDatabaseTableIndexes)
	out := make([]pluginapi.DatabaseIndexInfo, 0, limit)
	for i := range limit {
		idx := raw[i]
		out = append(out, pluginapi.DatabaseIndexInfo{
			Name:    sanitizeDatabaseString(idx.Name, maxDatabaseIdentifierLen),
			Columns: sanitizeStringSliceCapped(idx.Columns, maxDatabaseIndexColumns, maxDatabaseIdentifierLen),
			Unique:  idx.Unique,
			Primary: idx.Primary,
			Type:    sanitizeDatabaseString(idx.Type, maxDatabaseTypeLen),
		})
	}
	return out
}

func sanitizeDatabaseForeignKeys(raw []pluginapi.DatabaseForeignKeyInfo) []pluginapi.DatabaseForeignKeyInfo {
	if len(raw) == 0 {
		return nil
	}
	limit := min(len(raw), maxDatabaseTableForeignKeys)
	out := make([]pluginapi.DatabaseForeignKeyInfo, 0, limit)
	for i := range limit {
		fk := raw[i]
		out = append(out, pluginapi.DatabaseForeignKeyInfo{
			Name:       sanitizeDatabaseString(fk.Name, maxDatabaseIdentifierLen),
			Columns:    sanitizeStringSliceCapped(fk.Columns, maxDatabaseForeignKeyColumns, maxDatabaseIdentifierLen),
			RefSchema:  sanitizeDatabaseString(fk.RefSchema, maxDatabaseIdentifierLen),
			RefTable:   sanitizeDatabaseString(fk.RefTable, maxDatabaseIdentifierLen),
			RefColumns: sanitizeStringSliceCapped(fk.RefColumns, maxDatabaseForeignKeyColumns, maxDatabaseIdentifierLen),
			OnUpdate:   sanitizeDatabaseString(fk.OnUpdate, maxDatabaseTypeLen),
			OnDelete:   sanitizeDatabaseString(fk.OnDelete, maxDatabaseTypeLen),
		})
	}
	return out
}

func sanitizeDatabaseSchemas(raw []pluginapi.DatabaseSchemaSummary) ([]pluginapi.DatabaseSchemaSummary, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	truncated := len(raw) > maxDatabaseSchemas
	limit := min(len(raw), maxDatabaseSchemas)
	out := make([]pluginapi.DatabaseSchemaSummary, 0, limit)
	for i := range limit {
		s := raw[i]
		count := max(s.TableCount, 0)
		out = append(out, pluginapi.DatabaseSchemaSummary{
			Name:       sanitizeDatabaseString(s.Name, maxDatabaseIdentifierLen),
			IsDefault:  s.IsDefault,
			TableCount: count,
		})
	}
	return out, truncated
}

func isDatabaseViewKind(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	return norm == pluginapi.DatabaseTableKindView || norm == pluginapi.DatabaseTableKindMaterializedView
}

func sanitizeDatabaseTableSummaryNoCols(raw pluginapi.DatabaseTableSummary) pluginapi.DatabaseTableSummary {
	return pluginapi.DatabaseTableSummary{
		Schema:        sanitizeDatabaseString(raw.Schema, maxDatabaseIdentifierLen),
		Name:          sanitizeDatabaseString(raw.Name, maxDatabaseIdentifierLen),
		Kind:          sanitizeDatabaseString(raw.Kind, maxDatabaseTypeLen),
		Comment:       sanitizeDatabaseComment(raw.Comment),
		RowEstimate:   raw.RowEstimate,
		DetailsLoaded: raw.DetailsLoaded,
	}
}

func sanitizeDatabaseTableSchema(raw *pluginapi.DatabaseTableSchema) *pluginapi.DatabaseTableSchema {
	if raw == nil {
		return nil
	}
	cols, _ := sanitizeDatabaseColumns(raw.Columns, maxDatabaseTableColumns)
	return &pluginapi.DatabaseTableSchema{
		Schema:        sanitizeDatabaseString(raw.Schema, maxDatabaseIdentifierLen),
		Name:          sanitizeDatabaseString(raw.Name, maxDatabaseIdentifierLen),
		Kind:          sanitizeDatabaseString(raw.Kind, maxDatabaseTypeLen),
		Comment:       sanitizeDatabaseComment(raw.Comment),
		RowEstimate:   raw.RowEstimate,
		DetailsLoaded: raw.DetailsLoaded,
		Columns:       cols,
		Indexes:       sanitizeDatabaseIndexes(raw.Indexes),
		ForeignKeys:   sanitizeDatabaseForeignKeys(raw.ForeignKeys),
	}
}

func marshalBoundedDescribeTableResponse(resp pluginapi.DescribeDatabaseTableResponse) ([]byte, error) {
	out, err := json.Marshal(resp)
	if err != nil || len(out) <= maxDatabaseDescribeResponseBytes || resp.Table == nil {
		return out, err
	}
	// Progressively trim optional large fields if an adversarial provider packed
	// JSON-escaped payloads past the response cap, preserving table comment first.
	for i := range resp.Table.Columns {
		resp.Table.Columns[i].Comment = ""
	}
	out, err = json.Marshal(resp)
	if err != nil || len(out) <= maxDatabaseDescribeResponseBytes {
		return out, err
	}
	resp.Table.Comment = ""
	resp.Table.ForeignKeys = nil
	resp.Table.Indexes = nil
	out, err = json.Marshal(resp)
	if err != nil || len(out) <= maxDatabaseDescribeResponseBytes {
		return out, err
	}
	for len(resp.Table.Columns) > 0 && len(out) > maxDatabaseDescribeResponseBytes {
		resp.Table.Columns = resp.Table.Columns[:len(resp.Table.Columns)/2]
		resp.DetailsLoaded = false
		resp.Table.DetailsLoaded = false
		out, err = json.Marshal(resp)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func databaseProviderMatchesEngines(provEngines, reqEngines []string) bool {
	if len(reqEngines) == 0 || len(provEngines) == 0 {
		return true
	}
	for _, re := range reqEngines {
		if slices.Contains(provEngines, re) {
			return true
		}
	}
	return false
}

func (ph *pluginHost) invokeDatabaseProvider(
	prov *pluginDatabaseProvider,
	req pluginapi.DatabaseSchemaProviderRequest,
) (resp pluginapi.DatabaseSchemaProviderResponse, err error) {
	if ph == nil || ph.database == nil || ph.database.disposed.Load() {
		return pluginapi.DatabaseSchemaProviderResponse{}, nativeext.ErrDisposed
	}
	db := ph.database
	if db.inProviderDispatch {
		return pluginapi.DatabaseSchemaProviderResponse{}, nativeext.ErrBusy
	}
	if !prov.isActive() {
		return pluginapi.DatabaseSchemaProviderResponse{}, nativeext.ErrNotFound
	}
	payload, marshalErr := json.Marshal(req)
	if marshalErr != nil {
		return pluginapi.DatabaseSchemaProviderResponse{}, marshalErr
	}

	db.inProviderDispatch = true
	defer func() {
		db.inProviderDispatch = false
		if r := recover(); r != nil {
			resp = pluginapi.DatabaseSchemaProviderResponse{}
			err = fmt.Errorf("database schema provider %q panicked: %v", prov.id, r)
		}
	}()

	var raw []byte
	if prov.testInvoke != nil {
		raw, err = prov.testInvoke(payload)
	} else {
		raw, err = prov.cb.Invoke(payload)
	}
	if err != nil {
		return pluginapi.DatabaseSchemaProviderResponse{}, err
	}
	if len(raw) == 0 {
		return pluginapi.DatabaseSchemaProviderResponse{}, nil
	}
	if unmarshalErr := json.Unmarshal(raw, &resp); unmarshalErr != nil {
		return pluginapi.DatabaseSchemaProviderResponse{}, fmt.Errorf("decode provider %q response: %w", prov.id, unmarshalErr)
	}
	return resp, nil
}

func invokeDatabaseSubscriberSafe(sub *pluginDatabaseSub, payload []byte) {
	if !sub.isActive() {
		return
	}
	defer func() {
		_ = recover()
	}()
	if sub.testInvoke != nil {
		_, _ = sub.testInvoke(payload)
		return
	}
	_, _ = sub.cb.InvokeOnce(payload, pluginEventReplyLimit)
}

func (ph *pluginHost) enqueueDatabaseSchemaEvent(ev pluginapi.DatabaseSchemaChangeEvent) {
	if ph == nil || ph.database == nil || ph.database.disposed.Load() || ph.w == nil || ph.w.disposed || ph.w.cx == nil || ph.w.cx.Disposed() {
		return
	}
	// Fail-closed: suppress schema change notifications while workspace is untrusted.
	curRoot, curTrusted := ph.currentDatabaseWorkspace()
	if curRoot == "" || !curTrusted {
		return
	}
	db := ph.database
	if db.eventQueueRoot != "" && db.eventQueueRoot != curRoot {
		db.clearPendingEventsAndRoutes()
	}
	db.eventQueueRoot = curRoot
	if len(db.eventQueue) >= maxDatabaseQueuedEvents {
		copy(db.eventQueue, db.eventQueue[1:])
		db.eventQueue[len(db.eventQueue)-1] = ev
	} else {
		db.eventQueue = append(db.eventQueue, ev)
	}
	if db.eventFlushQueued {
		return
	}
	db.eventFlushQueued = true
	gen := db.queueGen
	ph.w.cx.Post(func() {
		ph.flushDatabaseSchemaEvents(gen)
	})
}

func (ph *pluginHost) flushDatabaseSchemaEvents(gen uint64) {
	if ph == nil || ph.database == nil || ph.database.disposed.Load() || ph.w == nil || ph.w.disposed || ph.w.cx == nil || ph.w.cx.Disposed() {
		return
	}
	db := ph.database
	if db.queueGen != gen {
		return
	}
	expectedRoot := db.eventQueueRoot
	batch := make([]pluginapi.DatabaseSchemaChangeEvent, len(db.eventQueue))
	copy(batch, db.eventQueue)
	db.eventQueue = db.eventQueue[:0]
	db.eventQueueRoot = ""
	db.eventFlushQueued = false
	curRoot, curTrusted := ph.currentDatabaseWorkspace()
	if len(batch) == 0 || curRoot == "" || !curTrusted || (expectedRoot != "" && curRoot != expectedRoot) || len(db.subs) == 0 {
		if expectedRoot != "" && curRoot != expectedRoot {
			db.dsRoutes = make(map[string]pluginDatabaseDSRoute)
		}
		return
	}

	subIDs := make([]uint64, 0, len(db.subs))
	for id := range db.subs {
		subIDs = append(subIDs, id)
	}
	slices.Sort(subIDs)

	for _, ev := range batch {
		curRoot, curTrusted = ph.currentDatabaseWorkspace()
		if db.disposed.Load() || db.queueGen != gen || curRoot == "" || !curTrusted || (expectedRoot != "" && curRoot != expectedRoot) || len(db.subs) == 0 {
			return
		}
		payload, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		for _, id := range subIDs {
			sub := db.subs[id]
			if !sub.isActive() {
				continue
			}
			if len(sub.kinds) > 0 {
				if _, ok := sub.kinds[ev.Kind]; !ok {
					continue
				}
			}
			if len(sub.dataSourceIDs) > 0 {
				if _, ok := sub.dataSourceIDs[ev.DataSourceID]; !ok {
					continue
				}
			}
			invokeDatabaseSubscriberSafe(sub, payload)
		}
	}
}

func (ph *pluginHost) unregisterDatabaseProvider(providerID, pluginID string, gen uint64) {
	if ph == nil || ph.database == nil || ph.database.disposed.Load() {
		return
	}
	db := ph.database
	cur, ok := db.providers[providerID]
	if !ok || cur == nil || cur.pluginID != pluginID || cur.gen != gen {
		return
	}
	cur.active.Store(false)
	cur.cb = nil
	cur.testInvoke = nil
	delete(db.providers, providerID)
	db.providerOrder = slices.DeleteFunc(db.providerOrder, func(id string) bool { return id == providerID })
	db.removeRoutesForProvider(providerID)
	ph.enqueueDatabaseSchemaEvent(pluginapi.DatabaseSchemaChangeEvent{
		ProviderID:       providerID,
		ProviderPluginID: pluginID,
		Kind:             pluginapi.DatabaseEventProviderRemoved,
	})
}

func (ph *pluginHost) aggregateDatabaseDataSources(
	req pluginapi.ListDatabaseDataSourcesRequest,
	normEngines []string,
) []pluginapi.DatabaseDataSourceInfo {
	db := ph.database
	providers := db.snapshotProviders()
	if len(providers) == 0 {
		return nil
	}
	unfiltered := !req.ConnectedOnly && !req.SQLOnly && len(normEngines) == 0
	provReq := pluginapi.DatabaseSchemaProviderRequest{
		Op:            pluginapi.DatabaseProviderOpListDataSources,
		ConnectedOnly: req.ConnectedOnly,
		SQLOnly:       req.SQLOnly,
		Engines:       normEngines,
	}

	rawOwners := make(map[string]string)
	var out []pluginapi.DatabaseDataSourceInfo

	for _, prov := range providers {
		if len(out) >= maxDatabaseDataSources {
			break
		}
		if !prov.isActive() || !databaseProviderMatchesEngines(prov.engines, normEngines) {
			continue
		}
		provResp, err := ph.invokeDatabaseProvider(prov, provReq)
		if err != nil || !prov.isActive() || db.disposed.Load() {
			continue
		}
		if unfiltered {
			db.removeRoutesForProvider(prov.id)
		}
		for i, rawDS := range provResp.DataSources {
			if i >= maxDatabaseDataSources || len(out) >= maxDatabaseDataSources {
				break
			}
			clean, ok := sanitizeDatabaseDataSourceInfo(rawDS, prov.id, prov.pluginID)
			if !ok {
				continue
			}
			rawID := clean.ID
			publicID := rawID
			if owner, taken := rawOwners[rawID]; taken && owner != prov.id {
				publicID = prov.id + "::" + rawID
			} else if route, exists := db.dsRoutes[rawID]; exists && route.providerID != prov.id {
				if other, ok := db.providers[route.providerID]; ok && other.isActive() {
					publicID = prov.id + "::" + rawID
				}
			}
			if publicID == rawID {
				rawOwners[rawID] = prov.id
			}
			clean.ID = publicID
			db.dsRoutes[publicID] = pluginDatabaseDSRoute{
				providerID: prov.id,
				rawDSID:    rawID,
			}

			// Host-side filter enforcement (defense-in-depth).
			if req.ConnectedOnly && !clean.Connected {
				continue
			}
			if req.SQLOnly && !clean.IsSQL {
				continue
			}
			if len(normEngines) > 0 && !slices.Contains(normEngines, strings.ToLower(clean.Engine)) {
				continue
			}
			out = append(out, clean)
		}
	}
	return out
}

func (ph *pluginHost) resolveDatabaseTarget(dsID string) (pluginDatabaseTarget, bool) {
	db := ph.database
	if db == nil || len(db.providerOrder) == 0 {
		return pluginDatabaseTarget{}, false
	}

	// Explicit data source ID routing.
	if dsID != "" {
		// Qualified IDs (<providerID>::<rawDSID>) MUST ALWAYS be parsed first
		// and routed strictly to db.providers[providerID] so another provider
		// can never hijack or shadow a qualified route via db.dsRoutes.
		if provID, rawID, hasSep := strings.Cut(dsID, "::"); hasSep {
			if provID == "" || strings.TrimSpace(rawID) == "" || strings.Contains(rawID, "::") {
				return pluginDatabaseTarget{}, false
			}
			if prov, exists := db.providers[provID]; exists && prov.isActive() {
				return pluginDatabaseTarget{
					provider:   prov,
					rawDSID:    rawID,
					publicDSID: dsID,
				}, true
			}
			return pluginDatabaseTarget{}, false
		}

		if route, ok := db.dsRoutes[dsID]; ok {
			if prov, exists := db.providers[route.providerID]; exists && prov.isActive() {
				return pluginDatabaseTarget{
					provider:   prov,
					rawDSID:    route.rawDSID,
					publicDSID: dsID,
				}, true
			}
		}
		// On-demand discovery if the consumer skipped listDataSources first.
		_ = ph.aggregateDatabaseDataSources(pluginapi.ListDatabaseDataSourcesRequest{}, nil)
		if route, ok := db.dsRoutes[dsID]; ok {
			if prov, exists := db.providers[route.providerID]; exists && prov.isActive() {
				return pluginDatabaseTarget{
					provider:   prov,
					rawDSID:    route.rawDSID,
					publicDSID: dsID,
				}, true
			}
		}
		return pluginDatabaseTarget{}, false
	}

	// Empty DataSourceID -> pick the first provider reporting IsActive && Connected && IsSQL,
	// falling back to the first Connected && IsSQL data source.
	sources := ph.aggregateDatabaseDataSources(pluginapi.ListDatabaseDataSourcesRequest{
		ConnectedOnly: true,
		SQLOnly:       true,
	}, nil)
	var fallback *pluginapi.DatabaseDataSourceInfo
	for i := range sources {
		ds := &sources[i]
		if !ds.Connected || !ds.IsSQL {
			continue
		}
		if ds.IsActive {
			if target, ok := ph.resolveKnownRoute(ds.ID, ds.ProviderID); ok {
				return target, true
			}
		}
		if fallback == nil {
			fallback = ds
		}
	}
	if fallback != nil {
		return ph.resolveKnownRoute(fallback.ID, fallback.ProviderID)
	}
	return pluginDatabaseTarget{}, false
}

func (ph *pluginHost) resolveKnownRoute(publicDSID, providerID string) (pluginDatabaseTarget, bool) {
	db := ph.database
	if provID, rawID, hasSep := strings.Cut(publicDSID, "::"); hasSep {
		if provID == "" || strings.TrimSpace(rawID) == "" || strings.Contains(rawID, "::") {
			return pluginDatabaseTarget{}, false
		}
		if prov, exists := db.providers[provID]; exists && prov.isActive() {
			return pluginDatabaseTarget{
				provider:   prov,
				rawDSID:    rawID,
				publicDSID: publicDSID,
			}, true
		}
		return pluginDatabaseTarget{}, false
	}
	if route, ok := db.dsRoutes[publicDSID]; ok {
		if prov, exists := db.providers[route.providerID]; exists && prov.isActive() {
			return pluginDatabaseTarget{
				provider:   prov,
				rawDSID:    route.rawDSID,
				publicDSID: publicDSID,
			}, true
		}
	}
	if prov, exists := db.providers[providerID]; exists && prov.isActive() {
		return pluginDatabaseTarget{
			provider:   prov,
			rawDSID:    publicDSID,
			publicDSID: publicDSID,
		}, true
	}
	return pluginDatabaseTarget{}, false
}

// buildBoundedListTablesResponse constructs a sanitized, byte- and column-budgeted
// ListDatabaseTablesResponse guaranteed not to exceed maxDatabaseListResponseBytes.
func buildBoundedListTablesResponse(
	resolvedDSID string,
	req pluginapi.ListDatabaseTablesRequest,
	provResp pluginapi.DatabaseSchemaProviderResponse,
) ([]byte, error) {
	schemas, schemasTruncated := sanitizeDatabaseSchemas(provResp.Schemas)
	resp := pluginapi.ListDatabaseTablesResponse{
		Available:     true,
		DataSourceID:  resolvedDSID,
		Engine:        sanitizeDatabaseString(strings.TrimSpace(provResp.Engine), maxDatabaseTypeLen),
		DefaultSchema: sanitizeDatabaseString(strings.TrimSpace(provResp.DefaultSchema), maxDatabaseIdentifierLen),
		Schemas:       schemas,
		Truncated:     provResp.Truncated || schemasTruncated,
	}

	// Measure base JSON envelope with Truncated=true so budget accounting never
	// underestimates once truncation flips to true.
	probe := resp
	probe.Truncated = true
	baseJSON, err := json.Marshal(probe)
	if err != nil {
		return nil, err
	}
	usedBytes := len(baseJSON) + 32 // headroom for `"tables":[...]` wrapper
	if usedBytes > maxDatabaseListResponseBytes {
		resp.Schemas = nil
		resp.Truncated = true
		probe = resp
		baseJSON, err = json.Marshal(probe)
		if err != nil {
			return nil, err
		}
		usedBytes = len(baseJSON) + 32
	}

	totalCols := 0
	columnsBudgetExhausted := false

	for _, rawTbl := range provResp.Tables {
		if !req.IncludeViews && isDatabaseViewKind(rawTbl.Kind) {
			continue
		}
		if len(resp.Tables) >= maxDatabaseListTables {
			resp.Truncated = true
			break
		}

		tbl := sanitizeDatabaseTableSummaryNoCols(rawTbl)
		if req.IncludeColumns && rawTbl.DetailsLoaded && len(rawTbl.Columns) > 0 {
			if columnsBudgetExhausted {
				tbl.Columns = nil
				tbl.DetailsLoaded = false
				resp.Truncated = true
			} else {
				cols, colTrunc := sanitizeDatabaseColumns(rawTbl.Columns, maxDatabaseTableColumns)
				if colTrunc {
					resp.Truncated = true
				}
				if totalCols+len(cols) > maxDatabaseListTotalColumns {
					columnsBudgetExhausted = true
					tbl.Columns = nil
					tbl.DetailsLoaded = false
					resp.Truncated = true
				} else {
					withCols := tbl
					withCols.Columns = cols
					encoded, encErr := json.Marshal(withCols)
					if encErr == nil && usedBytes+len(encoded)+1 <= maxDatabaseListColumnsBytes {
						resp.Tables = append(resp.Tables, withCols)
						totalCols += len(cols)
						usedBytes += len(encoded) + 1
						continue
					}
					// Byte budget for inline columns exhausted; retain table metadata without columns.
					columnsBudgetExhausted = true
					tbl.Columns = nil
					tbl.DetailsLoaded = false
					resp.Truncated = true
				}
			}
		}

		encoded, encErr := json.Marshal(tbl)
		if encErr != nil {
			continue
		}
		if usedBytes+len(encoded)+1 > maxDatabaseListResponseBytes {
			resp.Truncated = true
			break
		}
		resp.Tables = append(resp.Tables, tbl)
		usedBytes += len(encoded) + 1
	}

	out, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	for len(out) > maxDatabaseListResponseBytes && len(resp.Tables) > 0 {
		resp.Tables = resp.Tables[:len(resp.Tables)-1]
		resp.Truncated = true
		out, err = json.Marshal(resp)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// registerDatabaseServices registers the nativeidea.database.v1 host-brokered
// read-only schema service on the NSGo engine goroutine (ThreadSafe: false).
func (ph *pluginHost) registerDatabaseServices(opts nativeext.ServiceOptions) {
	db := ph.database

	// 1. nativeidea.database.v1.registerSchemaProvider
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseRegisterSchemaProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.registerSchemaProvider"
			if err := checkDatabaseRequestPayloadSize(op, req.Payload); err != nil {
				return nil, err
			}
			var payload pluginapi.RegisterDatabaseSchemaProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError(op, "invalid JSON payload")
			}
			providerID, err := validateDatabaseHostIdentifier(op, "id", payload.ID, true, maxDatabaseProviderIDLen)
			if err != nil {
				return nil, err
			}
			if strings.Contains(providerID, "::") {
				return nil, pluginInvalidArgError(op, "id must not contain '::'")
			}
			if !req.HasCallback {
				return nil, pluginInvalidArgError(op, "provider callback is required")
			}
			engines, err := normalizeDatabaseFilterSlice(op, "engines", payload.Engines, true, maxDatabaseTypeLen)
			if err != nil {
				return nil, err
			}
			if existing, exists := db.providers[providerID]; exists && existing.isActive() && existing.pluginID != req.ExtensionID {
				return nil, pluginInvalidArgError(op, fmt.Sprintf("provider %q is owned by another plugin", providerID))
			}

			db.nextProviderGen++
			gen := db.nextProviderGen
			_, cb, err := sctx.BindHandle(func() {
				ph.unregisterDatabaseProvider(providerID, req.ExtensionID, gen)
			})
			if err != nil {
				return nil, err
			}

			if prev, existed := db.providers[providerID]; existed && prev != nil {
				prev.active.Store(false)
				prev.cb = nil
				db.removeRoutesForProvider(providerID)
			}
			prov := &pluginDatabaseProvider{
				id:       providerID,
				pluginID: req.ExtensionID,
				engines:  engines,
				cb:       cb,
				gen:      gen,
			}
			prov.active.Store(true)
			db.providers[providerID] = prov
			if !slices.Contains(db.providerOrder, providerID) {
				db.providerOrder = append(db.providerOrder, providerID)
			}

			ph.enqueueDatabaseSchemaEvent(pluginapi.DatabaseSchemaChangeEvent{
				ProviderID:       providerID,
				ProviderPluginID: req.ExtensionID,
				Kind:             pluginapi.DatabaseEventProviderRegistered,
			})
			return nil, nil
		})

	// 2. nativeidea.database.v1.notifySchemaChanged
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseNotifySchemaChanged, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.notifySchemaChanged"
			if err := checkDatabaseRequestPayloadSize(op, req.Payload); err != nil {
				return nil, err
			}
			var payload pluginapi.NotifyDatabaseSchemaChangedRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError(op, "invalid JSON payload")
			}
			providerID, err := validateDatabaseHostIdentifier(op, "provider_id", payload.ProviderID, true, maxDatabaseProviderIDLen)
			if err != nil {
				return nil, err
			}
			kind, err := validateDatabaseHostIdentifier(op, "kind", payload.Kind, true, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			if !isAllowedProviderDatabaseEventKind(kind) {
				return nil, pluginInvalidArgError(op, fmt.Sprintf("unsupported schema change event kind %q", kind))
			}
			dsID, err := validateDatabaseHostIdentifier(op, "data_source_id", payload.DataSourceID, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			if strings.Contains(dsID, "::") {
				return nil, pluginInvalidArgError(op, "data_source_id must not contain '::'")
			}
			schemaName, err := validateDatabaseHostIdentifier(op, "schema", payload.Schema, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			tableName, err := validateDatabaseHostIdentifier(op, "table", payload.Table, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}

			prov, ok := db.providers[providerID]
			if !ok || !prov.isActive() || prov.pluginID != req.ExtensionID {
				return nil, pluginInvalidArgError(op, fmt.Sprintf("provider %q is not registered by plugin %q", providerID, req.ExtensionID))
			}

			publicDSID := db.publicDataSourceID(prov.id, dsID)
			if kind == pluginapi.DatabaseEventDataSourceRemoved && dsID != "" {
				if route, exists := db.dsRoutes[publicDSID]; exists && route.providerID == prov.id {
					delete(db.dsRoutes, publicDSID)
				}
				if route, exists := db.dsRoutes[dsID]; exists && route.providerID == prov.id {
					delete(db.dsRoutes, dsID)
				}
			}

			// Fail-closed: suppress notification fan-out while workspace is untrusted.
			if !ph.isDatabaseWorkspaceTrusted() {
				return nil, nil
			}

			ph.enqueueDatabaseSchemaEvent(pluginapi.DatabaseSchemaChangeEvent{
				ProviderID:       prov.id,
				ProviderPluginID: prov.pluginID,
				Kind:             kind,
				DataSourceID:     publicDSID,
				Schema:           schemaName,
				Table:            tableName,
				Revision:         payload.Revision,
			})
			return nil, nil
		})

	// 3. nativeidea.database.v1.listDataSources
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseListDataSources, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.listDataSources"
			if err := checkDatabaseRequestPayloadSize(op, req.Payload); err != nil {
				return nil, err
			}
			var payload pluginapi.ListDatabaseDataSourcesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, pluginInvalidArgError(op, "invalid JSON payload")
				}
			}
			normEngines, err := normalizeDatabaseFilterSlice(op, "engines", payload.Engines, true, maxDatabaseTypeLen)
			if err != nil {
				return nil, err
			}
			if db.inProviderDispatch {
				return nil, nativeext.ErrBusy
			}
			if !ph.isDatabaseWorkspaceTrusted() || len(db.snapshotProviders()) == 0 {
				return json.Marshal(pluginapi.ListDatabaseDataSourcesResponse{Available: false})
			}

			sources := ph.aggregateDatabaseDataSources(payload, normEngines)
			return json.Marshal(pluginapi.ListDatabaseDataSourcesResponse{
				Available:   true,
				DataSources: sources,
			})
		})

	// 4. nativeidea.database.v1.listTables
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseListTables, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.listTables"
			if err := checkDatabaseRequestPayloadSize(op, req.Payload); err != nil {
				return nil, err
			}
			var payload pluginapi.ListDatabaseTablesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, pluginInvalidArgError(op, "invalid JSON payload")
				}
			}
			dsID, err := validateDatabaseHostIdentifier(op, "data_source_id", payload.DataSourceID, false, maxDatabaseProviderIDLen+2+maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			schemaName, err := validateDatabaseHostIdentifier(op, "schema", payload.Schema, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			if db.inProviderDispatch {
				return nil, nativeext.ErrBusy
			}
			if !ph.isDatabaseWorkspaceTrusted() || len(db.snapshotProviders()) == 0 {
				return json.Marshal(pluginapi.ListDatabaseTablesResponse{Available: false})
			}

			target, found := ph.resolveDatabaseTarget(dsID)
			if !found {
				return json.Marshal(pluginapi.ListDatabaseTablesResponse{Available: true})
			}

			provResp, err := ph.invokeDatabaseProvider(target.provider, pluginapi.DatabaseSchemaProviderRequest{
				Op:             pluginapi.DatabaseProviderOpListTables,
				DataSourceID:   target.rawDSID,
				Schema:         schemaName,
				IncludeViews:   payload.IncludeViews,
				IncludeColumns: payload.IncludeColumns,
			})
			if err != nil {
				return nil, err
			}

			resolvedDSID := target.publicDSID
			if resolvedDSID == "" {
				resolvedDSID = sanitizeDatabaseString(strings.TrimSpace(provResp.DataSourceID), maxDatabaseIdentifierLen)
			}
			return buildBoundedListTablesResponse(resolvedDSID, payload, provResp)
		})

	// 5. nativeidea.database.v1.describeTable
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseDescribeTable, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.describeTable"
			if err := checkDatabaseRequestPayloadSize(op, req.Payload); err != nil {
				return nil, err
			}
			var payload pluginapi.DescribeDatabaseTableRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError(op, "invalid JSON payload")
			}
			dsID, err := validateDatabaseHostIdentifier(op, "data_source_id", payload.DataSourceID, false, maxDatabaseProviderIDLen+2+maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			schemaName, err := validateDatabaseHostIdentifier(op, "schema", payload.Schema, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			tableName, err := validateDatabaseHostIdentifier(op, "table", payload.Table, true, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			if db.inProviderDispatch {
				return nil, nativeext.ErrBusy
			}
			if !ph.isDatabaseWorkspaceTrusted() || len(db.snapshotProviders()) == 0 {
				return json.Marshal(pluginapi.DescribeDatabaseTableResponse{
					Available:     false,
					Found:         false,
					DetailsLoaded: false,
				})
			}

			target, found := ph.resolveDatabaseTarget(dsID)
			if !found {
				return json.Marshal(pluginapi.DescribeDatabaseTableResponse{
					Available:     true,
					Found:         false,
					DetailsLoaded: false,
				})
			}

			provResp, err := ph.invokeDatabaseProvider(target.provider, pluginapi.DatabaseSchemaProviderRequest{
				Op:             pluginapi.DatabaseProviderOpDescribeTable,
				DataSourceID:   target.rawDSID,
				Schema:         schemaName,
				Table:          tableName,
				FetchIfMissing: payload.FetchIfMissing,
			})
			if err != nil {
				return nil, err
			}

			var tbl *pluginapi.DatabaseTableSchema
			if provResp.Found {
				tbl = sanitizeDatabaseTableSchema(provResp.Table)
			}
			tableFound := provResp.Found && tbl != nil
			detailsLoaded := false
			loading := false
			if tableFound {
				detailsLoaded = provResp.DetailsLoaded && tbl.DetailsLoaded
				tbl.DetailsLoaded = detailsLoaded
				loading = provResp.Loading && !detailsLoaded
			}
			resolvedDSID := target.publicDSID
			if resolvedDSID == "" {
				resolvedDSID = sanitizeDatabaseString(strings.TrimSpace(provResp.DataSourceID), maxDatabaseIdentifierLen)
			}
			return marshalBoundedDescribeTableResponse(pluginapi.DescribeDatabaseTableResponse{
				Available:     true,
				Found:         tableFound,
				DetailsLoaded: detailsLoaded,
				Loading:       loading,
				DataSourceID:  resolvedDSID,
				Engine:        sanitizeDatabaseString(strings.TrimSpace(provResp.Engine), maxDatabaseTypeLen),
				Table:         tbl,
			})
		})

	// 6. nativeidea.database.v1.subscribeSchemaChanges
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseSubscribeSchemaChanges, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.subscribeSchemaChanges"
			if err := checkDatabaseRequestPayloadSize(op, req.Payload); err != nil {
				return nil, err
			}
			var payload pluginapi.SubscribeDatabaseSchemaChangesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, pluginInvalidArgError(op, "invalid JSON payload")
				}
			}
			if !req.HasCallback {
				return nil, pluginInvalidArgError(op, "subscriber callback is required")
			}
			dsIDs, err := normalizeDatabaseFilterSlice(op, "data_source_ids", payload.DataSourceIDs, false, maxDatabaseProviderIDLen+2+maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}
			kinds, err := normalizeDatabaseFilterSlice(op, "kinds", payload.Kinds, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
			}

			db.nextSubID++
			subID := db.nextSubID
			var sub *pluginDatabaseSub
			_, cb, err := sctx.BindHandle(func() {
				if db.disposed.Load() {
					return
				}
				if sub != nil {
					sub.active.Store(false)
					sub.cb = nil
					sub.testInvoke = nil
				}
				delete(db.subs, subID)
			})
			if err != nil {
				return nil, err
			}
			sub = &pluginDatabaseSub{
				id:            subID,
				pluginID:      req.ExtensionID,
				dataSourceIDs: sliceToStringSet(dsIDs),
				kinds:         sliceToStringSet(kinds),
				cb:            cb,
			}
			sub.active.Store(true)
			db.subs[subID] = sub
			return nil, nil
		})
}
