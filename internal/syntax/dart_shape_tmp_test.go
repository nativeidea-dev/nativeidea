package syntax

import (
	"context"
	"testing"
)

func TestDartShapeTemporary(t *testing.T) {
	source := `void render({required String mesage, int count = 0}) { print(mesage); }
void caller() { render(mesage: 'hi'); }
class A { void render({required String mesage}) {} }
void caller2(A a) { a.render(mesage: 'x'); }`
	d, _ := parse(context.Background(), "dart", source)
	if d == nil { t.Fatal("parse failed") }
	defer d.tree.Release()
	t.Log(d.tree.RootNode().SExpr(d.language))
}
