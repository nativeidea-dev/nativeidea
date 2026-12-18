package livetemplates

import (
	"slices"
	"strings"
	"testing"
)

func TestReactBuiltinLiveTemplates(t *testing.T) {
	builtins := BuiltinTemplates()
	for _, tc := range []struct {
		abbrev string
		want   string
	}{
		{"rfc", "export function UserCard()"},
		{"rfce", "export default UserCard;"},
		{"rafce", "const UserCard = () =>"},
		{"rcc", "export default class UserCard extends Component"},
	} {
		var found *Template
		for i := range builtins {
			if builtins[i].Abbrev == tc.abbrev && slices.Contains(builtins[i].Contexts, "typescriptreact") {
				found = &builtins[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("React live template %q not found for typescriptreact", tc.abbrev)
		}
		exp := Expand(*found, Environment{
			Language: "typescriptreact",
			FilePath: "src/components/UserCard.tsx",
		})
		if !strings.Contains(exp.Text, tc.want) {
			t.Fatalf("React template %q expanded to %q, want substring %q", tc.abbrev, exp.Text, tc.want)
		}
	}
}
