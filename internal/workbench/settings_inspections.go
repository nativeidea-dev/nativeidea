package workbench

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const inspectionsSettingsPage = "editor.inspections"

// inspectionSeverity defines the highlighting levels exposed by Inspections.
// An empty value keeps the severity reported by the language server.
type inspectionSeverity string

const (
	inspectionAsReported    inspectionSeverity = ""
	inspectionError         inspectionSeverity = "error"
	inspectionWarning       inspectionSeverity = "warning"
	inspectionWeakWarning   inspectionSeverity = "weakWarning"
	inspectionServerProblem inspectionSeverity = "serverProblem"
	inspectionTypo          inspectionSeverity = "typo"
	inspectionNone          inspectionSeverity = "none"
)

type inspectionOverride struct {
	Enabled  *bool              `json:"enabled,omitempty"`
	Severity inspectionSeverity `json:"severity,omitempty"`
	Options  map[string]bool    `json:"options,omitempty"`
}

type inspectionProfile struct {
	Name      string                        `json:"name"`
	Overrides map[string]inspectionOverride `json:"overrides,omitempty"`
}

type inspectionPreferences struct {
	Profile     string                        `json:"profile"`
	Default     map[string]inspectionOverride `json:"default,omitempty"`
	IDEProfiles map[string]inspectionProfile  `json:"ideProfiles,omitempty"`
}

type inspectionProjectPreferences struct {
	Profile         string                        `json:"profile"`
	Default         map[string]inspectionOverride `json:"default,omitempty"`
	ProjectProfiles map[string]inspectionProfile  `json:"projectProfiles,omitempty"`
}

type inspectionDraft struct {
	Global       inspectionPreferences
	Project      inspectionProjectPreferences
	ProjectScope bool
}

const (
	inspectionGroupGo           = "group:Go"
	inspectionGroupProofreading = "group:Proofreading"
	inspectionProfileDefault    = "default"
	inspectionProfileProject    = "project"
)

func defaultInspectionPreferences() inspectionPreferences {
	return inspectionPreferences{Profile: inspectionProfileDefault, Default: map[string]inspectionOverride{}, IDEProfiles: map[string]inspectionProfile{}}
}

func defaultInspectionProjectPreferences() inspectionProjectPreferences {
	return inspectionProjectPreferences{Profile: inspectionProfileDefault, Default: map[string]inspectionOverride{}, ProjectProfiles: map[string]inspectionProfile{}}
}

func normalizeInspectionPreferences(p inspectionPreferences) inspectionPreferences {
	if p.Profile == "" {
		p.Profile = inspectionProfileDefault
	}
	p.Default = cloneInspectionOverrides(p.Default)
	p.IDEProfiles = maps.Clone(p.IDEProfiles)
	if p.IDEProfiles == nil {
		p.IDEProfiles = map[string]inspectionProfile{}
	}
	for key, profile := range p.IDEProfiles {
		if profile.Name == "" {
			profile.Name = key
		}
		profile.Overrides = cloneInspectionOverrides(profile.Overrides)
		p.IDEProfiles[key] = profile
	}
	return p
}

func normalizeInspectionProjectPreferences(p inspectionProjectPreferences) inspectionProjectPreferences {
	if p.Profile == "" {
		p.Profile = inspectionProfileDefault
	}
	p.Default = cloneInspectionOverrides(p.Default)
	p.ProjectProfiles = maps.Clone(p.ProjectProfiles)
	if p.ProjectProfiles == nil {
		p.ProjectProfiles = map[string]inspectionProfile{}
	}
	for key, profile := range p.ProjectProfiles {
		if profile.Name == "" {
			profile.Name = key
		}
		profile.Overrides = cloneInspectionOverrides(profile.Overrides)
		p.ProjectProfiles[key] = profile
	}
	return p
}

