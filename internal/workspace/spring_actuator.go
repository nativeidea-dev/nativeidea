package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultActuatorTimeout  = 2 * time.Second
	defaultActuatorMaxBytes = 4 << 20 // 4 MiB hard cap
	maxHealthComponentDepth = 16
)

var (
	// ErrActuatorNonLoopback indicates a rejected non-loopback target URL.
	ErrActuatorNonLoopback = errors.New("actuator requests are restricted to loopback URLs")
	// ErrActuatorUnavailable indicates the Actuator HTTP server could not be reached.
	ErrActuatorUnavailable = errors.New("actuator endpoint is unavailable")
	// ErrActuatorEndpointNotExposed indicates the requested Actuator endpoint is not exposed or disabled.
	ErrActuatorEndpointNotExposed = errors.New("actuator endpoint is not exposed")
	// ErrActuatorResponseTooLarge indicates an Actuator response exceeded the bounded byte cap.
	ErrActuatorResponseTooLarge = errors.New("actuator response exceeds maximum allowed size")
)

var (
	reSensitiveEnvKey       = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|key|credential|auth|apikey|private|passphrase|cookie|dsn|connection[-_]?string|bearer|signing|jdbc.*pass)`)
	reURLUserInfo           = regexp.MustCompile(`(://)([^/\s@:]*):([^/\s@]*)@|(://)([^/\s@:]+)@`)
	reSensitiveParamInValue = regexp.MustCompile(`(?i)([?&;](?:password|passwd|pwd|secret|token|apikey|api_key|access_token|auth|credential|key|private_key)=)([^&;\s]+)`)
)

// IsSensitiveEnvKey reports whether an environment property name should be masked in UI display.
func IsSensitiveEnvKey(key string) bool {
	return reSensitiveEnvKey.MatchString(strings.TrimSpace(key))
}

// MaskActuatorEnvValue applies defense-in-depth client-side masking for sensitive keys
// AND value-level credential redaction (URLs with userinfo or sensitive query/JDBC params),
// while preserving Spring Boot's own ****** masks.
func MaskActuatorEnvValue(key string, raw any) (display string, masked bool) {
	str := formatActuatorScalar(raw)
	if str == "******" {
		return "******", true
	}
	if IsSensitiveEnvKey(key) && str != "" {
		return "******", true
	}
	redacted, changed := redactSensitiveEnvValue(str)
	if changed {
		return redacted, true
	}
	return str, false
}

func redactSensitiveEnvValue(val string) (string, bool) {
	if val == "" {
		return val, false
	}
	out := val
	changed := false
	if strings.Contains(out, "://") && strings.Contains(out, "@") {
		replaced := reURLUserInfo.ReplaceAllStringFunc(out, func(m string) string {
			sub := reURLUserInfo.FindStringSubmatch(m)
			if len(sub) < 6 {
				return m
			}
			// Branch 1: "://<user>:<pass>@" (including empty user like "redis://:pass@host").
			if sub[1] != "" {
				return sub[1] + sub[2] + ":******@"
			}
			// Branch 2: "://<token>@" without colon.
			if sub[4] != "" {
				return sub[4] + "******@"
			}
			return m
		})
		if replaced != out {
			out = replaced
			changed = true
		}
	}
	if reSensitiveParamInValue.MatchString(out) {
		replaced := reSensitiveParamInValue.ReplaceAllString(out, "${1}******")
		if replaced != out {
			out = replaced
			changed = true
		}
	}
	return out, changed
}

// ActuatorClient communicates with a local loopback Spring Boot Actuator server.
type ActuatorClient struct {
	BaseURL          string
	ActuatorBasePath string
	HTTPClient       *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64

	clientOnce   sync.Once
	cachedClient atomic.Pointer[http.Client]
}

// NewActuatorClient constructs a loopback-only Actuator client from a base URL and optional base path.
// An empty basePath defaults to "/actuator"; an explicit "/" is preserved as root-mounted Actuator.
func NewActuatorClient(baseURL, basePath string, httpClient *http.Client) *ActuatorClient {
	bp := basePath
	if bp == "" {
		bp = "/actuator"
	}
	return &ActuatorClient{
		BaseURL:          strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		ActuatorBasePath: bp,
		HTTPClient:       httpClient,
		Timeout:          defaultActuatorTimeout,
		MaxResponseBytes: defaultActuatorMaxBytes,
	}
}

