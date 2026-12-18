package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestEditorDocumentEncodingDetection(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	utf16le := append([]byte{0xff, 0xfe}, encodeUTF16("hello\r\nworld", true)...)
	utf16be := append([]byte{0xfe, 0xff}, encodeUTF16("hello\nworld", false)...)
	withoutBOM := encodeUTF16("hello\nworld", true)
	gbk, err := EncodeFileText("中文测试\r\n第二行", "gbk", false)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := []struct {
		name, encoding, text string
		data                 []byte
		bom                  bool
	}{
		{"utf8.txt", "utf-8", "hello", []byte("\xef\xbb\xbfhello"), true},
		{"utf16le.txt", "utf-16le", "hello\nworld", utf16le, true},
		{"utf16be.txt", "utf-16be", "hello\nworld", utf16be, true},
		{"utf16-inferred.txt", "utf-16le", "hello\nworld", withoutBOM, false},
		{"team.properties", "gbk", "中文测试\n第二行", gbk, false},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			path := filepath.Join(root, fixture.name)
			if err := os.WriteFile(path, fixture.data, 0600); err != nil {
				t.Fatal(err)
			}
			fallback, properties := "utf-8", "utf-8"
			if fixture.encoding == "gbk" {
				fallback, properties = "gbk", "gbk"
			}
			doc, err := folder.OpenEditorDocumentWithEncoding(fixture.name, false,
				EncodingOptions{Fallback: fallback, Properties: properties, ApplyASCII: true})
			if err != nil {
				t.Fatal(err)
			}
			if doc.Kind != TextFile || doc.Text != fixture.text || doc.Encoding != fixture.encoding || doc.HasBOM != fixture.bom {
				t.Fatalf("document = text %q encoding %q BOM %v kind %v", doc.Text, doc.Encoding, doc.HasBOM, doc.Kind)
			}
			if fixture.name == "utf16le.txt" && doc.LineEndings != "CRLF" ||
				fixture.name != "utf16le.txt" && doc.LineEndings != "LF" && fixture.encoding != "gbk" {
				t.Fatalf("line endings = %q", doc.LineEndings)
			}
		})
	}
	path := filepath.Join(root, "binary.bin")
	if err := os.WriteFile(path, []byte{0, 'x', 0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := folder.OpenEditorDocument("binary.bin", false)
	if err != nil || binary.Kind != HexFile || !binary.Binary {
		t.Fatalf("binary document = %#v, %v", binary, err)
	}

	shortUTF16Path := filepath.Join(root, "short-utf16.bin")
	if err := os.WriteFile(shortUTF16Path, encodeUTF16("A", false), 0600); err != nil {
		t.Fatal(err)
	}
	shortUTF16, err := folder.OpenEditorDocumentWithEncoding("short-utf16.bin", false,
		EncodingOptions{Fallback: "utf-16be"})
	if err != nil || shortUTF16.Kind != TextFile || shortUTF16.Text != "A" || shortUTF16.Encoding != "utf-16be" {
		t.Fatalf("short UTF-16 document = %#v, %v", shortUTF16, err)
	}
}

func TestEncodingConvertReloadAndSafeSave(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "legacy.txt")
	original, err := EncodeFileText("中文 café", "gbk", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := folder.OpenEditorDocumentWithEncoding("legacy.txt", false, EncodingOptions{Fallback: "gbk", ApplyASCII: true})
	if err != nil || doc.Text != "中文 café" || doc.Encoding != "gbk" {
		t.Fatalf("open legacy document = %#v, %v", doc, err)
	}
	reloaded, err := doc.ReloadWithEncoding("GBK")
	if err != nil || reloaded.Text != doc.Text || reloaded.Encoding != "gbk" {
		t.Fatalf("reload with encoding = %#v, %v", reloaded, err)
	}
	converted, err := doc.WithEncoding("utf-8")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := converted.Save(converted.Text)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "中文 café" || saved.Encoding != "utf-8" {
		t.Fatalf("converted file = %q, %v, document encoding %q", data, err, saved.Encoding)
	}

	path = filepath.Join(root, "lossy.txt")
	if err := os.WriteFile(path, []byte("emoji 😀"), 0600); err != nil {
		t.Fatal(err)
	}
	lossy, err := folder.OpenEditorDocument("lossy.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := lossy.WithEncoding("windows-1252")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Save(legacy.Text); err == nil {
		t.Fatal("conversion silently replaced characters missing from windows-1252")
	}
	data, _ = os.ReadFile(path)
	if string(data) != "emoji 😀" {
		t.Fatalf("failed conversion changed file bytes: %q", data)
	}
}

func TestUTF8BOMAndPropertiesConversion(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "messages.properties")
	original := []byte("greeting=\\u4E2D\\u6587\r\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := folder.OpenEditorDocumentWithEncoding("messages.properties", false,
		EncodingOptions{Fallback: "iso-8859-1", Properties: "iso-8859-1", NativeToASCII: true})
	if err != nil || doc.Text != "greeting=中文\n" || doc.Encoding != "utf-8" || doc.LineEndings != "CRLF" {
		t.Fatalf("properties document = %#v, %v", doc, err)
	}
	updated, err := doc.Save("greeting=中文\n")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "greeting=\\u4E2D\\u6587\r\n" || updated.Text != "greeting=中文\n" {
		t.Fatalf("properties save = %q, text %q", data, updated.Text)
	}
	bomPath := filepath.Join(root, "utf8.txt")
	if err := os.WriteFile(bomPath, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	utf8Doc, err := folder.OpenEditorDocument("utf8.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	withBOM, err := utf8Doc.WithBOM(true)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := withBOM.Save(withBOM.Text)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(bomPath)
	if string(data) != "\xef\xbb\xbfhello" || !saved.HasBOM {
		t.Fatalf("BOM save = %q, HasBOM=%v", data, saved.HasBOM)
	}
	propertiesPath := filepath.Join(root, "ascii.properties")
	if err := os.WriteFile(propertiesPath, []byte("greeting=Hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	propertiesDoc, err := folder.OpenEditorDocumentWithEncoding("ascii.properties", false,
		EncodingOptions{Fallback: "utf-8", Properties: "iso-8859-1"})
	if err != nil || propertiesDoc.Encoding != "utf-8" {
		t.Fatalf("ASCII properties encoding = %q, %v", propertiesDoc.Encoding, err)
	}
	propertiesSaved, err := propertiesDoc.Save("greeting=Olá\n")
	if err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(propertiesPath)
	if string(data) != "greeting=Olá\n" || propertiesSaved.Encoding != "utf-8" {
		t.Fatalf("ASCII properties save = %q, encoding %q", data, propertiesSaved.Encoding)
	}
}

func TestEditorConfigCharsetOverridesEncodingDefaults(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "root-only"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "isolated"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".editorconfig"), []byte("root = true\n[*.txt]\ncharset = latin1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested", ".editorconfig"), []byte("[*.txt]\ncharset = utf-8\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "isolated", ".editorconfig"), []byte("root = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "root.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested", "child.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "root-only", "child.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "isolated", "child.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "utf8.txt"), []byte("café"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	rootDoc, err := folder.OpenEditorDocumentWithEncoding("root.txt", false, EncodingOptions{Fallback: "utf-8"})
	if err != nil || rootDoc.Encoding != "windows-1252" || rootDoc.Text != "hello" {
		t.Fatalf("root .editorconfig charset = %q %q, %v", rootDoc.Encoding, rootDoc.Text, err)
	}
	disabledDoc, err := folder.OpenEditorDocumentWithEncoding("root.txt", false, EncodingOptions{
		Fallback: "gbk", ApplyASCII: true, EditorConfigDisabled: true,
	})
	if err != nil || disabledDoc.Encoding != "gbk" {
		t.Fatalf("disabled EditorConfig charset = %q, %v", disabledDoc.Encoding, err)
	}
	nestedDoc, err := folder.OpenEditorDocumentWithEncoding("nested/child.txt", false, EncodingOptions{Fallback: "gbk"})
	if err != nil || nestedDoc.Encoding != "utf-8" {
		t.Fatalf("nested .editorconfig override = %q %q, %v", nestedDoc.Encoding, nestedDoc.Text, err)
	}
	rootOnlyDoc, err := folder.OpenEditorDocumentWithEncoding("root-only/child.txt", false, EncodingOptions{Fallback: "utf-8"})
	if err != nil || rootOnlyDoc.Encoding != "windows-1252" {
		t.Fatalf("unanchored root charset did not match a nested file: %q, %v", rootOnlyDoc.Encoding, err)
	}
	latinBytes := filepath.Join(root, "latin.txt")
	if err := os.WriteFile(latinBytes, []byte{0x80}, 0600); err != nil {
		t.Fatal(err)
	}
	latinDoc, err := folder.OpenEditorDocumentWithEncoding("latin.txt", false, EncodingOptions{Fallback: "utf-8"})
	if err != nil || latinDoc.Encoding != "windows-1252" || latinDoc.Text != "€" {
		t.Fatalf("EditorConfig latin1 decoding = %q %q, %v", latinDoc.Encoding, latinDoc.Text, err)
	}
	utf8Doc, err := folder.OpenEditorDocumentWithEncoding("utf8.txt", false, EncodingOptions{Fallback: "utf-8"})
	if err != nil || utf8Doc.Encoding != "utf-8" || utf8Doc.Text != "café" {
		t.Fatalf("EditorConfig changed a valid non-ASCII UTF-8 file: %q %q, %v", utf8Doc.Encoding, utf8Doc.Text, err)
	}
	isolatedDoc, err := folder.OpenEditorDocumentWithEncoding("isolated/child.txt", false, EncodingOptions{Fallback: "utf-8"})
	if err != nil || isolatedDoc.Encoding != "utf-8" {
		t.Fatalf("nested root=true did not stop ancestor charset inheritance: kind=%v encoding=%q, %v", isolatedDoc.Kind, isolatedDoc.Encoding, err)
	}
}

func TestNewEditorFileBytesUsesEncodingDefaultsAndEditorConfig(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".editorconfig"), []byte("root = true\n[*.txt]\ncharset = utf-8-bom\n[*.u16]\ncharset = utf-16le\n[*.latin]\ncharset = latin1\n[*.bad]\ncharset = ebcdic\n"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		path    string
		options EncodingOptions
		bom     bool
		want    []byte
	}{
		{"file.txt", EncodingOptions{Fallback: "utf-8"}, false, []byte("\xef\xbb\xbf")},
		{"file.u16", EncodingOptions{Fallback: "utf-8"}, false, []byte{0xff, 0xfe}},
		{"file.latin", EncodingOptions{Fallback: "gbk"}, true, nil},
		{"file.bad", EncodingOptions{Fallback: "utf-8"}, false, nil},
		{"default.txt", EncodingOptions{Fallback: "utf-8", EditorConfigDisabled: true}, true, []byte("\xef\xbb\xbf")},
		{"legacy.bin", EncodingOptions{Fallback: "gbk"}, true, nil},
	}
	for _, test := range tests {
		got, err := folder.NewEditorFileBytes(test.path, test.options, test.bom)
		if err != nil || !bytes.Equal(got, test.want) {
			t.Errorf("NewEditorFileBytes(%q, %+v, %v) = %x, %v, want %x", test.path, test.options, test.bom, got, err, test.want)
		}
	}
}

func TestEditorFileBytesPreservesConfiguredEncodingAndBOM(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".editorconfig"), []byte("root = true\n[*.txt]\ncharset = utf-8-bom\n"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := folder.EditorFileBytes("nested/note.txt", "hello\n", EncodingOptions{Fallback: "utf-8"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("\xef\xbb\xbfhello\n"); !bytes.Equal(got, want) {
		t.Fatalf("EditorFileBytes = %x, want %x", got, want)
	}
	got, err = folder.EditorFileBytes("nested/note.go", "package main\n", EncodingOptions{Fallback: "utf-8"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("\xef\xbb\xbfpackage main\n"); !bytes.Equal(got, want) {
		t.Fatalf("EditorFileBytes default BOM = %x, want %x", got, want)
	}
}

func encodeUTF16(text string, littleEndian bool) []byte {
	units := utf16.Encode([]rune(text))
	data := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		if littleEndian {
			data = append(data, byte(unit), byte(unit>>8))
		} else {
			data = append(data, byte(unit>>8), byte(unit))
		}
	}
	return data
}