func cloneInspectionOverrides(overrides map[string]inspectionOverride) map[string]inspectionOverride {
	result := make(map[string]inspectionOverride, len(overrides))
	for id, override := range overrides {
		if override.Enabled != nil {
			value := *override.Enabled
			override.Enabled = &value
		}
		if !slices.Contains(inspectionSeverityOptions(), override.Severity) {
			override.Severity = inspectionAsReported
		}
		override.Options = maps.Clone(override.Options)
		result[id] = override
	}
	return result
}

func cloneInspectionPreferences(p inspectionPreferences) inspectionPreferences {
	return normalizeInspectionPreferences(p)
}

func cloneInspectionProjectPreferences(p inspectionProjectPreferences) inspectionProjectPreferences {
	return normalizeInspectionProjectPreferences(p)
}

func inspectionEnabledByDefault(id string) bool {
	definition, ok := inspectionDefinitionByID(id)
	return !ok || definition.DefaultEnabled
}

func inspectionNodeIDs(node inspectionNode) []string {
	ids := make([]string, 0, 1+len(node.Children))
	if node.ID != "" {
		ids = append(ids, node.ID)
	}
	for _, child := range node.Children {
		ids = append(ids, inspectionNodeIDs(child)...)
	}
	return ids
}

func inspectionNodeMap(nodes []inspectionNode) map[string]inspectionNode {
	result := map[string]inspectionNode{}
	var visit func([]inspectionNode)
	visit = func(items []inspectionNode) {
		for _, item := range items {
			result[item.Key] = item
			visit(item.Children)
		}
	}
	visit(nodes)
	return result
}

func inspectionNodePath(nodes []inspectionNode, id string) []string {
	for _, node := range nodes {
		if node.ID == id {
			return []string{node.Key}
		}
		if path := inspectionNodePath(node.Children, id); len(path) > 0 {
			return append([]string{node.Key}, path...)
		}
	}
	return nil
}

func inspectionOverrideMaps(d inspectionDraft) []map[string]inspectionOverride {
	mapsByProfile := []map[string]inspectionOverride{d.Global.Default, d.Project.Default}
	ideKeys := make([]string, 0, len(d.Global.IDEProfiles))
	for key := range d.Global.IDEProfiles {
		ideKeys = append(ideKeys, key)
	}
	sort.Strings(ideKeys)
	for _, key := range ideKeys {
		mapsByProfile = append(mapsByProfile, d.Global.IDEProfiles[key].Overrides)
	}
	projectKeys := make([]string, 0, len(d.Project.ProjectProfiles))
	for key := range d.Project.ProjectProfiles {
		projectKeys = append(projectKeys, key)
	}
	sort.Strings(projectKeys)
	for _, key := range projectKeys {
		mapsByProfile = append(mapsByProfile, d.Project.ProjectProfiles[key].Overrides)
	}
	return mapsByProfile
}

func inspectionStoredOverrides(d inspectionDraft, id string) map[string]inspectionOverride {
	if strings.HasPrefix(id, "project:") {
		key := strings.TrimPrefix(id, "project:")
		if profile, ok := d.Project.ProjectProfiles[key]; ok {
			return profile.Overrides
		}
		return nil
	}
	if strings.HasPrefix(id, "ide:") {
		key := strings.TrimPrefix(id, "ide:")
		if profile, ok := d.Global.IDEProfiles[key]; ok {
			return profile.Overrides
		}
		return nil
	}
	if id == inspectionProfileProject {
		return d.Project.Default
	}
	if id == inspectionProfileDefault {
		return d.Global.Default
	}
	return nil
}

func inspectionProfileExists(d inspectionDraft, id string) bool {
	if id == inspectionProfileDefault {
		return true
	}
	if inspectionProfileLevel(id) == "project" && !d.ProjectScope {
		return false
	}
	if id == inspectionProfileProject {
		return true
	}
	if strings.HasPrefix(id, "ide:") {
		_, ok := d.Global.IDEProfiles[strings.TrimPrefix(id, "ide:")]
		return ok
	}
	if strings.HasPrefix(id, "project:") {
		_, ok := d.Project.ProjectProfiles[strings.TrimPrefix(id, "project:")]
		return ok
	}
	return false
}