func (c *ActuatorClient) httpClient() *http.Client {
	c.clientOnce.Do(func() {
		c.cachedClient.Store(newLoopbackHTTPClient(c.HTTPClient, c.timeout()))
	})
	return c.cachedClient.Load()
}

// CloseIdleConnections releases idle keep-alive connections held by this client's transport.
func (c *ActuatorClient) CloseIdleConnections() {
	if c == nil {
		return
	}
	if hc := c.cachedClient.Load(); hc != nil {
		hc.CloseIdleConnections()
	}
}

func (c *ActuatorClient) timeout() time.Duration {
	if c == nil || c.Timeout <= 0 {
		return defaultActuatorTimeout
	}
	if c.Timeout > 5*time.Second {
		return 5 * time.Second
	}
	return c.Timeout
}

func (c *ActuatorClient) maxBytes() int64 {
	if c == nil || c.MaxResponseBytes <= 0 {
		return defaultActuatorMaxBytes
	}
	return c.MaxResponseBytes
}

func (c *ActuatorClient) endpointURL(rel string) (string, error) {
	if c == nil {
		return "", ErrActuatorNonLoopback
	}
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if !IsLoopbackURL(base) {
		return "", ErrActuatorNonLoopback
	}
	rawBasePath := c.ActuatorBasePath
	var basePath string
	if rawBasePath == "" {
		basePath = "/actuator"
	} else {
		var ok bool
		basePath, ok = sanitizeActuatorBasePath(rawBasePath)
		if !ok {
			return "", fmt.Errorf("%w: invalid actuator base path %q", ErrActuatorNonLoopback, c.ActuatorBasePath)
		}
	}
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	if strings.ContainsAny(rel, "?#@ \t\r\n\\") || strings.Contains(rel, "..") {
		return "", fmt.Errorf("%w: invalid actuator endpoint %q", ErrActuatorNonLoopback, rel)
	}
	var fullURL string
	switch {
	case basePath == "/" && rel == "":
		fullURL = base + "/"
	case basePath == "/":
		fullURL = base + "/" + rel
	case rel == "":
		fullURL = base + basePath
	default:
		fullURL = base + basePath + "/" + rel
	}
	if !IsLoopbackURL(fullURL) {
		return "", ErrActuatorNonLoopback
	}
	return fullURL, nil
}

