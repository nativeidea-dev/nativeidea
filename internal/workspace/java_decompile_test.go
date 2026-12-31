package workspace

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestJavaDecompileSafeJarEntryValidationAndSizeCap(t *testing.T) {
	invalidNames := []string{
		"",
		"/",
		"/p/Outer.java",
		"/java.base/p/Outer.java",
		"C:/p/Outer.java",
		"d:/p/Outer.java",
		"C:p/Outer.java",
		`p\Outer.java`,
		"../p/Outer.java",
		"p/../Outer.java",
		"./p/Outer.java",
		"p//Outer.java",
		"p/Outer.java/",
		"p/Outer.java\x00",
		"mod!/p/Outer.java",
	}
	for _, name := range invalidNames {
		if IsSafeJarEntryName(name) {
			t.Errorf("IsSafeJarEntryName(%q) = true, want false", name)
		}
	}
	validNames := []string{
		"p/Outer.java",
		"java.base/p/Outer.java",
		"Outer.java",
	}
	for _, name := range validNames {
		if !IsSafeJarEntryName(name) {
			t.Errorf("IsSafeJarEntryName(%q) = false, want true", name)
		}
	}

	// Build a ZIP containing leading-slash / Windows-drive shadowing entries BEFORE valid entries,
	// plus an oversized (>4 MiB) entry.
	jarPath := filepath.Join(t.TempDir(), "test-sources.jar")
	f, err := os.Create(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	writeEntry := func(name string, body []byte) {
		t.Helper()
		w, cErr := zw.Create(name)
		if cErr != nil {
			t.Fatal(cErr)
		}
		if _, wErr := w.Write(body); wErr != nil {
			t.Fatal(wErr)
		}
	}
	writeEntry("/p/Outer.java", []byte("SHADOW_LEADING_SLASH"))
	writeEntry("/java.base/p/Outer.java", []byte("SHADOW_MOD_LEADING_SLASH"))
	writeEntry("C:/p/Outer.java", []byte("SHADOW_WINDOWS_DRIVE"))
	writeEntry("p/Outer.java", []byte("VALID_OUTER"))
	writeEntry("java.base/p/Outer.java", []byte("VALID_MOD_OUTER"))
	writeEntry("p/Huge.java", bytes.Repeat([]byte("a"), MaxJarEntryReadBytes+1))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// Unsafe entry names passed to ReadJarEntry must be rejected directly.
	for _, bad := range []string{"/p/Outer.java", "/java.base/p/Outer.java", "C:/p/Outer.java", "../p/Outer.java"} {
		if _, rErr := ReadJarEntry(jarPath, bad); rErr == nil {
			t.Fatalf("ReadJarEntry(%q) succeeded, want error", bad)
		}
	}

	// Valid entry must NOT be shadowed by earlier "/p/Outer.java" or "/java.base/p/Outer.java".
	got, err := ReadJarEntry(jarPath, "p/Outer.java")
	if err != nil || string(got) != "VALID_OUTER" {
		t.Fatalf("ReadJarEntry(p/Outer.java) = (%q, %v), want (VALID_OUTER, nil)", string(got), err)
	}
	gotMod, err := ReadJarEntry(jarPath, "java.base/p/Outer.java")
	if err != nil || string(gotMod) != "VALID_MOD_OUTER" {
		t.Fatalf("ReadJarEntry(java.base/p/Outer.java) = (%q, %v), want (VALID_MOD_OUTER, nil)", string(gotMod), err)
	}

	// ListJarEntries must exclude unsafe entries.
	entries, err := ListJarEntries(jarPath, 100)
	if err != nil {
		t.Fatalf("ListJarEntries error: %v", err)
	}
	for _, e := range entries {
		if !IsSafeJarEntryName(e) {
			t.Fatalf("ListJarEntries returned unsafe entry %q", e)
		}
	}

	// >4 MiB entry must return explicit ErrJarEntryTooLarge instead of silently truncating with err == nil.
	data, err := ReadJarEntry(jarPath, "p/Huge.java")
	if !errors.Is(err, ErrJarEntryTooLarge) {
		t.Fatalf("ReadJarEntry(>4MiB) = (len=%d, err=%v), want ErrJarEntryTooLarge", len(data), err)
	}
}