func inspectionActiveProfile(d inspectionDraft) string {
	id := d.Global.Profile
	if d.ProjectScope {
		id = d.Project.Profile
	}
	if !inspectionProfileExists(d, id) {
		return inspectionProfileDefault
	}
	return id
}

func inspectionChooseProfile(d inspectionDraft, id string) inspectionDraft {
	if !inspectionProfileExists(d, id) {
		return d
	}
	if d.ProjectScope {
		d.Project.Profile = id
	} else {
		d.Global.Profile = id
	}
	return d
}

func inspectionActiveOverrides(d inspectionDraft) map[string]inspectionOverride {
	return inspectionStoredOverrides(d, inspectionActiveProfile(d))
}

func inspectionProfileLabel(d inspectionDraft, id string) string {
	switch id {
	case inspectionProfileDefault:
		return "Default"
	case inspectionProfileProject:
		return "Project Default"
	}
	if strings.HasPrefix(id, "ide:") {
		if p, ok := d.Global.IDEProfiles[strings.TrimPrefix(id, "ide:")]; ok && p.Name != "" {
			return p.Name
		}
	}
	if strings.HasPrefix(id, "project:") {
		if p, ok := d.Project.ProjectProfiles[strings.TrimPrefix(id, "project:")]; ok && p.Name != "" {
			return p.Name
		}
	}
	return id
}

func inspectionProfileLevel(id string) string {
	if strings.HasPrefix(id, "project:") || id == inspectionProfileProject {
		return "project"
	}
	return "ide"
}

func inspectionProfileOptions(d inspectionDraft, hasProject bool) []string {
	copies := func(prefix string, profiles map[string]inspectionProfile) []string {
		ids := make([]string, 0, len(profiles))
		for key := range profiles {
			ids = append(ids, prefix+key)
		}
		slices.SortFunc(ids, func(a, b string) int {
			return strings.Compare(inspectionProfileLabel(d, a), inspectionProfileLabel(d, b))
		})
		return ids
	}
	var options []string
	if hasProject {
		options = append(options, inspectionProfileProject)
		options = append(options, copies("project:", d.Project.ProjectProfiles)...)
	}
	options = append(options, inspectionProfileDefault)
	return append(options, copies("ide:", d.Global.IDEProfiles)...)
}

func inspectionProfileNameTaken(d inspectionDraft, name, level, ownID string) bool {
	name = strings.TrimSpace(name)
	for _, id := range inspectionProfileOptions(d, true) {
		if id != ownID && inspectionProfileLevel(id) == level && inspectionProfileLabel(d, id) == name {
			return true
		}
	}
	return false
}

func inspectionCopyProfileName(d inspectionDraft, name, level string) string {
	base := name + " copy"
	candidate := base
	for n := 2; inspectionProfileNameTaken(d, candidate, level, ""); n++ {
		candidate = base + " " + strconv.Itoa(n)
	}
	return candidate
}

func inspectionOverrideWith(override inspectionOverride, update func(*inspectionOverride)) inspectionOverride {
	update(&override)
	if override.Enabled == nil && override.Severity == inspectionAsReported && len(override.Options) == 0 {
		return inspectionOverride{}
	}
	return override
}

func inspectionUpdateOverride(d inspectionDraft, profileID, inspectionID string, update func(*inspectionOverride)) inspectionDraft {
	d.Global = cloneInspectionPreferences(d.Global)
	d.Project = cloneInspectionProjectPreferences(d.Project)
	overrides := inspectionStoredOverrides(d, profileID)
	if overrides == nil {
		return d
	}
	override := inspectionOverrideWith(overrides[inspectionID], update)
	if reflect.DeepEqual(override, inspectionOverride{}) {
		delete(overrides, inspectionID)
	} else {
		overrides[inspectionID] = override
	}
	return d
}

