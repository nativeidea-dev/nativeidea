package workbench

import (
	"github.com/nativeidea-dev/nativeidea/locales"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestInspectionProfiles(t *testing.T) {
	d := inspectionDraft{Global: defaultInspectionPreferences(), Project: defaultInspectionProjectPreferences(), ProjectScope: true}
	if inspectionActiveProfile(d) != inspectionProfileDefault {
		t.Fatal("project default differs from reference")
	}
	d = inspectionSetEnabled(d, inspectionProfileDefault, "lsp:gopls:SA1000", false)
	d = inspectionSetSeverity(d, inspectionProfileDefault, "lsp:gopls:SA1000", inspectionWarning)
	d = inspectionSetOption(d, inspectionProfileDefault, spellingInspection.ID, "processComments", false)
	source := d
	d = inspectionCopyProfile(d, inspectionProfileDefault, "Strict", "ide")
	if inspectionActiveProfile(d) != "ide:strict" || d.Global.Profile != inspectionProfileDefault || !reflect.DeepEqual(d.Global.IDEProfiles["strict"].Overrides, source.Global.Default) {
		t.Fatal("copy did not retain overrides or choose the profile for the current project")
	}
	copied := d.Global.IDEProfiles["strict"].Overrides
	*copied["lsp:gopls:SA1000"].Enabled = true
	copied[spellingInspection.ID].Options["processComments"] = true
	if *source.Global.Default["lsp:gopls:SA1000"].Enabled || source.Global.Default[spellingInspection.ID].Options["processComments"] {
		t.Fatal("copied profile shares pointer or option state")
	}
	if !inspectionProfileNameTaken(d, "Default", "ide", "") || inspectionProfileNameTaken(d, "Strict", "project", "") {
		t.Fatal("name validation crossed storage levels")
	}
	d = inspectionRenameProfile(d, "ide:strict", "Team")
	if d.Global.IDEProfiles["strict"].Name != "Team" {
		t.Fatal("rename failed")
	}
	d = inspectionCopyProfile(d, "ide:strict", "Zebra", "project")
	d = inspectionCopyProfile(d, "ide:strict", "Alpha", "project")
	want := []string{"project", "project:alpha", "project:zebra", "default", "ide:strict"}
	if got := inspectionProfileOptions(d, true); !slices.Equal(got, want) {
		t.Fatalf("profile order = %v", got)
	}
	d = inspectionDeleteProfile(d, "project:alpha")
	if inspectionActiveProfile(d) != inspectionProfileProject {
		t.Fatal("project deletion fallback differs")
	}
	d = inspectionChooseProfile(d, "ide:strict")
	d.Global.Profile = "ide:strict"
	d = inspectionDeleteProfile(d, "ide:strict")
	if inspectionActiveProfile(d) != inspectionProfileDefault || d.Global.Profile != inspectionProfileDefault {
		t.Fatal("IDE deletion retained a stale selection")
	}
	d.Project.Profile = "project:missing"
	if inspectionActiveProfile(d) != inspectionProfileDefault {
		t.Fatal("missing profile did not fall back")
	}
	d.ProjectScope = false
	if inspectionProfileExists(d, "project") || inspectionProfileExists(d, "project:zebra") {
		t.Fatal("project profiles available from the welcome page")
	}
	d.Global.IDEProfiles["copy"] = inspectionProfile{Name: "Default copy"}
	if got := inspectionCopyProfileName(d, "Default", "ide"); got != "Default copy 2" {
		t.Fatalf("copy name = %q", got)
	}
}

func TestInspectionTreeFilteringAndSubtreeToggle(t *testing.T) {
	d := inspectionDraft{Global: defaultInspectionPreferences(), Project: defaultInspectionProjectPreferences()}
	d.Global.IDEProfiles["team"] = inspectionProfile{Name: "Team", Overrides: map[string]inspectionOverride{"lsp:custom:rule": {}, "lsp:plugin:example:E10": {}}}
	seen := []inspectionSeenCode{{Producer: "gopls", Code: "SA10", Source: "staticcheck", Sample: "example"}, {Producer: "gopls", Code: "SA2"}}
	nodes := inspectionTreeWithOverrides(d, seen, locales.In("en"))
	byKey := inspectionNodeMap(nodes)
	server := byKey["Go/lsp:gopls"]
	if len(server.Children) != 2 || server.Children[0].Name != "SA2" || !strings.Contains(server.Children[1].Description, "staticcheck") || !strings.Contains(server.Children[1].Description, "example") {
		t.Fatalf("seen codes = %#v", server.Children)
	}
	if byKey["Other/lsp:custom:rule"].ID == "" || byKey["Plugins/lsp:plugin:example:E10"].ID == "" {
		t.Fatal("stored custom or plugin diagnostic missing")
	}
	if byKey["group:Go"].Description != "1 inspection." {
		t.Fatal("singular group description differs")
	}
	if !inspectionNodesEqual(nodes, inspectionTreeWithOverrides(d, seen, locales.In("en"))) {
		t.Fatal("unchanged option labels invalidate the tree")
	}
	filtered := filterInspectionNodes(nodes, "Go SA10")
	if inspectionNodeMap(filtered)["Go/lsp:gopls:SA10"].ID == "" || inspectionNodeMap(filtered)["Go/lsp:gopls:SA2"].ID != "" {
		t.Fatal("query words did not filter the subtree")
	}
	for _, id := range inspectionNodeIDs(server) {
		d = inspectionSetEnabled(d, inspectionProfileDefault, id, false)
	}
	if on, mixed := inspectionCheckState(d.Global.Default, server); on || mixed {
		t.Fatal("disabled subtree is not off")
	}
	d = inspectionSetEnabled(d, inspectionProfileDefault, server.Children[0].ID, true)
	if !inspectionCheckEnabled(d.Global.Default, server.Children[0].ID) {
		t.Fatal("child state depends on ancestor")
	}
	if on, mixed := inspectionCheckState(d.Global.Default, server); on || mixed {
		t.Fatal("disabled server must display off despite enabled child")
	}
	d = inspectionSetEnabled(d, inspectionProfileDefault, server.ID, true)
	if on, mixed := inspectionCheckState(d.Global.Default, server); on || !mixed {
		t.Fatal("enabled server with disabled child must be mixed")
	}
	if got := inspectionExpandedForQuery(nil, filtered, "SA10"); !slices.Contains(got, "group:Go") || !slices.Contains(got, "Go/lsp:gopls") {
		t.Fatalf("filtered expansion = %v", got)
	}
	if got := inspectionExpandedForQuery([]string{"custom"}, nodes, ""); !slices.Equal(got, []string{"custom"}) {
		t.Fatal("clearing query discarded expansion")
	}
}

func TestInspectionNormalizationAndReset(t *testing.T) {
	source := inspectionPreferences{Default: map[string]inspectionOverride{"builtin:spelling": {Severity: "invalid", Enabled: new(false), Options: map[string]bool{"processCode": false}}}}
	copy := normalizeInspectionPreferences(source)
	*copy.Default["builtin:spelling"].Enabled = true
	copy.Default["builtin:spelling"].Options["processCode"] = true
	if copy.Profile != inspectionProfileDefault || copy.Default["builtin:spelling"].Severity != inspectionAsReported || *source.Default["builtin:spelling"].Enabled || source.Default["builtin:spelling"].Options["processCode"] {
		t.Fatal("normalization lost defaults or shared mutable state")
	}
	d := inspectionDraft{Global: copy, Project: defaultInspectionProjectPreferences()}
	d = inspectionRestoreProfile(d, inspectionProfileDefault)
	if len(d.Global.Default) != 0 || len(copy.Default) == 0 {
		t.Fatal("restore did not isolate profile changes")
	}
}
