package workbench

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

type editorFontFamily struct {
	name  string
	fixed bool
}

func editorFontFolders(goos, home, windir, localAppData, xdgDataHome string) []string {
	var folders []string
	switch goos {
	case "darwin":
		folders = []string{"/System/Library/Fonts", "/Library/Fonts"}
		if home != "" {
			folders = append(folders, filepath.Join(home, "Library", "Fonts"))
		}
	case "windows":
		if windir != "" {
			folders = append(folders, filepath.Join(windir, "Fonts"))
		}
		if localAppData != "" {
			folders = append(folders, filepath.Join(localAppData, "Microsoft", "Windows", "Fonts"))
		}
	default:
		folders = []string{"/usr/share/fonts", "/usr/local/share/fonts"}
		if xdgDataHome != "" {
			folders = append(folders, filepath.Join(xdgDataHome, "fonts"))
		}
		if home != "" {
			folders = append(folders, filepath.Join(home, ".local", "share", "fonts"), filepath.Join(home, ".fonts"))
		}
	}
	return folders
}

func installedEditorFonts() []editorFontFamily {
	return installedEditorFontsWith(core.SystemFonts)
}

func installedEditorFontsWith(systemFonts func() []core.SystemFontFamily) []editorFontFamily {
	families := map[string]editorFontFamily{
		strings.ToLower(uiFont):   {name: uiFont},
		strings.ToLower(codeFont): {name: codeFont, fixed: true},
	}
	var native []core.SystemFontFamily
	if systemFonts != nil {
		native = systemFonts()
	}
	if len(native) > 0 {
		for _, f := range native {
			name := strings.TrimSpace(f.Name)
			key := strings.ToLower(name)
			if key == "" || strings.HasPrefix(key, ".") {
				continue
			}
			if existing, found := families[key]; found {
				if f.Monospace && !existing.fixed {
					existing.fixed = true
					families[key] = existing
				}
				continue
			}
			families[key] = editorFontFamily{name: name, fixed: f.Monospace}
		}
	} else {
		home, _ := os.UserHomeDir()
		folders := editorFontFolders(runtime.GOOS, home, os.Getenv("WINDIR"), os.Getenv("LOCALAPPDATA"), os.Getenv("XDG_DATA_HOME"))
		for _, folder := range folders {
			_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return nil
				}
				switch strings.ToLower(filepath.Ext(path)) {
				case ".ttf", ".otf", ".ttc", ".otc":
					readEditorFontFamilies(path, families)
				}
				return nil
			})
		}
	}
	out := make([]editorFontFamily, 0, len(families))
	for _, family := range families {
		out = append(out, family)
	}
	slices.SortFunc(out, func(a, b editorFontFamily) int {
		return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	return out
}

func readEditorFontFamilies(path string, families map[string]editorFontFamily) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	collection, err := sfnt.ParseCollectionReaderAt(f)
	if err != nil {
		return
	}
	for i := range collection.NumFonts() {
		face, err := collection.Font(i)
		if err != nil {
			continue
		}
		name, err := face.Name(nil, sfnt.NameIDTypographicFamily)
		if err != nil {
			name, _ = face.Name(nil, sfnt.NameIDFamily)
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if _, found := families[key]; key == "" || strings.HasPrefix(key, ".") || found {
			continue
		}
		families[key] = editorFontFamily{name: name, fixed: isFixedPitchFont(face)}
	}
}

func isFixedPitchFont(face *sfnt.Font) bool {
	var size fixed.Int26_6
	for _, r := range "iWm0 " {
		glyph, err := face.GlyphIndex(nil, r)
		if err != nil || glyph == 0 {
			return false
		}
		width, err := face.GlyphAdvance(nil, glyph, fixed.I(64), font.HintingNone)
		if err != nil || width == 0 || size != 0 && width != size {
			return false
		}
		size = width
	}
	return true
}