func inspectionSetEnabled(d inspectionDraft, profileID, id string, enabled bool) inspectionDraft {
	baseline := inspectionEnabledByDefault(id)
	return inspectionUpdateOverride(d, profileID, id, func(override *inspectionOverride) {
		if enabled == baseline {
			override.Enabled = nil
			return
		}
		value := enabled
		override.Enabled = &value
	})
}

func inspectionSetSeverity(d inspectionDraft, profileID, id string, severity inspectionSeverity) inspectionDraft {
	return inspectionUpdateOverride(d, profileID, id, func(override *inspectionOverride) { override.Severity = severity })
}

func inspectionSetOption(d inspectionDraft, profileID, id, key string, value bool) inspectionDraft {
	definition, ok := inspectionDefinitionByID(id)
	if !ok {
		return d
	}
	defaultValue := true
	for _, option := range definition.Options {
		if option.Key == key {
			defaultValue = option.Default
			break
		}
	}
	return inspectionUpdateOverride(d, profileID, id, func(override *inspectionOverride) {
		options := maps.Clone(override.Options)
		if value == defaultValue {
			delete(options, key)
		} else {
			if options == nil {
				options = map[string]bool{}
			}
			options[key] = value
		}
		if len(options) == 0 {
			override.Options = nil
		} else {
			override.Options = options
		}
	})
}

func inspectionCheckState(overrides map[string]inspectionOverride, node inspectionNode) (checked, mixed bool) {
	if node.ID != "" && !inspectionCheckEnabled(overrides, node.ID) {
		return false, false
	}
	ids := inspectionNodeIDs(node)
	if len(ids) == 0 {
		return false, false
	}
	on := 0
	for _, id := range ids {
		if inspectionCheckEnabled(overrides, id) {
			on++
		}
	}
	return on == len(ids), on > 0 && on < len(ids)
}

func inspectionSeverityOptions() []inspectionSeverity {
	return []inspectionSeverity{inspectionAsReported, inspectionError, inspectionWarning, inspectionWeakWarning, inspectionServerProblem, inspectionTypo, inspectionNone}
}

func inspectionSeverityLabel(cx *core.Scope, severity inspectionSeverity) string {
	tr := locales.For(cx)
	switch severity {
	case inspectionError:
		return tr.SettingsInspectionError()
	case inspectionWarning:
		return tr.SettingsInspectionWarning()
	case inspectionWeakWarning:
		return tr.SettingsInspectionWeakWarning()
	case inspectionServerProblem:
		return tr.SettingsInspectionServerProblem()
	case inspectionTypo:
		return tr.SettingsInspectionTypo()
	case inspectionNone:
		return tr.SettingsInspectionNoHighlighting()
	default:
		return tr.SettingsInspectionAsReported()
	}
}

func inspectionTreeItems(nodes []inspectionNode) []base.TreeItem {
	items := make([]base.TreeItem, 0, len(nodes))
	for _, node := range nodes {
		item := base.TreeItem{ID: node.Key, Label: node.Name}
		if len(node.Children) > 0 {
			item.Children = inspectionTreeItems(node.Children)
		}
		items = append(items, item)
	}
	return items
}

func inspectionProfileNameKey(name string, existing map[string]inspectionProfile) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
	}
	key := strings.Trim(b.String(), "-")
	if key == "" {
		key = "profile"
	}
	base := key
	for index := 2; existing[key].Name != ""; index++ {
		key = base + "-" + strconv.Itoa(index)
	}
	return key
}