func (c *ActuatorClient) getJSON(ctx context.Context, rel string, accept503 bool) ([]byte, int, error) {
	endpoint, err := c.endpointURL(rel)
	if err != nil {
		return nil, 0, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := c.timeout()
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.spring-boot.actuator.v3+json, application/vnd.spring-boot.actuator.v2+json, application/json")

	client := c.httpClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrActuatorUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, resp.StatusCode, fmt.Errorf("actuator redirect blocked (HTTP %d)", resp.StatusCode)
	}

	limit := c.maxBytes()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(raw)) > limit {
		return nil, resp.StatusCode, ErrActuatorResponseTooLarge
	}

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusMethodNotAllowed {
		return nil, resp.StatusCode, fmt.Errorf("%w (HTTP %d)", ErrActuatorEndpointNotExposed, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusServiceUnavailable && accept503 && len(raw) > 0 {
		return raw, resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("%w (HTTP %d)", ErrActuatorUnavailable, resp.StatusCode)
	}
	return raw, resp.StatusCode, nil
}

// --- Discovery (HATEOAS _links) ---

// ActuatorLink describes a single entry in the Actuator root _links map.
type ActuatorLink struct {
	Href      string `json:"href"`
	Templated bool   `json:"templated"`
}

// ActuatorDiscovery holds discovered Actuator endpoint names and links.
type ActuatorDiscovery struct {
	Endpoints []string
	Links     map[string]ActuatorLink
}

// HasEndpoint reports whether the named endpoint appeared in _links.
func (d *ActuatorDiscovery) HasEndpoint(name string) bool {
	if d == nil {
		return false
	}
	_, ok := d.Links[name]
	return ok
}

// Discover queries GET <ManagementBaseURL><ActuatorBasePath> and parses _links.
func (c *ActuatorClient) Discover(ctx context.Context) (*ActuatorDiscovery, error) {
	raw, _, err := c.getJSON(ctx, "", false)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Links map[string]ActuatorLink `json:"_links"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse actuator discovery: %w", err)
	}
	if len(payload.Links) == 0 {
		return nil, ErrActuatorEndpointNotExposed
	}
	names := make([]string, 0, len(payload.Links))
	for k := range payload.Links {
		if k == "self" {
			continue
		}
		names = append(names, k)
	}
	sort.Strings(names)
	return &ActuatorDiscovery{Endpoints: names, Links: payload.Links}, nil
}

// --- Beans ---

// ActuatorBean describes one Spring bean within an application context.
type ActuatorBean struct {
	Context      string
	Name         string
	Aliases      []string
	Scope        string
	Type         string
	Resource     string
	Dependencies []string
	InjectedInto []string
}

// Key returns a stable unique identifier for this bean within its context.
func (b ActuatorBean) Key() string {
	return b.Context + "::" + b.Name
}

// IsLibraryBean reports whether the bean belongs to Spring/JDK/common framework packages.
func (b ActuatorBean) IsLibraryBean() bool {
	prefixes := []string{
		"org.springframework.",
		"java.",
		"javax.",
		"jakarta.",
		"sun.",
		"com.sun.",
		"jdk.",
		"io.micrometer.",
		"org.apache.",
		"ch.qos.logback.",
		"com.fasterxml.jackson.",
		"org.hibernate.",
		"io.netty.",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(b.Type, p) || strings.HasPrefix(b.Name, p) {
			return true
		}
	}
	return false
}

// ActuatorBeanContext groups beans belonging to one Spring ApplicationContext.
type ActuatorBeanContext struct {
	Name     string
	ParentID string
	Beans    []ActuatorBean
}

// ActuatorBeansSnapshot represents the parsed /actuator/beans response.
type ActuatorBeansSnapshot struct {
	Contexts   []ActuatorBeanContext
	TotalBeans int
	FetchedAt  time.Time
}

// FetchActuatorBeans fetches and parses /actuator/beans (Spring Boot 2.x & 3.x),
// computing reverse dependencies (InjectedInto) per context.
func (c *ActuatorClient) FetchActuatorBeans(ctx context.Context) (*ActuatorBeansSnapshot, error) {
	raw, _, err := c.getJSON(ctx, "beans", false)
	if err != nil {
		return nil, err
	}
	return ParseActuatorBeans(raw)
}

// ParseActuatorBeans parses a raw /actuator/beans JSON payload.
func ParseActuatorBeans(raw []byte) (*ActuatorBeansSnapshot, error) {
	var payload struct {
		Contexts map[string]struct {
			ParentID string `json:"parentId"`
			Beans    map[string]struct {
				Aliases      []string `json:"aliases"`
				Scope        string   `json:"scope"`
				Type         string   `json:"type"`
				Resource     string   `json:"resource"`
				Dependencies []string `json:"dependencies"`
			} `json:"beans"`
		} `json:"contexts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse actuator beans: %w", err)
	}
	ctxNames := make([]string, 0, len(payload.Contexts))
	for name := range payload.Contexts {
		ctxNames = append(ctxNames, name)
	}
	sort.Strings(ctxNames)

	snap := &ActuatorBeansSnapshot{FetchedAt: time.Now()}
	for _, ctxName := range ctxNames {
		rawCtx := payload.Contexts[ctxName]
		beanNames := make([]string, 0, len(rawCtx.Beans))
		reverseDeps := make(map[string][]string)
		for name, b := range rawCtx.Beans {
			beanNames = append(beanNames, name)
			for _, dep := range b.Dependencies {
				dep = strings.TrimSpace(dep)
				if dep != "" {
					reverseDeps[dep] = append(reverseDeps[dep], name)
				}
			}
		}
		sort.Strings(beanNames)
		beans := make([]ActuatorBean, 0, len(beanNames))
		for _, name := range beanNames {
			rb := rawCtx.Beans[name]
			deps := slices.Clone(rb.Dependencies)
			sort.Strings(deps)
			rev := slices.Clone(reverseDeps[name])
			sort.Strings(rev)
			aliases := slices.Clone(rb.Aliases)
			sort.Strings(aliases)
			beans = append(beans, ActuatorBean{
				Context:      ctxName,
				Name:         name,
				Aliases:      aliases,
				Scope:        rb.Scope,
				Type:         rb.Type,
				Resource:     rb.Resource,
				Dependencies: deps,
				InjectedInto: rev,
			})
		}
		snap.TotalBeans += len(beans)
		snap.Contexts = append(snap.Contexts, ActuatorBeanContext{
			Name:     ctxName,
			ParentID: rawCtx.ParentID,
			Beans:    beans,
		})
	}
	return snap, nil
}

