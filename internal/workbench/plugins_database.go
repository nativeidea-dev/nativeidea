package workbench

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

const (
	maxDatabaseListTables       = 2000
	maxDatabaseTableColumns     = 1000
	maxDatabaseTableIndexes     = 256
	maxDatabaseTableForeignKeys = 256
	maxDatabaseCommentBytes     = 4096
	maxDatabaseProviderIDLen    = 256
	maxDatabaseIdentifierLen    = 512
	maxDatabaseFilterItems      = 256
	maxDatabaseQueuedEvents     = 1024
)

type pluginDatabaseProvider struct {
	id         string
	pluginID   string
	engines    []string
	cb         *nativeext.Callback
	testInvoke func([]byte) ([]byte, error)
	active     bool
	gen        uint64
}

type pluginDatabaseSub struct {
	id            uint64
	pluginID      string
	dataSourceIDs map[string]struct{}
	kinds         map[string]struct{}
	cb            *nativeext.Callback
	testInvoke    func([]byte) ([]byte, error)
	active        bool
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
	eventFlushQueued bool
	queueGen         uint64
	disposed         bool
}

func newPluginDatabaseState() *pluginDatabaseState {
	return &pluginDatabaseState{
		providers: make(map[string]*pluginDatabaseProvider),
		subs:      make(map[uint64]*pluginDatabaseSub),
		dsRoutes:  make(map[string]pluginDatabaseDSRoute),
	}
}