func inspectionCopyProfile(d inspectionDraft, source, name, level string) inspectionDraft {
	name = strings.TrimSpace(name)
	if name == "" || inspectionProfileNameTaken(d, name, level, "") || level == "project" && !d.ProjectScope {
		return d
	}
	d.Global = cloneInspectionPreferences(d.Global)
	d.Project = cloneInspectionProjectPreferences(d.Project)
	if level == "project" {
		key := inspectionProfileNameKey(name, d.Project.ProjectProfiles)
		d.Project.ProjectProfiles[key] = inspectionProfile{Name: strings.TrimSpace(name), Overrides: cloneInspectionOverrides(inspectionStoredOverrides(d, source))}
		return inspectionChooseProfile(d, "project:"+key)
	}
	key := inspectionProfileNameKey(name, d.Global.IDEProfiles)
	d.Global.IDEProfiles[key] = inspectionProfile{Name: strings.TrimSpace(name), Overrides: cloneInspectionOverrides(inspectionStoredOverrides(d, source))}
	return inspectionChooseProfile(d, "ide:"+key)
}

func inspectionRenameProfile(d inspectionDraft, id, name string) inspectionDraft {
	d.Global = cloneInspectionPreferences(d.Global)
	d.Project = cloneInspectionProjectPreferences(d.Project)
	name = strings.TrimSpace(name)
	if name == "" || inspectionProfileNameTaken(d, name, inspectionProfileLevel(id), id) {
		return d
	}
	if strings.HasPrefix(id, "project:") {
		key := strings.TrimPrefix(id, "project:")
		if profile, ok := d.Project.ProjectProfiles[key]; ok {
			profile.Name = name
			d.Project.ProjectProfiles[key] = profile
		}
	} else if strings.HasPrefix(id, "ide:") {
		key := strings.TrimPrefix(id, "ide:")
		if profile, ok := d.Global.IDEProfiles[key]; ok {
			profile.Name = name
			d.Global.IDEProfiles[key] = profile
		}
	}
	return d
}

func inspectionDeleteProfile(d inspectionDraft, id string) inspectionDraft {
	d.Global = cloneInspectionPreferences(d.Global)
	d.Project = cloneInspectionProjectPreferences(d.Project)
	if strings.HasPrefix(id, "project:") {
		key := strings.TrimPrefix(id, "project:")
		delete(d.Project.ProjectProfiles, key)
		if d.Project.Profile == id {
			d.Project.Profile = inspectionProfileProject
		}
	} else if strings.HasPrefix(id, "ide:") {
		key := strings.TrimPrefix(id, "ide:")
		delete(d.Global.IDEProfiles, key)
		if d.Global.Profile == id {
			d.Global.Profile = inspectionProfileDefault
		}
		if d.Project.Profile == id {
			d.Project.Profile = inspectionProfileDefault
		}
	}
	return d
}

func (w *workbench) inspectionDraft(root string) inspectionDraft {
	global := normalizeInspectionPreferences(w.inspectionPreferences.Get())
	project := normalizeInspectionProjectPreferences(w.inspectionProjects.Get()[root])
	if root == "" {
		project = defaultInspectionProjectPreferences()
		project.Profile = ""
	}
	return inspectionDraft{Global: global, Project: project, ProjectScope: root != ""}
}

func (w *workbench) applyInspectionSettings(d *settingsDialog) error {
	state := d.inspections.Get()
	global := normalizeInspectionPreferences(state.Global)
	if !reflect.DeepEqual(state.Global, d.savedInspections.Global) {
		if err := w.inspectionPreferences.Set(global); err != nil {
			return err
		}
		d.savedInspections.Global = state.Global
	}
	if d.projectRoot != "" && !reflect.DeepEqual(state.Project, d.savedInspections.Project) {
		project := normalizeInspectionProjectPreferences(state.Project)
		if err := w.inspectionProjects.Update(func(old map[string]inspectionProjectPreferences) map[string]inspectionProjectPreferences {
			next := maps.Clone(old)
			if next == nil {
				next = map[string]inspectionProjectPreferences{}
			}
			if reflect.DeepEqual(project, defaultInspectionProjectPreferences()) {
				delete(next, d.projectRoot)
			} else {
				next[d.projectRoot] = project
			}
			return next
		}); err != nil {
			return err
		}
	}
	d.savedInspections = state
	return nil
}