// --- Health ---

// ActuatorHealthDetail represents a single formatted key/value detail entry on a health component.
type ActuatorHealthDetail struct {
	Key       string
	Value     string
	Formatted string
}

// ActuatorHealthComponent represents one node in the recursive health component tree.
type ActuatorHealthComponent struct {
	ID         string
	Name       string
	Status     string
	Details    []ActuatorHealthDetail
	Components []ActuatorHealthComponent
}

// ActuatorHealthSnapshot represents the parsed /actuator/health response.
type ActuatorHealthSnapshot struct {
	Status     string
	Groups     []string
	Components []ActuatorHealthComponent
	Details    []ActuatorHealthDetail
	FetchedAt  time.Time
}

// FetchActuatorHealth fetches and parses /actuator/health (accepting HTTP 503 for DOWN/OUT_OF_SERVICE).
func (c *ActuatorClient) FetchActuatorHealth(ctx context.Context) (*ActuatorHealthSnapshot, error) {
	raw, _, err := c.getJSON(ctx, "health", true)
	if err != nil {
		return nil, err
	}
	return ParseActuatorHealth(raw)
}

// ParseActuatorHealth parses Spring Boot 2.x/3.x components and legacy 2.0/2.1 details payloads.
func ParseActuatorHealth(raw []byte) (*ActuatorHealthSnapshot, error) {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("parse actuator health: %w", err)
	}
	status, _ := top["status"].(string)
	if strings.TrimSpace(status) == "" {
		return nil, errors.New("actuator health payload missing status")
	}
	snap := &ActuatorHealthSnapshot{
		Status:    strings.ToUpper(strings.TrimSpace(status)),
		FetchedAt: time.Now(),
	}
	if rawGroups, ok := top["groups"].([]any); ok {
		for _, g := range rawGroups {
			if gs, ok := g.(string); ok && gs != "" {
				snap.Groups = append(snap.Groups, gs)
			}
		}
		sort.Strings(snap.Groups)
	}
	if comps, ok := top["components"].(map[string]any); ok {
		snap.Components = parseHealthComponents("", comps, 0)
	}
	if details, ok := top["details"].(map[string]any); ok {
		// In Spring Boot 2.0/2.1, root "details" held sub-components (maps with "status").
		if len(snap.Components) == 0 && looksLikeHealthComponentMap(details) {
			snap.Components = parseHealthComponents("", details, 0)
		} else {
			snap.Details = parseHealthDetails("", details)
		}
	}
	return snap, nil
}

func looksLikeHealthComponentMap(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for _, v := range m {
		if sub, ok := v.(map[string]any); ok {
			if st, ok := sub["status"].(string); ok && st != "" {
				return true
			}
		}
	}
	return false
}

func parseHealthComponents(prefix string, raw map[string]any, depth int) []ActuatorHealthComponent {
	if depth >= maxHealthComponentDepth || len(raw) == 0 {
		return nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ActuatorHealthComponent, 0, len(keys))
	for _, k := range keys {
		sub, ok := raw[k].(map[string]any)
		if !ok {
			continue
		}
		id := k
		if prefix != "" {
			id = prefix + "/" + k
		}
		st, _ := sub["status"].(string)
		comp := ActuatorHealthComponent{
			ID:     id,
			Name:   k,
			Status: strings.ToUpper(strings.TrimSpace(firstNonEmptyString(st, "UNKNOWN"))),
		}
		if nested, ok := sub["components"].(map[string]any); ok {
			comp.Components = parseHealthComponents(id, nested, depth+1)
		}
		if det, ok := sub["details"].(map[string]any); ok {
			if len(comp.Components) == 0 && looksLikeHealthComponentMap(det) {
				comp.Components = parseHealthComponents(id, det, depth+1)
			} else {
				comp.Details = parseHealthDetails(k, det)
			}
		}
		out = append(out, comp)
	}
	return out
}

