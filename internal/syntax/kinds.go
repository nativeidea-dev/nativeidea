// Tree-sitter node kind classification tables, Apache-2.0.
package syntax

import (
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

type localKinds struct {
	blocks, members, memberParents []string
	memberFields, labels           [][2]string
	redeclaration                  string
	implicitMembers                bool
}

func kindsFor(grammar string) localKinds {
	k := localKinds{blocks: []string{"block", "statement_block", "compound_statement", "statement_list", "statements"}, members: []string{"class_body", "declaration_list", "field_declaration_list", "enum_body", "interface_body"}}
	switch grammar {
	case "rust":
		k.blocks = []string{"block"}
		k.members = []string{"declaration_list", "field_declaration_list", "enum_variant_list"}
		k.memberFields = [][2]string{{"macro_invocation", "macro"}, {"field_initializer", "field"}}
		k.redeclaration = "shadow"
	case "javascript", "typescript", "tsx":
		k.blocks = []string{"statement_block", "switch_case", "switch_default", "class_static_block"}
		k.members = []string{"class_body", "interface_body", "object_type", "enum_body"}
		k.memberFields = [][2]string{{"labeled_statement", "label"}, {"jsx_attribute", ""}, {"jsx_opening_element", "name"}}
	case "python":
		k.blocks = []string{"block"}
		k.members = []string{}
		k.memberParents = []string{"class_definition"}
		k.memberFields = [][2]string{{"keyword_argument", "name"}}
		k.redeclaration = "merge"
	case "java":
		k.blocks = []string{"block", "constructor_body", "switch_block_statement_group"}
		k.members = []string{"class_body", "interface_body", "enum_body", "enum_body_declarations", "annotation_type_body"}
		k.memberFields = [][2]string{{"method_invocation", "name"}}
		k.implicitMembers = true
	case "kotlin":
		k.blocks = []string{"block", "statements", "control_structure_body"}
		k.members = []string{"class_body", "enum_class_body"}
		k.labels = [][2]string{{"value_argument", "="}}
		k.memberFields = [][2]string{{"navigation_suffix", ""}}
		k.implicitMembers = true
	case "c":
		k.blocks = []string{"compound_statement", "case_statement"}
		k.members = []string{"field_declaration_list", "enumerator_list"}
	case "cpp":
		k.blocks = []string{"compound_statement", "case_statement"}
		k.members = []string{"field_declaration_list", "declaration_list", "enumerator_list"}
		k.implicitMembers = true
	case "c_sharp":
		k.blocks = []string{"block", "switch_section"}
		k.members = []string{"declaration_list", "enum_member_declaration_list"}
		k.memberFields = [][2]string{{"argument", "name"}}
		k.implicitMembers = true
	case "ruby":
		k.blocks = []string{"body_statement", "then", "else", "do", "block_body", "begin", "ensure", "rescue", "when"}
		k.members = []string{}
		k.memberParents = []string{"class", "module", "singleton_class"}
		k.memberFields = [][2]string{{"call", "method"}}
		k.redeclaration = "merge"
	case "php":
		k.blocks = []string{"compound_statement", "case_statement", "default_statement", "switch_block"}
		k.members = []string{"declaration_list", "enum_declaration_list"}
		k.memberFields = [][2]string{{"member_access_expression", "name"}, {"member_call_expression", "name"}, {"nullsafe_member_access_expression", "name"}, {"nullsafe_member_call_expression", "name"}, {"scoped_call_expression", "name"}, {"argument", "name"}}
		k.redeclaration = "merge"
	case "swift":
		k.blocks = []string{"statements"}
		k.members = []string{"class_body", "protocol_body", "enum_class_body"}
		k.memberFields = [][2]string{{"value_argument_label", ""}, {"navigation_suffix", "suffix"}}
		k.implicitMembers = true
	case "scala":
		k.blocks = []string{"block", "indented_block", "case_block"}
		k.members = []string{"template_body"}
		k.implicitMembers = true
	case "lua":
		k.blocks = []string{"block", "chunk"}
		k.members = []string{}
		k.memberFields = [][2]string{{"method_index_expression", "method"}, {"field", "name"}}
		k.redeclaration = "shadow"
	case "bash":
		k.blocks = []string{"compound_statement", "do_group", "else_clause", "elif_clause", "case_item", "subshell"}
		k.members = []string{}
		k.redeclaration = "merge"
	case "dart":
		k.blocks = []string{"block", "switch_statement_case", "switch_statement_default"}
		k.members = []string{"class_body", "extension_body", "enum_body", "mixin_body"}
		k.memberFields = [][2]string{{"label", ""}, {"named_argument", ""}}
		k.implicitMembers = true
	case "elixir":
		k.blocks = []string{"do_block", "stab_clause", "body", "else_block", "after_block", "rescue_block", "catch_block"}
		k.members = []string{}
		k.redeclaration = "shadow"
	case "zig":
		k.blocks = []string{"block", "block_expression"}
		k.members = []string{"container_declaration", "struct_declaration", "enum_declaration", "union_declaration"}
	case "haskell":
		k.blocks = []string{"local_binds", "exp_do", "do"}
		k.members = []string{"declarations", "class_declarations", "instance_declarations"}
	case "clojure":
		k.blocks = []string{"list_lit"}
		k.members = []string{}
		k.redeclaration = "shadow"
	}
	return k
}

func (k localKinds) block(kind string) bool { return slices.Contains(k.blocks, kind) }

func (k localKinds) memberScope(d *document, n *gotreesitter.Node) bool {
	if n == nil || n.Parent() == nil {
		return true
	}
	kind := d.kind(n)
	if slices.Contains(k.members, kind) || (k.block(kind) || kind == "block") && slices.Contains(k.memberParents, d.kind(n.Parent())) {
		return true
	}
	for _, part := range []string{"class", "interface", "struct", "enum", "trait", "impl_item", "object_declaration", "object_definition", "record", "module", "namespace", "protocol", "extension", "mixin", "union", "template_body"} {
		if strings.Contains(kind, part) && !strings.Contains(kind, "expression") {
			return true
		}
	}
	return false
}

func (d *document) qualified(n *gotreesitter.Node) bool {
	p := n.Parent()
	if p == nil {
		return false
	}
	prev := d.kind(n.PrevSibling())
	if d.grammar == "clojure" && (prev == "/" || prev == "sym_ns" || d.kind(p) == "sym_ns") {
		return true
	}
	if slices.Contains([]string{".", "?.", "->", "::", "?->", "!.", ".?", "&.", "optional_chain"}, prev) || prev == ":" && d.kind(p) == "method_index_expression" {
		return true
	}
	k := kindsFor(d.grammar)
	field := d.field(n)
	for _, pair := range k.memberFields {
		if pair[0] == d.kind(p) && (pair[1] == "" || pair[1] == field) {
			return true
		}
		if p.NamedChildCount() == 1 && pair[0] == d.kind(p.Parent()) && (pair[1] == "" || pair[1] == d.field(p)) {
			return true
		}
	}
	for _, pair := range k.labels {
		if pair[0] == d.kind(p) && pair[1] == d.kind(n.NextSibling()) {
			return true
		}
	}
	return false
}