func (w *workbench) inspectionSettingsForProject(root string) inspectionDraft {
	return w.inspectionDraft(root)
}

func filterInspectionNodes(nodes []inspectionNode, query string) []inspectionNode {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nodes
	}
	var visit func([]inspectionNode, string) []inspectionNode
	visit = func(items []inspectionNode, trail string) []inspectionNode {
		result := make([]inspectionNode, 0, len(items))
		for _, node := range items {
			haystack := strings.ToLower(trail + " " + node.Name + " " + node.ID + " " + node.Description)
			match := true
			for _, term := range terms {
				if !strings.Contains(haystack, term) {
					match = false
					break
				}
			}
			children := visit(node.Children, trail+" "+node.Name)
			if match {
				result = append(result, node)
			} else if len(children) > 0 {
				node.Children = children
				result = append(result, node)
			}
		}
		return result
	}
	return visit(nodes, "")
}

func inspectionExpandedForQuery(expanded []string, nodes []inspectionNode, query string) []string {
	if strings.TrimSpace(query) == "" {
		return expanded
	}
	result := slices.Clone(expanded)
	seen := make(map[string]bool, len(result))
	for _, id := range result {
		seen[id] = true
	}
	var visit func([]inspectionNode)
	visit = func(items []inspectionNode) {
		for _, node := range items {
			if len(node.Children) == 0 {
				continue
			}
			if !seen[node.Key] {
				result = append(result, node.Key)
				seen[node.Key] = true
			}
			visit(node.Children)
		}
	}
	visit(nodes)
	return result
}

func inspectionCheckEnabled(overrides map[string]inspectionOverride, id string) bool {
	value := inspectionEnabledByDefault(id)
	if override := overrides[id].Enabled; override != nil {
		value = *override
	}
	return value
}

func inspectionRestoreProfile(d inspectionDraft, profileID string) inspectionDraft {
	return inspectionUpdateProfileOverrides(d, profileID, map[string]inspectionOverride{})
}

func inspectionUpdateProfileOverrides(d inspectionDraft, profileID string, overrides map[string]inspectionOverride) inspectionDraft {
	d.Global = cloneInspectionPreferences(d.Global)
	d.Project = cloneInspectionProjectPreferences(d.Project)
	if profileID == inspectionProfileProject {
		d.Project.Default = cloneInspectionOverrides(overrides)
	} else if strings.HasPrefix(profileID, "project:") {
		key := strings.TrimPrefix(profileID, "project:")
		if profile, ok := d.Project.ProjectProfiles[key]; ok {
			profile.Overrides = cloneInspectionOverrides(overrides)
			d.Project.ProjectProfiles[key] = profile
		}
	} else if strings.HasPrefix(profileID, "ide:") {
		key := strings.TrimPrefix(profileID, "ide:")
		if profile, ok := d.Global.IDEProfiles[key]; ok {
			profile.Overrides = cloneInspectionOverrides(overrides)
			d.Global.IDEProfiles[key] = profile
		}
	} else {
		d.Global.Default = cloneInspectionOverrides(overrides)
	}
	return d
}

func inspectionDiagnosticSeverity(original int, override inspectionSeverity) int {
	switch override {
	case inspectionError:
		return 0
	case inspectionWarning, inspectionServerProblem:
		return 1
	case inspectionWeakWarning, inspectionTypo:
		return 2
	case inspectionNone:
		return 3
	default:
		return original
	}
}

func inspectionDiagnosticCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "null" {
		return ""
	}
	var decoded string
	if json.Unmarshal([]byte(code), &decoded) == nil {
		return decoded
	}
	return code
}