func parseHealthDetails(componentName string, raw map[string]any) []ActuatorHealthDetail {
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ActuatorHealthDetail, 0, len(keys))
	for _, k := range keys {
		v := raw[k]
		rawStr := formatActuatorScalar(v)
		formatted := FormatHealthDetailValue(componentName, k, v)
		out = append(out, ActuatorHealthDetail{
			Key:       k,
			Value:     rawStr,
			Formatted: formatted,
		})
	}
	return out
}

// FormatHealthDetailValue renders health detail values in human-friendly form (e.g. diskSpace bytes).
func FormatHealthDetailValue(componentName, key string, val any) string {
	lowerComp := strings.ToLower(componentName)
	lowerKey := strings.ToLower(key)
	if (strings.Contains(lowerComp, "disk") || lowerKey == "total" || lowerKey == "free" || lowerKey == "threshold" || strings.HasSuffix(lowerKey, "bytes")) &&
		(lowerKey == "total" || lowerKey == "free" || lowerKey == "threshold" || strings.HasSuffix(lowerKey, "bytes")) {
		if f, ok := asFloat64(val); ok && f >= 1024 {
			return formatByteSize(f)
		}
	}
	return formatActuatorScalar(val)
}

func formatByteSize(b float64) string {
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
		tb = gb * 1024.0
	)
	switch {
	case b >= tb:
		return fmt.Sprintf("%.2f TB", b/tb)
	case b >= gb:
		return fmt.Sprintf("%.2f GB", b/gb)
	case b >= mb:
		return fmt.Sprintf("%.1f MB", b/mb)
	default:
		return fmt.Sprintf("%.1f KB", b/kb)
	}
}

func asFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// --- Mappings ---

// ActuatorMapping represents a single HTTP route or filter mapping from /actuator/mappings.
type ActuatorMapping struct {
	ID         string
	Context    string
	Kind       string // "servlet", "webflux", "filter"
	Methods    []string
	Patterns   []string
	Produces   []string
	Consumes   []string
	Handler    string
	ClassName  string
	MethodName string
	Predicate  string
}

// PrimaryMethod returns the first HTTP method or "ANY" when unspecified.
func (m ActuatorMapping) PrimaryMethod() string {
	if len(m.Methods) == 0 {
		return "ANY"
	}
	return strings.ToUpper(m.Methods[0])
}

// PrimaryPattern returns the first URL pattern or predicate summary.
func (m ActuatorMapping) PrimaryPattern() string {
	if len(m.Patterns) > 0 {
		return m.Patterns[0]
	}
	return m.Predicate
}

// ShortHandler returns "SimpleClass#method" when available, falling back to Handler.
func (m ActuatorMapping) ShortHandler() string {
	if m.ClassName != "" {
		simple := m.ClassName
		if idx := strings.LastIndex(simple, "."); idx >= 0 {
			simple = simple[idx+1:]
		}
		if m.MethodName != "" {
			return simple + "#" + m.MethodName
		}
		return simple
	}
	return m.Handler
}

// IsFrameworkMapping reports whether m is a built-in Spring/Actuator/static-resource mapping.
func (m ActuatorMapping) IsFrameworkMapping() bool {
	if m.Kind == "filter" {
		return true
	}
	if strings.HasPrefix(m.ClassName, "org.springframework.") ||
		strings.Contains(m.Handler, "BasicErrorController") ||
		strings.Contains(m.Handler, "ResourceHttpRequestHandler") {
		return true
	}
	for _, p := range m.Patterns {
		if p == "/error" || p == "/actuator" || strings.HasPrefix(p, "/actuator/") ||
			strings.HasPrefix(p, "/webjars/") || p == "/**" {
			return true
		}
	}
	return false
}

// ActuatorMappingsSnapshot holds all parsed mappings from /actuator/mappings.
type ActuatorMappingsSnapshot struct {
	Mappings  []ActuatorMapping
	FetchedAt time.Time
}

// FetchActuatorMappings fetches and parses /actuator/mappings (Spring MVC, WebFlux, and Filters).
func (c *ActuatorClient) FetchActuatorMappings(ctx context.Context) (*ActuatorMappingsSnapshot, error) {
	raw, _, err := c.getJSON(ctx, "mappings", false)
	if err != nil {
		return nil, err
	}
	return ParseActuatorMappings(raw)
}