func (s *pluginDatabaseState) reset() {
	if s == nil {
		return
	}
	for _, p := range s.providers {
		if p != nil {
			p.active = false
			p.cb = nil
			p.testInvoke = nil
		}
	}
	for _, sub := range s.subs {
		if sub != nil {
			sub.active = false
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
	s.eventFlushQueued = false
	s.queueGen++
	s.disposed = false
}

func (s *pluginDatabaseState) dispose() {
	if s == nil {
		return
	}
	s.reset()
	s.disposed = true
}

func (s *pluginDatabaseState) snapshotProviders() []*pluginDatabaseProvider {
	if s == nil || len(s.providerOrder) == 0 {
		return nil
	}
	out := make([]*pluginDatabaseProvider, 0, len(s.providerOrder))
	for _, id := range s.providerOrder {
		if p, ok := s.providers[id]; ok && p != nil && p.active && (p.cb != nil || p.testInvoke != nil) {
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
			if other, exists := s.providers[route.providerID]; exists && other != nil && other.active {
				return providerID + "::" + rawDSID
			}
		}
	}
	return rawDSID
}

func (ph *pluginHost) isDatabaseWorkspaceTrusted() bool {
	if ph == nil || ph.w == nil || ph.w.disposed {
		return false
	}
	tree := ph.w.project.GetUntracked()
	if tree == nil || tree.root == nil {
		return false
	}
	return tree.trusted.GetUntracked()
}

func validateDatabaseHostIdentifier(op, field, value string, required bool, maxLen int) (string, error) {
	if strings.ContainsRune(value, 0) {
		return "", pluginInvalidArgError(op, fmt.Sprintf("%s must not contain NUL bytes", field))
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

func normalizeDatabaseFilterSlice(op, field string, values []string, lowercase bool) ([]string, error) {
	if len(values) > maxDatabaseFilterItems {
		return nil, pluginInvalidArgError(op, fmt.Sprintf("%s exceeds %d items", field, maxDatabaseFilterItems))
	}
	var out []string
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		if strings.ContainsRune(raw, 0) {
			return nil, pluginInvalidArgError(op, fmt.Sprintf("%s must not contain NUL bytes", field))
		}
		norm := strings.TrimSpace(raw)
		if norm == "" {
			continue
		}
		if len(norm) > maxDatabaseIdentifierLen {
			return nil, pluginInvalidArgError(op, fmt.Sprintf("%s item length exceeds %d bytes", field, maxDatabaseIdentifierLen))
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

func stripNULBytes(s string) string {
	if !strings.ContainsRune(s, 0) {
		return s
	}
	return strings.ReplaceAll(s, "\x00", "")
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

func sanitizeDatabaseComment(s string) string {
	return truncateUTF8Bytes(stripNULBytes(s), maxDatabaseCommentBytes)
}

func sanitizeSQLiteDatabaseName(raw string) string {
	trimmed := strings.TrimSpace(stripNULBytes(raw))
	if trimmed == "" {
		return ""
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if len(normalized) >= 5 && strings.EqualFold(normalized[:5], "file:") {
		normalized = normalized[5:]
	}
	if before, _, hasQuery := strings.Cut(normalized, "?"); hasQuery {
		normalized = before
	}
	if len(normalized) >= 2 && normalized[1] == ':' &&
		((normalized[0] >= 'a' && normalized[0] <= 'z') || (normalized[0] >= 'A' && normalized[0] <= 'Z')) {
		normalized = normalized[2:]
	}
	base := path.Base(normalized)
	if base == "." || base == "/" || base == ".." {
		return ""
	}
	return base
}

func sanitizeDatabaseDataSourceInfo(
	raw pluginapi.DatabaseDataSourceInfo,
	providerID, providerPluginID string,
) (pluginapi.DatabaseDataSourceInfo, bool) {
	if strings.ContainsRune(raw.ID, 0) {
		return pluginapi.DatabaseDataSourceInfo{}, false
	}
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		return pluginapi.DatabaseDataSourceInfo{}, false
	}
	engine := strings.TrimSpace(stripNULBytes(raw.Engine))
	dbName := strings.TrimSpace(stripNULBytes(raw.Database))
	if strings.EqualFold(engine, "sqlite") || strings.EqualFold(engine, "sqlite3") {
		dbName = sanitizeSQLiteDatabaseName(dbName)
	}
	return pluginapi.DatabaseDataSourceInfo{
		ID:               id,
		Name:             strings.TrimSpace(stripNULBytes(raw.Name)),
		Engine:           engine,
		IsSQL:            raw.IsSQL,
		Database:         dbName,
		DefaultSchema:    strings.TrimSpace(stripNULBytes(raw.DefaultSchema)),
		Connected:        raw.Connected,
		ReadOnly:         raw.ReadOnly,
		IsActive:         raw.IsActive,
		ColorTag:         strings.TrimSpace(stripNULBytes(raw.ColorTag)),
		ProviderID:       providerID,
		ProviderPluginID: providerPluginID,
	}, true
}

func sanitizeDatabaseColumns(raw []pluginapi.DatabaseColumnInfo) []pluginapi.DatabaseColumnInfo {
	if len(raw) == 0 {
		return nil
	}
	limit := min(len(raw), maxDatabaseTableColumns)
	out := make([]pluginapi.DatabaseColumnInfo, 0, limit)
	for i := range limit {
		c := raw[i]
		out = append(out, pluginapi.DatabaseColumnInfo{
			Name:          stripNULBytes(c.Name),
			DataType:      stripNULBytes(c.DataType),
			Nullable:      c.Nullable,
			DefaultExpr:   stripNULBytes(c.DefaultExpr),
			HasDefault:    c.HasDefault,
			PrimaryKey:    c.PrimaryKey,
			AutoIncrement: c.AutoIncrement,
			Comment:       sanitizeDatabaseComment(c.Comment),
			Ordinal:       c.Ordinal,
		})
	}
	return out
}

func sanitizeStringSlice(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, len(raw))
	for i, s := range raw {
		out[i] = stripNULBytes(s)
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
			Name:    stripNULBytes(idx.Name),
			Columns: sanitizeStringSlice(idx.Columns),
			Unique:  idx.Unique,
			Primary: idx.Primary,
			Type:    stripNULBytes(idx.Type),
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
			Name:       stripNULBytes(fk.Name),
			Columns:    sanitizeStringSlice(fk.Columns),
			RefSchema:  stripNULBytes(fk.RefSchema),
			RefTable:   stripNULBytes(fk.RefTable),
			RefColumns: sanitizeStringSlice(fk.RefColumns),
			OnUpdate:   stripNULBytes(fk.OnUpdate),
			OnDelete:   stripNULBytes(fk.OnDelete),
		})
	}
	return out
}

func sanitizeDatabaseSchemas(raw []pluginapi.DatabaseSchemaSummary) []pluginapi.DatabaseSchemaSummary {
	if len(raw) == 0 {
		return nil
	}
	out := make([]pluginapi.DatabaseSchemaSummary, 0, len(raw))
	for _, s := range raw {
		count := max(s.TableCount, 0)
		out = append(out, pluginapi.DatabaseSchemaSummary{
			Name:       stripNULBytes(s.Name),
			IsDefault:  s.IsDefault,
			TableCount: count,
		})
	}
	return out
}

func isDatabaseViewKind(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	return norm == pluginapi.DatabaseTableKindView || norm == pluginapi.DatabaseTableKindMaterializedView
}

func sanitizeDatabaseTableSummary(raw pluginapi.DatabaseTableSummary, includeColumns bool) pluginapi.DatabaseTableSummary {
	var cols []pluginapi.DatabaseColumnInfo
	if includeColumns && raw.DetailsLoaded {
		cols = sanitizeDatabaseColumns(raw.Columns)
	}
	return pluginapi.DatabaseTableSummary{
		Schema:        stripNULBytes(raw.Schema),
		Name:          stripNULBytes(raw.Name),
		Kind:          stripNULBytes(raw.Kind),
		Comment:       sanitizeDatabaseComment(raw.Comment),
		RowEstimate:   raw.RowEstimate,
		DetailsLoaded: raw.DetailsLoaded,
		Columns:       cols,
	}
}

func sanitizeDatabaseTableSchema(raw *pluginapi.DatabaseTableSchema) *pluginapi.DatabaseTableSchema {
	if raw == nil {
		return nil
	}
	return &pluginapi.DatabaseTableSchema{
		Schema:        stripNULBytes(raw.Schema),
		Name:          stripNULBytes(raw.Name),
		Kind:          stripNULBytes(raw.Kind),
		Comment:       sanitizeDatabaseComment(raw.Comment),
		RowEstimate:   raw.RowEstimate,
		DetailsLoaded: raw.DetailsLoaded,
		Columns:       sanitizeDatabaseColumns(raw.Columns),
		Indexes:       sanitizeDatabaseIndexes(raw.Indexes),
		ForeignKeys:   sanitizeDatabaseForeignKeys(raw.ForeignKeys),
	}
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
	if ph == nil || ph.database == nil {
		return pluginapi.DatabaseSchemaProviderResponse{}, nativeext.ErrDisposed
	}
	db := ph.database
	if db.inProviderDispatch {
		return pluginapi.DatabaseSchemaProviderResponse{}, nativeext.ErrBusy
	}
	if prov == nil || !prov.active || (prov.cb == nil && prov.testInvoke == nil) {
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
	if sub == nil || !sub.active || (sub.cb == nil && sub.testInvoke == nil) {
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
	if ph == nil || ph.database == nil || ph.database.disposed || ph.w == nil || ph.w.disposed || ph.w.cx == nil || ph.w.cx.Disposed() {
		return
	}
	// Fail-closed: suppress schema change notifications while workspace is untrusted.
	if !ph.isDatabaseWorkspaceTrusted() {
		return
	}
	db := ph.database
	if len(db.eventQueue) >= maxDatabaseQueuedEvents {
		db.eventQueue = append([]pluginapi.DatabaseSchemaChangeEvent(nil), db.eventQueue[1:]...)
	}
	db.eventQueue = append(db.eventQueue, ev)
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
	if ph == nil || ph.database == nil || ph.database.disposed || ph.w == nil || ph.w.disposed || ph.w.cx == nil || ph.w.cx.Disposed() {
		return
	}
	db := ph.database
	if db.queueGen != gen {
		return
	}
	batch := db.eventQueue
	db.eventQueue = nil
	db.eventFlushQueued = false
	if len(batch) == 0 || !ph.isDatabaseWorkspaceTrusted() || len(db.subs) == 0 {
		return
	}

	subIDs := make([]uint64, 0, len(db.subs))
	for id := range db.subs {
		subIDs = append(subIDs, id)
	}
	slices.Sort(subIDs)

	for _, ev := range batch {
		if db.disposed || db.queueGen != gen || !ph.isDatabaseWorkspaceTrusted() || len(db.subs) == 0 {
			return
		}
		payload, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		for _, id := range subIDs {
			sub := db.subs[id]
			if sub == nil || !sub.active {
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
	if ph == nil || ph.database == nil {
		return
	}
	db := ph.database
	cur, ok := db.providers[providerID]
	if !ok || cur == nil || cur.pluginID != pluginID || cur.gen != gen {
		return
	}
	cur.active = false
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
		if !databaseProviderMatchesEngines(prov.engines, normEngines) {
			continue
		}
		provResp, err := ph.invokeDatabaseProvider(prov, provReq)
		if err != nil {
			continue
		}
		if unfiltered {
			db.removeRoutesForProvider(prov.id)
		}
		for _, rawDS := range provResp.DataSources {
			clean, ok := sanitizeDatabaseDataSourceInfo(rawDS, prov.id, prov.pluginID)
			if !ok {
				continue
			}
			rawID := clean.ID
			publicID := rawID
			if owner, taken := rawOwners[rawID]; taken && owner != prov.id {
				publicID = prov.id + "::" + rawID
			} else if route, exists := db.dsRoutes[rawID]; exists && route.providerID != prov.id {
				if other, ok := db.providers[route.providerID]; ok && other != nil && other.active {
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
		if route, ok := db.dsRoutes[dsID]; ok {
			if prov, exists := db.providers[route.providerID]; exists && prov != nil && prov.active {
				return pluginDatabaseTarget{
					provider:   prov,
					rawDSID:    route.rawDSID,
					publicDSID: dsID,
				}, true
			}
		}
		if provID, rawID, hasSep := strings.Cut(dsID, "::"); hasSep && provID != "" && rawID != "" {
			if prov, exists := db.providers[provID]; exists && prov != nil && prov.active {
				return pluginDatabaseTarget{
					provider:   prov,
					rawDSID:    rawID,
					publicDSID: dsID,
				}, true
			}
		}
		// On-demand discovery if the consumer skipped listDataSources first.
		_ = ph.aggregateDatabaseDataSources(pluginapi.ListDatabaseDataSourcesRequest{}, nil)
		if route, ok := db.dsRoutes[dsID]; ok {
			if prov, exists := db.providers[route.providerID]; exists && prov != nil && prov.active {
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
	if route, ok := db.dsRoutes[publicDSID]; ok {
		if prov, exists := db.providers[route.providerID]; exists && prov != nil && prov.active {
			return pluginDatabaseTarget{
				provider:   prov,
				rawDSID:    route.rawDSID,
				publicDSID: publicDSID,
			}, true
		}
	}
	if prov, exists := db.providers[providerID]; exists && prov != nil && prov.active {
		rawID := publicDSID
		if p, r, ok := strings.Cut(publicDSID, "::"); ok && p == providerID && r != "" {
			rawID = r
		}
		return pluginDatabaseTarget{
			provider:   prov,
			rawDSID:    rawID,
			publicDSID: publicDSID,
		}, true
	}
	return pluginDatabaseTarget{}, false
}

// registerDatabaseServices registers the nativeidea.database.v1 host-brokered
// read-only schema service on the NSGo engine goroutine (ThreadSafe: false).
func (ph *pluginHost) registerDatabaseServices(opts nativeext.ServiceOptions) {
	db := ph.database

	// 1. nativeidea.database.v1.registerSchemaProvider
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseRegisterSchemaProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.registerSchemaProvider"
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
			engines, err := normalizeDatabaseFilterSlice(op, "engines", payload.Engines, true)
			if err != nil {
				return nil, err
			}
			if existing, exists := db.providers[providerID]; exists && existing != nil && existing.active && existing.pluginID != req.ExtensionID {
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
				prev.active = false
				prev.cb = nil
				db.removeRoutesForProvider(providerID)
			}
			db.providers[providerID] = &pluginDatabaseProvider{
				id:       providerID,
				pluginID: req.ExtensionID,
				engines:  engines,
				cb:       cb,
				active:   true,
				gen:      gen,
			}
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
			dsID, err := validateDatabaseHostIdentifier(op, "data_source_id", payload.DataSourceID, false, maxDatabaseIdentifierLen)
			if err != nil {
				return nil, err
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
			if !ok || prov == nil || !prov.active || prov.pluginID != req.ExtensionID {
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
			var payload pluginapi.ListDatabaseDataSourcesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, pluginInvalidArgError(op, "invalid JSON payload")
				}
			}
			normEngines, err := normalizeDatabaseFilterSlice(op, "engines", payload.Engines, true)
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
			var payload pluginapi.ListDatabaseTablesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, pluginInvalidArgError(op, "invalid JSON payload")
				}
			}
			dsID, err := validateDatabaseHostIdentifier(op, "data_source_id", payload.DataSourceID, false, maxDatabaseIdentifierLen)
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

			truncated := provResp.Truncated
			var tables []pluginapi.DatabaseTableSummary
			for _, rawTbl := range provResp.Tables {
				if !payload.IncludeViews && isDatabaseViewKind(rawTbl.Kind) {
					continue
				}
				if len(tables) >= maxDatabaseListTables {
					truncated = true
					break
				}
				tables = append(tables, sanitizeDatabaseTableSummary(rawTbl, payload.IncludeColumns))
			}

			resolvedDSID := target.publicDSID
			if resolvedDSID == "" {
				resolvedDSID = stripNULBytes(strings.TrimSpace(provResp.DataSourceID))
			}
			return json.Marshal(pluginapi.ListDatabaseTablesResponse{
				Available:     true,
				DataSourceID:  resolvedDSID,
				Engine:        stripNULBytes(strings.TrimSpace(provResp.Engine)),
				DefaultSchema: stripNULBytes(strings.TrimSpace(provResp.DefaultSchema)),
				Schemas:       sanitizeDatabaseSchemas(provResp.Schemas),
				Tables:        tables,
				Truncated:     truncated,
			})
		})

	// 5. nativeidea.database.v1.describeTable
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseDescribeTable, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.describeTable"
			var payload pluginapi.DescribeDatabaseTableRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError(op, "invalid JSON payload")
			}
			dsID, err := validateDatabaseHostIdentifier(op, "data_source_id", payload.DataSourceID, false, maxDatabaseIdentifierLen)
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
			resolvedDSID := target.publicDSID
			if resolvedDSID == "" {
				resolvedDSID = stripNULBytes(strings.TrimSpace(provResp.DataSourceID))
			}
			return json.Marshal(pluginapi.DescribeDatabaseTableResponse{
				Available:     true,
				Found:         provResp.Found,
				DetailsLoaded: provResp.Found && provResp.DetailsLoaded,
				Loading:       provResp.Found && provResp.Loading,
				DataSourceID:  resolvedDSID,
				Engine:        stripNULBytes(strings.TrimSpace(provResp.Engine)),
				Table:         tbl,
			})
		})

	// 6. nativeidea.database.v1.subscribeSchemaChanges
	_ = ph.host.RegisterService(pluginapi.ServiceDatabase, pluginapi.MethodDatabaseSubscribeSchemaChanges, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			const op = "database.subscribeSchemaChanges"
			var payload pluginapi.SubscribeDatabaseSchemaChangesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, pluginInvalidArgError(op, "invalid JSON payload")
				}
			}
			if !req.HasCallback {
				return nil, pluginInvalidArgError(op, "subscriber callback is required")
			}
			dsIDs, err := normalizeDatabaseFilterSlice(op, "data_source_ids", payload.DataSourceIDs, false)
			if err != nil {
				return nil, err
			}
			kinds, err := normalizeDatabaseFilterSlice(op, "kinds", payload.Kinds, false)
			if err != nil {
				return nil, err
			}

			db.nextSubID++
			subID := db.nextSubID
			var sub *pluginDatabaseSub
			_, cb, err := sctx.BindHandle(func() {
				if sub != nil {
					sub.active = false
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
				active:        true,
			}
			db.subs[subID] = sub
			return nil, nil
		})
}
