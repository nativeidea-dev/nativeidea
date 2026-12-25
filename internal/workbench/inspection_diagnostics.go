package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
)

type inspectionSeenCode struct {
	Producer string `json:"producer"`
	Code     string `json:"code"`
	Source   string `json:"source"`
	Sample   string `json:"sample"`
}

const inspectionSeenLimit = 500

func noteInspectionCodes(seen []inspectionSeenCode, producer string, items []editor.Diagnostic) []inspectionSeenCode {
	known := make(map[string]bool, len(seen))
	for _, entry := range seen {
		known[entry.Producer+"\x00"+entry.Code] = true
	}
	next := seen
	for _, item := range items {
		code := inspectionDiagnosticCode(item.Code)
		key := producer + "\x00" + code
		if producer == "" || code == "" || known[key] {
			continue
		}
		if len(next) == len(seen) {
			next = slices.Clone(seen)
		}
		sample := []rune(item.Message)
		next = append(next, inspectionSeenCode{Producer: producer, Code: code, Source: item.Source, Sample: string(sample[:min(200, len(sample))])})
		known[key] = true
	}
	if len(next) > inspectionSeenLimit {
		next = slices.Clone(next[len(next)-inspectionSeenLimit:])
	}
	return next
}

func inspectionSourceProducer(producer, source string) string {
	source = strings.TrimSpace(source)
	if source == "" || strings.EqualFold(source, producer) {
		return ""
	}
	return strings.ToLower(source)
}

// inspectionItemEnabled evaluates enablement with precedence:
// code override > source override > producer override > default enabled.
func inspectionItemEnabled(overrides map[string]inspectionOverride, base, producer string, item editor.Diagnostic) bool {
	if !inspectionCheckEnabled(overrides, base) {
		return false
	}
	code := inspectionDiagnosticCode(item.Code)
	sourceProd := inspectionSourceProducer(producer, item.Source)
	sourceBase := ""
	if sourceProd != "" {
		sourceBase = inspectionProducerID(sourceProd)
		if rule, ok := overrides[sourceBase]; ok && rule.Enabled != nil && !*rule.Enabled {
			return false
		}
	}
	if code != "" {
		if rule, ok := overrides[base+":"+code]; ok && rule.Enabled != nil {
			return *rule.Enabled
		}
		if sourceBase != "" {
			if rule, ok := overrides[sourceBase+":"+code]; ok && rule.Enabled != nil {
				return *rule.Enabled
			}
			if rule, ok := overrides[base+":"+sourceProd+":"+code]; ok && rule.Enabled != nil {
				return *rule.Enabled
			}
		}
	}
	return true
}

// Preserve the received reports. Profile edits can then re-grade or restore them immediately.
func applyInspectionProfile(overrides map[string]inspectionOverride, producer string, items []editor.Diagnostic) []editor.Diagnostic {
	base := inspectionProducerID(producer)
	if !inspectionCheckEnabled(overrides, base) {
		return nil
	}
	var out []editor.Diagnostic
	for index, item := range items {
		if !inspectionItemEnabled(overrides, base, producer, item) {
			if out == nil {
				out = make([]editor.Diagnostic, index, len(items))
				copy(out, items[:index])
			}
			continue
		}
		level := inspectionRuleLevelForDiagnostic(overrides, producer, item)
		severity := editor.Severity(inspectionDiagnosticSeverity(int(item.Severity), level))
		if severity != item.Severity && out == nil {
			out = make([]editor.Diagnostic, index, len(items))
			copy(out, items[:index])
		}
		if out != nil {
			item.Severity = severity
			out = append(out, item)
		}
	}
	if out == nil {
		return items
	}
	return out
}

func inspectionRuleLevel(overrides map[string]inspectionOverride, base, code string) inspectionSeverity {
	if code = inspectionDiagnosticCode(code); code != "" {
		if level := overrides[base+":"+code].Severity; level != inspectionAsReported {
			return level
		}
	}
	if level := overrides[base].Severity; level != inspectionAsReported {
		return level
	}
	definition, _ := inspectionDefinitionByID(base)
	return definition.DefaultLevel
}

// inspectionRuleLevelForDiagnostic resolves the effective inspection severity for
// an LSP, built-in, or plugin diagnostic using code -> source -> producer -> default precedence.
func inspectionRuleLevelForDiagnostic(overrides map[string]inspectionOverride, producer string, item editor.Diagnostic) inspectionSeverity {
	base := inspectionProducerID(producer)
	code := inspectionDiagnosticCode(item.Code)
	sourceProd := inspectionSourceProducer(producer, item.Source)
	sourceBase := ""
	if sourceProd != "" {
		sourceBase = inspectionProducerID(sourceProd)
	}
	if code != "" {
		if level := overrides[base+":"+code].Severity; level != inspectionAsReported {
			return level
		}
		if sourceBase != "" {
			if level := overrides[base+":"+sourceProd+":"+code].Severity; level != inspectionAsReported {
				return level
			}
			if level := overrides[sourceBase+":"+code].Severity; level != inspectionAsReported {
				return level
			}
		}
	}
	if sourceBase != "" {
		if level := overrides[sourceBase].Severity; level != inspectionAsReported {
			return level
		}
	}
	if level := overrides[base].Severity; level != inspectionAsReported {
		return level
	}
	definition, _ := inspectionDefinitionByID(base)
	return definition.DefaultLevel
}

func (w *workbench) activeInspectionOverrides() map[string]inspectionOverride {
	return w.inspectionOverridesFor(w.project.Get())
}

func (w *workbench) inspectionOverridesFor(tree *projectTree) map[string]inspectionOverride {
	root := ""
	if tree != nil {
		root = tree.root.Path
	}
	return inspectionActiveOverrides(w.inspectionSettingsForProject(root))
}

func (w *workbench) filteredInspections(producer string, items []editor.Diagnostic) []editor.Diagnostic {
	return applyInspectionProfile(w.activeInspectionOverrides(), producer, items)
}

func (w *workbench) filteredInspectionsFor(tree *projectTree, producer string, items []editor.Diagnostic) []editor.Diagnostic {
	return applyInspectionProfile(w.inspectionOverridesFor(tree), producer, items)
}
