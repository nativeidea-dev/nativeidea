package workspace

import (
	"strings"
	"testing"
)

func TestRearrangeCodeGo(t *testing.T) {
	input := `package sample

import "fmt"

func helper() {}

// PublicAPI does something important.
func PublicAPI() { fmt.Println("hi") }

// Config holds settings.
type Config struct {
	Name string
}

const Version = "1.0"
`
	got := RearrangeCode("sample.go", "go", input)
	constIdx := strings.Index(got, "const Version")
	typeIdx := strings.Index(got, "// Config holds settings.")
	pubIdx := strings.Index(got, "// PublicAPI does something important.")
	helperIdx := strings.Index(got, "func helper()")
	if !(constIdx > 0 && constIdx < typeIdx && typeIdx < pubIdx && pubIdx < helperIdx) {
		t.Fatalf("unexpected Go rearrange order:\n%s", got)
	}
}

func TestRearrangeCodePython(t *testing.T) {
	input := `from .local import helper
import sys
import os
from __future__ import annotations

def run():
    pass
`
	got := RearrangeCode("app.py", "python", input)
	want := `from __future__ import annotations

import os
import sys

from .local import helper

def run():
    pass
`
	if got != want {
		t.Fatalf("Python rearrange mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRearrangeCodeTypeScriptRustJavaCJSON(t *testing.T) {
	tsIn := "import { b } from './b';\nimport react from 'react';\nimport 'polyfill';\n\nexport const x = 1;\n"
	tsGot := RearrangeCode("index.ts", "typescript", tsIn)
	if !(strings.Index(tsGot, "polyfill") < strings.Index(tsGot, "react") && strings.Index(tsGot, "react") < strings.Index(tsGot, "./b")) {
		t.Fatalf("TS rearrange mismatch:\n%s", tsGot)
	}

	rsIn := "use crate::foo;\nuse serde::Serialize;\nuse std::io;\n\nfn main() {}\n"
	rsGot := RearrangeCode("main.rs", "rust", rsIn)
	if !(strings.Index(rsGot, "std::io") < strings.Index(rsGot, "serde::Serialize") && strings.Index(rsGot, "serde::Serialize") < strings.Index(rsGot, "crate::foo")) {
		t.Fatalf("Rust rearrange mismatch:\n%s", rsGot)
	}

	jsonIn := `{"z":1,"a":2,"m":3}`
	jsonGot := RearrangeCode("config.json", "json", jsonIn)
	if !(strings.Index(jsonGot, `"a"`) < strings.Index(jsonGot, `"m"`) && strings.Index(jsonGot, `"m"`) < strings.Index(jsonGot, `"z"`)) {
		t.Fatalf("JSON rearrange mismatch:\n%s", jsonGot)
	}
}