var (
	rePredicateMethods  = regexp.MustCompile(`\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)
	rePredicatePatterns = regexp.MustCompile(`\[([^\]]+)\]`)
)

// ParseActuatorMappings parses a raw /actuator/mappings JSON payload (Spring Boot 2.x & 3.x).
func ParseActuatorMappings(raw []byte) (*ActuatorMappingsSnapshot, error) {
	type mediaTypeEntry struct {
		MediaType string `json:"mediaType"`
	}
	type mappingDetails struct {
		HandlerMethod *struct {
			ClassName  string `json:"className"`
			Name       string `json:"name"`
			Descriptor string `json:"descriptor"`
		} `json:"handlerMethod"`
		RequestMappingConditions *struct {
			Methods  []string         `json:"methods"`
			Patterns []string         `json:"patterns"`
			Produces []mediaTypeEntry `json:"produces"`
			Consumes []mediaTypeEntry `json:"consumes"`
		} `json:"requestMappingConditions"`
	}
	type handlerEntry struct {
		Handler   string          `json:"handler"`
		Predicate string          `json:"predicate"`
		Details   *mappingDetails `json:"details"`
	}
	type filterEntry struct {
		Name                string   `json:"name"`
		ClassName           string   `json:"className"`
		URLPatternMappings  []string `json:"urlPatternMappings"`
		ServletNameMappings []string `json:"servletNameMappings"`
	}
	var payload struct {
		Contexts map[string]struct {
			Mappings struct {
				DispatcherServlets map[string][]handlerEntry `json:"dispatcherServlets"`
				DispatcherHandlers map[string][]handlerEntry `json:"dispatcherHandlers"`
				ServletFilters     []filterEntry             `json:"servletFilters"`
			} `json:"mappings"`
		} `json:"contexts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse actuator mappings: %w", err)
	}

	ctxNames := make([]string, 0, len(payload.Contexts))
	for name := range payload.Contexts {
		ctxNames = append(ctxNames, name)
	}
	sort.Strings(ctxNames)

	snap := &ActuatorMappingsSnapshot{FetchedAt: time.Now()}
	seq := 0
	extractEntry := func(ctxName, kind string, e handlerEntry) ActuatorMapping {
		seq++
		m := ActuatorMapping{
			ID:        fmt.Sprintf("%s:%s:%d", ctxName, kind, seq),
			Context:   ctxName,
			Kind:      kind,
			Handler:   e.Handler,
			Predicate: e.Predicate,
		}
		if e.Details != nil {
			if e.Details.HandlerMethod != nil {
				m.ClassName = e.Details.HandlerMethod.ClassName
				m.MethodName = e.Details.HandlerMethod.Name
			}
			if cond := e.Details.RequestMappingConditions; cond != nil {
				for _, meth := range cond.Methods {
					if meth = strings.ToUpper(strings.TrimSpace(meth)); meth != "" {
						m.Methods = append(m.Methods, meth)
					}
				}
				m.Patterns = slices.Clone(cond.Patterns)
				for _, p := range cond.Produces {
					if p.MediaType != "" {
						m.Produces = append(m.Produces, p.MediaType)
					}
				}
				for _, c := range cond.Consumes {
					if c.MediaType != "" {
						m.Consumes = append(m.Consumes, c.MediaType)
					}
				}
			}
		}
		// Fallback extraction from predicate text when details are omitted (e.g. WebFlux RouterFunctions).
		if len(m.Methods) == 0 && e.Predicate != "" {
			for _, hit := range rePredicateMethods.FindAllString(e.Predicate, -1) {
				if !slices.Contains(m.Methods, hit) {
					m.Methods = append(m.Methods, hit)
				}
			}
		}
		if len(m.Patterns) == 0 && e.Predicate != "" {
			if pm := rePredicatePatterns.FindStringSubmatch(e.Predicate); len(pm) > 1 {
				for _, part := range strings.Split(pm[1], ",") {
					part = strings.TrimSpace(part)
					if strings.HasPrefix(part, "/") {
						m.Patterns = append(m.Patterns, part)
					}
				}
			}
		}
		return m
	}

	for _, ctxName := range ctxNames {
		cMappings := payload.Contexts[ctxName].Mappings
		servletNames := make([]string, 0, len(cMappings.DispatcherServlets))
		for s := range cMappings.DispatcherServlets {
			servletNames = append(servletNames, s)
		}
		sort.Strings(servletNames)
		for _, s := range servletNames {
			for _, e := range cMappings.DispatcherServlets[s] {
				snap.Mappings = append(snap.Mappings, extractEntry(ctxName, "servlet", e))
			}
		}

		handlerNames := make([]string, 0, len(cMappings.DispatcherHandlers))
		for h := range cMappings.DispatcherHandlers {
			handlerNames = append(handlerNames, h)
		}
		sort.Strings(handlerNames)
		for _, h := range handlerNames {
			for _, e := range cMappings.DispatcherHandlers[h] {
				snap.Mappings = append(snap.Mappings, extractEntry(ctxName, "webflux", e))
			}
		}

		for _, f := range cMappings.ServletFilters {
			seq++
			patterns := slices.Clone(f.URLPatternMappings)
			if len(patterns) == 0 && len(f.ServletNameMappings) > 0 {
				patterns = slices.Clone(f.ServletNameMappings)
			}
			snap.Mappings = append(snap.Mappings, ActuatorMapping{
				ID:        fmt.Sprintf("%s:filter:%d", ctxName, seq),
				Context:   ctxName,
				Kind:      "filter",
				Patterns:  patterns,
				Handler:   firstNonEmptyString(f.ClassName, f.Name),
				ClassName: f.ClassName,
				Predicate: f.Name,
			})
		}
	}

	sort.SliceStable(snap.Mappings, func(i, j int) bool {
		a, b := snap.Mappings[i], snap.Mappings[j]
		if a.IsFrameworkMapping() != b.IsFrameworkMapping() {
			return !a.IsFrameworkMapping()
		}
		if a.PrimaryPattern() != b.PrimaryPattern() {
			return a.PrimaryPattern() < b.PrimaryPattern()
		}
		return a.PrimaryMethod() < b.PrimaryMethod()
	})
	return snap, nil
}

