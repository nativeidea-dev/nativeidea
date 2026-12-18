package workbench

import (
	"context"
	"reflect"
	"testing"
)

func TestSlintDeclarationRegions(t *testing.T) {
	source := `// component commentname
const caption = "component mesage";
export component Demo {
    in property <string> message;
    callback clicked(value: int);
    function render(label: string) -> string { return label; }
    Rectangle := Rect {}
}`
	regions := slintDeclarationRegions(context.Background(), source)
	got := make([]string, len(regions))
	for i, region := range regions {
		got[i] = source[region.Start:region.End]
	}
	want := []string{"caption", "Demo", "message", "clicked", "value", "render", "label", "Rectangle"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Slint declarations = %v, want %v", got, want)
	}
}
