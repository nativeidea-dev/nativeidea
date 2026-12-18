package syntax

import (
	"context"
	"testing"
)

func TestPHPShapeTemporary(t *testing.T) {
	for _, source := range []string{
		`<?php function f() { $mesage = 1; $g = function () use (&$mesage) { return $mesage; }; return $mesage; }`,
		`<?php function f() { $mesage = 1; $g = function () { return $mesage; }; return $mesage; }`,
	} {
		d, _ := parse(context.Background(), "php", source)
		if d == nil { t.Fatal("parse failed") }
		t.Log(d.tree.RootNode().SExpr(d.language))
		d.tree.Release()
	}
}