// --- Environment ---

// ActuatorEnvProperty holds one property entry with client-side defense-in-depth masking applied.
type ActuatorEnvProperty struct {
	Key    string
	Value  string
	Origin string
	Masked bool
}

// ActuatorPropertySource represents one Spring Boot property source in /actuator/env.
type ActuatorPropertySource struct {
	Name       string
	Properties []ActuatorEnvProperty
}

// ActuatorEnvSnapshot holds the parsed /actuator/env payload.
type ActuatorEnvSnapshot struct {
	ActiveProfiles  []string
	DefaultProfiles []string
	PropertySources []ActuatorPropertySource
	TotalProperties int
	FetchedAt       time.Time
}

// FetchActuatorEnv fetches and parses /actuator/env with sensitive key masking.
func (c *ActuatorClient) FetchActuatorEnv(ctx context.Context) (*ActuatorEnvSnapshot, error) {
	raw, _, err := c.getJSON(ctx, "env", false)
	if err != nil {
		return nil, err
	}
	return ParseActuatorEnv(raw)
}

// ParseActuatorEnv parses a raw /actuator/env JSON payload and masks sensitive values.
func ParseActuatorEnv(raw []byte) (*ActuatorEnvSnapshot, error) {
	var payload struct {
		ActiveProfiles  []string `json:"activeProfiles"`
		DefaultProfiles []string `json:"defaultProfiles"`
		PropertySources []struct {
			Name       string `json:"name"`
			Properties map[string]struct {
				Value  any    `json:"value"`
				Origin string `json:"origin"`
			} `json:"properties"`
		} `json:"propertySources"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse actuator env: %w", err)
	}
	snap := &ActuatorEnvSnapshot{
		ActiveProfiles:  slices.Clone(payload.ActiveProfiles),
		DefaultProfiles: slices.Clone(payload.DefaultProfiles),
		FetchedAt:       time.Now(),
	}
	for _, src := range payload.PropertySources {
		keys := make([]string, 0, len(src.Properties))
		for k := range src.Properties {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		props := make([]ActuatorEnvProperty, 0, len(keys))
		for _, k := range keys {
			entry := src.Properties[k]
			val, masked := MaskActuatorEnvValue(k, entry.Value)
			props = append(props, ActuatorEnvProperty{
				Key:    k,
				Value:  val,
				Origin: entry.Origin,
				Masked: masked,
			})
		}
		snap.TotalProperties += len(props)
		snap.PropertySources = append(snap.PropertySources, ActuatorPropertySource{
			Name:       src.Name,
			Properties: props,
		})
	}
	return snap, nil
}

// --- Metrics ---

// ActuatorMetricMeasurement is a single measurement value on an Actuator metric.
type ActuatorMetricMeasurement struct {
	Statistic string  `json:"statistic"`
	Value     float64 `json:"value"`
}

// ActuatorMetric represents one /actuator/metrics/<name> response.
type ActuatorMetric struct {
	Name         string                      `json:"name"`
	Description  string                      `json:"description"`
	BaseUnit     string                      `json:"baseUnit"`
	Measurements []ActuatorMetricMeasurement `json:"measurements"`
}

// PrimaryValue returns the VALUE measurement (or first measurement) if present.
func (m *ActuatorMetric) PrimaryValue() (float64, bool) {
	if m == nil || len(m.Measurements) == 0 {
		return 0, false
	}
	for _, meas := range m.Measurements {
		if strings.EqualFold(meas.Statistic, "VALUE") {
			return meas.Value, true
		}
	}
	return m.Measurements[0].Value, true
}

// FetchActuatorMetric fetches a single /actuator/metrics/<name> metric.
func (c *ActuatorClient) FetchActuatorMetric(ctx context.Context, metricName string) (*ActuatorMetric, error) {
	metricName = strings.TrimSpace(metricName)
	if metricName == "" || strings.ContainsAny(metricName, "/\\?#@ ") {
		return nil, fmt.Errorf("invalid actuator metric name %q", metricName)
	}
	raw, _, err := c.getJSON(ctx, "metrics/"+metricName, false)
	if err != nil {
		return nil, err
	}
	var metric ActuatorMetric
	if err := json.Unmarshal(raw, &metric); err != nil {
		return nil, fmt.Errorf("parse actuator metric %q: %w", metricName, err)
	}
	return &metric, nil
}

// FetchActuatorPerformanceSample collects CPU, JVM memory, and live thread metrics via Actuator.
func (c *ActuatorClient) FetchActuatorPerformanceSample(ctx context.Context) (ProcessMetricSample, error) {
	sample := ProcessMetricSample{
		Timestamp:   time.Now(),
		CPUPercent:  -1,
		HeapUsedMB:  -1,
		HeapMaxMB:   -1,
		RSSMB:       -1,
		ThreadCount: -1,
		Source:      "actuator",
	}
	gotAny := false

	if m, err := c.FetchActuatorMetric(ctx, "process.cpu.usage"); err == nil {
		if v, ok := m.PrimaryValue(); ok && isFiniteNonNeg(v) {
			sample.CPUPercent = v * 100.0
			gotAny = true
		}
	} else if errors.Is(err, ErrActuatorNonLoopback) || errors.Is(err, ErrActuatorUnavailable) || errors.Is(err, ErrActuatorEndpointNotExposed) {
		return sample, err
	}

	if m, err := c.FetchActuatorMetric(ctx, "jvm.memory.used"); err == nil {
		if v, ok := m.PrimaryValue(); ok && isFiniteNonNeg(v) {
			sample.HeapUsedMB = v / (1024 * 1024)
			gotAny = true
		}
	}
	if m, err := c.FetchActuatorMetric(ctx, "jvm.memory.max"); err == nil {
		if v, ok := m.PrimaryValue(); ok && isFiniteNonNeg(v) && v > 0 {
			sample.HeapMaxMB = v / (1024 * 1024)
			gotAny = true
		}
	}
	if m, err := c.FetchActuatorMetric(ctx, "jvm.threads.live"); err == nil {
		if v, ok := m.PrimaryValue(); ok && isFiniteNonNeg(v) {
			sample.ThreadCount = int(v + 0.5)
			gotAny = true
		}
	}
	if !gotAny {
		return sample, ErrActuatorEndpointNotExposed
	}
	return sample, nil
}

func isFiniteNonNeg(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func formatActuatorScalar(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}
