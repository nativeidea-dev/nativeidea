package icons

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestReleaseIconAssets(t *testing.T) {
	err := fs.WalkDir(assets, "assets", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		if _, err = core.ParseSVG(data); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if w, h := ToolProject.SVG(false, 20).Size(); w != 20 || h != 20 {
		t.Fatalf("Project stripe asset dimensions = %v × %v", w, h)
	}
	for _, dark := range []bool{false, true} {
		mark := WelcomeMark.SVG(dark, 40)
		if mark == nil {
			t.Fatalf("WelcomeMark dark=%t resolved to nil", dark)
		}
		if w, h := mark.Size(); w != 40 || h != 40 {
			t.Fatalf("WelcomeMark dark=%t dimensions = %v × %v, want 40 × 40", dark, w, h)
		}
		if data := svgSource(variant{WelcomeMark, dark, true}); bytes.Contains(data, []byte("currentColor")) {
			t.Fatalf("WelcomeMark dark=%t was flattened to monochrome currentColor", dark)
		}
	}
	if data := svgSource(variant{ToolProject, true, true}); !bytes.Contains(data, []byte("currentColor")) {
		t.Fatal("monochrome stripe icon lost its inherited tint")
	}
	for _, dark := range []bool{false, true} {
		svg := CherryPick.SVG(dark, 16)
		if svg == nil {
			t.Fatalf("CherryPick dark=%t resolved to nil", dark)
		}
		if w, h := svg.Size(); w != 16 || h != 16 {
			t.Fatalf("CherryPick dark=%t dimensions = %v × %v, want 16 × 16", dark, w, h)
		}
		if data := svgSource(variant{CherryPick, dark, false}); !bytes.Contains(data, []byte("currentColor")) {
			t.Fatalf("CherryPick dark=%t should resolve to monochrome currentColor", dark)
		}
	}
	for _, name := range []Name{Folder, Library, SourceRoot} {
		for _, dark := range []bool{false, true} {
			suffix := ""
			if dark {
				suffix = "_dark"
			}
			want, err := assets.ReadFile("assets/" + string(name) + suffix + ".svg")
			if err != nil {
				t.Fatalf("read %s%s icon variant: %v", name, suffix, err)
			}
			if got := svgSource(variant{name, dark, false}); !bytes.Equal(got, want) {
				t.Errorf("%s dark=%t does not resolve to its release asset", name, dark)
			}
		}
	}
	for path, want := range map[string]string{
		"main.go": "go", "go.mod": "goMod", "go.work": "goWork",
		"README.md": "markdown", "docker-compose.yml": "docker", "example.gradle.kts": "kotlinGradleScript",
		"diagram.svg": "image", "dashboard.graphql": "graphql", "unknown.binary-extension": "unknown",
	} {
		if icon := File(path); !strings.HasSuffix(string(icon), "/"+want) || icon.SVG(true, 16) == nil {
			t.Errorf("%s resolved to %s, want %s", path, icon, want)
		}
	}
}

func TestSpringBootIdeaIconsDarkAndLight(t *testing.T) {
	for _, tc := range []struct {
		name          Name
		lightMustHave []string
		darkMustHave  []string
	}{
		{
			name:          SpringBoot,
			lightMustHave: []string{"#208A3C", "#4E5157", "#EBECF0"},
			darkMustHave:  []string{"#57965C", "#CED0D6", "#43454A"},
		},
		{
			name:          SpringBootApplication,
			lightMustHave: []string{"#3574F0", "#208A3C", "#4E5157", "#EBECF0"},
			darkMustHave:  []string{"#548AF7", "#57965C", "#CED0D6", "#43454A"},
		},
	} {
		lightRaw := svgSource(variant{tc.name, false, false})
		darkRaw := svgSource(variant{tc.name, true, false})
		if bytes.Equal(lightRaw, darkRaw) {
			t.Errorf("%s light and dark SVGs must be distinct theme-aware variants", tc.name)
		}
		for _, dark := range []bool{false, true} {
			svg := tc.name.SVG(dark, 16)
			if svg == nil {
				t.Fatalf("%s dark=%t parsed to nil", tc.name, dark)
			}
			if w, h := svg.Size(); w != 16 || h != 16 {
				t.Errorf("%s dark=%t size = %v×%v, want 16×16", tc.name, dark, w, h)
			}
		}
		if bytes.Contains(lightRaw, []byte("currentColor")) || bytes.Contains(darkRaw, []byte("currentColor")) {
			t.Errorf("%s must not flatten to monochrome currentColor", tc.name)
		}
		for _, token := range tc.lightMustHave {
			if !bytes.Contains(lightRaw, []byte(token)) {
				t.Errorf("%s light SVG missing expected color %s", tc.name, token)
			}
		}
		for _, token := range tc.darkMustHave {
			if !bytes.Contains(darkRaw, []byte(token)) {
				t.Errorf("%s dark SVG missing expected color %s", tc.name, token)
			}
		}
	}
	if SpringBoot == SpringBootApplication {
		t.Fatal("SpringBoot and SpringBootApplication must be distinct icon assets")
	}
}

func TestClassicJavaBrandIconDarkAndLight(t *testing.T) {
	if JavaBrand == Java {
		t.Fatal("JavaBrand and Java file-type icon must remain distinct assets")
	}
	if got := File("Main.java"); got != Java {
		t.Fatalf("File(\"Main.java\") = %q, want %q (must keep .java file icon untouched)", got, Java)
	}
	if keys := overrideNames[JavaBrand]; len(keys) != 1 || keys[0] != "project-java" {
		t.Fatalf("overrideNames[JavaBrand] = %v, want [project-java]", keys)
	}

	lightRaw := svgSource(variant{JavaBrand, false, false})
	darkRaw := svgSource(variant{JavaBrand, true, false})
	if bytes.Equal(lightRaw, darkRaw) {
		t.Fatal("JavaBrand light and dark SVGs must be distinct theme-aware variants")
	}
	for _, tc := range []struct {
		name     string
		dark     bool
		raw      []byte
		mustHave []string
	}{
		{"light", false, lightRaw, []string{"#E3322A", "#1B6AC2"}},
		{"dark", true, darkRaw, []string{"#F65442", "#56A3FF"}},
	} {
		if len(tc.raw) == 0 {
			t.Fatalf("JavaBrand %s SVG source is empty", tc.name)
		}
		if bytes.Contains(tc.raw, []byte("currentColor")) {
			t.Fatalf("JavaBrand %s SVG must not flatten to monochrome currentColor", tc.name)
		}
		for _, tok := range tc.mustHave {
			if !bytes.Contains(tc.raw, []byte(tok)) {
				t.Errorf("JavaBrand %s SVG missing expected color %s", tc.name, tok)
			}
		}
		svg := JavaBrand.SVG(tc.dark, 16)
		if svg == nil {
			t.Fatalf("JavaBrand %s SVG parsed to nil", tc.name)
		}
		if w, h := svg.Size(); w != 16 || h != 16 {
			t.Errorf("JavaBrand %s SVG size = %v×%v, want 16×16", tc.name, w, h)
		}
		img, err := core.RasterizeSVG(svg, 32, 32, 0)
		if err != nil {
			t.Fatalf("RasterizeSVG JavaBrand %s: %v", tc.name, err)
		}
		// Corners must remain transparent (no solid background box).
		for _, pt := range [][2]int{{0, 0}, {31, 0}, {0, 31}, {31, 31}} {
			if _, _, _, a := img.At(pt[0], pt[1]).RGBA(); a != 0 {
				t.Errorf("JavaBrand %s corner (%d,%d) alpha = %d, want 0", tc.name, pt[0], pt[1], a>>8)
			}
		}
		var redPixels, bluePixels int
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, a := img.At(x, y).RGBA()
				if a>>8 < 128 {
					continue
				}
				if r > bl*2 && r > g {
					redPixels++
				} else if bl > r*2 {
					bluePixels++
				}
			}
		}
		if redPixels == 0 || bluePixels == 0 {
			t.Errorf("JavaBrand %s rasterized redPixels=%d bluePixels=%d, want both red steam and blue cup pixels",
				tc.name, redPixels, bluePixels)
		}
	}
}

func TestRightToolbar20x20IconAssets(t *testing.T) {
	colored := []struct {
		name          Name
		lightMustHave []string
		darkMustHave  []string
	}{
		{
			name:          Run,
			lightMustHave: []string{"#208A3C", "#F2FCF3"},
			darkMustHave:  []string{"#57965C", "#253627"},
		},
		{
			name:          Debug,
			lightMustHave: []string{"#208A3C", "#F2FCF3"},
			darkMustHave:  []string{"#57965C", "#253627"},
		},
	}
	for _, tc := range colored {
		for _, sz := range []core.Points{16, 20} {
			for _, dark := range []bool{false, true} {
				svg := tc.name.SVG(dark, sz)
				if svg == nil {
					t.Fatalf("%s dark=%t size=%v resolved to nil", tc.name, dark, sz)
				}
				if w, h := svg.Size(); w != sz || h != sz {
					t.Errorf("%s dark=%t size=%v native SVG dimensions = %v×%v, want %v×%v", tc.name, dark, sz, w, h, sz, sz)
				}
				raw := svgSource(variant{tc.name, dark, sz >= 18})
				if bytes.Contains(raw, []byte("currentColor")) {
					t.Errorf("%s dark=%t size=%v must not flatten to monochrome currentColor", tc.name, dark, sz)
				}
				tokens := tc.lightMustHave
				if dark {
					tokens = tc.darkMustHave
				}
				for _, tok := range tokens {
					if !bytes.Contains(raw, []byte(tok)) {
						t.Errorf("%s dark=%t size=%v missing expected color %s", tc.name, dark, sz, tok)
					}
				}
			}
		}
	}

	for _, name := range []Name{MoreVertical, Search, Settings} {
		for _, sz := range []core.Points{16, 20} {
			for _, dark := range []bool{false, true} {
				svg := name.SVG(dark, sz)
				if svg == nil {
					t.Fatalf("%s dark=%t size=%v resolved to nil", name, dark, sz)
				}
				if w, h := svg.Size(); w != sz || h != sz {
					t.Errorf("%s dark=%t size=%v native SVG dimensions = %v×%v, want %v×%v", name, dark, sz, w, h, sz, sz)
				}
				raw := svgSource(variant{name, dark, sz >= 18})
				if !bytes.Contains(raw, []byte("currentColor")) {
					t.Errorf("%s dark=%t size=%v lost its monochrome currentColor tint", name, dark, sz)
				}
			}
		}
	}
}

func TestAppIconAssetsZeroWhiteBorder(t *testing.T) {
	assetsDir := filepath.Join("..", "..", "assets")

	svgPath := filepath.Join(assetsDir, "Icon.svg")
	svgData, err := os.ReadFile(svgPath)
	if err != nil {
		t.Fatalf("read %s: %v", svgPath, err)
	}
	parsedSVG, err := core.ParseSVG(svgData)
	if err != nil {
		t.Fatalf("parse %s: %v", svgPath, err)
	}
	if w, h := parsedSVG.Size(); w != 1024 || h != 1024 {
		t.Fatalf("Icon.svg dimensions = %v × %v, want 1024 × 1024", w, h)
	}
	if bytes.Contains(svgData, []byte("currentColor")) {
		t.Fatal("Icon.svg should not rely on currentColor")
	}

	pngPath := filepath.Join(assetsDir, "Icon.png")
	f, err := os.Open(pngPath)
	if err != nil {
		t.Fatalf("open %s: %v", pngPath, err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode %s: %v", pngPath, err)
	}
	b := img.Bounds()
	if b.Dx() != 1024 || b.Dy() != 1024 {
		t.Fatalf("Icon.png dimensions = %dx%d, want 1024x1024", b.Dx(), b.Dy())
	}

	// Verify fully transparent corners and Apple macOS 824x824 squircle bounds centered at (100,100).
	for _, pt := range [][2]int{{0, 0}, {1023, 0}, {0, 1023}, {1023, 1023}, {50, 50}, {974, 50}, {50, 974}, {974, 974}} {
		if _, _, _, a := img.At(pt[0], pt[1]).RGBA(); a != 0 {
			t.Fatalf("Icon.png corner (%d,%d) alpha = %d, want 0 (transparent)", pt[0], pt[1], a>>8)
		}
	}

	minX, minY, maxX, maxY := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			a8 := a >> 8
			if a8 == 0 {
				continue
			}
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x > maxX {
				maxX = x
			}
			if y > maxY {
				maxY = y
			}
			// Any anti-aliased edge pixel or pixel adjacent to transparency must stay dark
			// so the macOS Dock never shows a white border or light fringe.
			isEdge := a8 < 255
			if !isEdge && x > b.Min.X && x+1 < b.Max.X && y > b.Min.Y && y+1 < b.Max.Y {
				_, _, _, aL := img.At(x-1, y).RGBA()
				_, _, _, aR := img.At(x+1, y).RGBA()
				_, _, _, aT := img.At(x, y-1).RGBA()
				_, _, _, aB := img.At(x, y+1).RGBA()
				isEdge = aL == 0 || aR == 0 || aT == 0 || aB == 0
			}
			if isEdge {
				// RGBA() returns premultiplied 16-bit values; shifting >> 8 gives premultiplied 8-bit contribution.
				maxChannel := max(r>>8, max(g>>8, bl>>8))
				if maxChannel > 96 {
					t.Fatalf("bright perimeter pixel at (%d,%d): premul RGB=(%d,%d,%d) A=%d (risks white fringe on dark Dock)",
						x, y, r>>8, g>>8, bl>>8, a8)
				}
			}
		}
	}
	if minX != 100 || minY != 100 || maxX != 923 || maxY != 923 {
		t.Fatalf("Icon.png non-transparent bbox = (%d,%d)-(%d,%d), want (100,100)-(923,923) (824x824 macOS squircle)",
			minX, minY, maxX, maxY)
	}

	icnsPath := filepath.Join(assetsDir, "Icon.icns")
	icnsData, err := os.ReadFile(icnsPath)
	if err != nil {
		t.Fatalf("read %s: %v", icnsPath, err)
	}
	if len(icnsData) < 8 || string(icnsData[:4]) != "icns" || int(binary.BigEndian.Uint32(icnsData[4:8])) != len(icnsData) {
		t.Fatalf("Icon.icns has invalid header or length (%d bytes)", len(icnsData))
	}
}

func TestBreakpointMethodAndFieldIcons(t *testing.T) {
	names := []Name{
		BreakpointDisabled,
		BreakpointMethod,
		BreakpointMethodValid,
		BreakpointMethodDisabled,
		BreakpointField,
		BreakpointFieldValid,
		BreakpointFieldDisabled,
	}
	for _, name := range names {
		for _, dark := range []bool{false, true} {
			svg := name.SVG(dark, 14)
			if svg == nil {
				t.Fatalf("%s dark=%t resolved to nil", name, dark)
			}
			if w, h := svg.Size(); w != 14 || h != 14 {
				t.Errorf("%s dark=%t size = %v×%v, want 14×14", name, dark, w, h)
			}
			raw := svgSource(variant{name, dark, false})
			if len(raw) == 0 {
				t.Errorf("%s dark=%t returned empty SVG source", name, dark)
			}
			if bytes.Contains(raw, []byte("currentColor")) {
				t.Errorf("%s dark=%t should keep breakpoint colors instead of monochrome currentColor", name, dark)
			}
		}
	}
}

func TestEndpointsIdeaExpUIIconsDarkAndLight(t *testing.T) {
	// 1. Monochrome ExpUI icons must preserve currentColor tinting and exact native dimensions.
	for _, tc := range []struct {
		name  Name
		sizes []core.Points
	}{
		{ToolEndpoints, []core.Points{16, 20}},
		{GroupBy, []core.Points{16}},
		{EndpointDoc, []core.Points{16}},
		{EndpointExamples, []core.Points{16}},
	} {
		for _, sz := range tc.sizes {
			for _, dark := range []bool{false, true} {
				svg := tc.name.SVG(dark, sz)
				if svg == nil {
					t.Fatalf("%s dark=%t size=%v resolved to nil", tc.name, dark, sz)
				}
				if w, h := svg.Size(); w != sz || h != sz {
					t.Errorf("%s dark=%t size=%v native dimensions = %v×%v, want %v×%v", tc.name, dark, sz, w, h, sz, sz)
				}
				raw := svgSource(variant{tc.name, dark, sz >= 18})
				if !bytes.Contains(raw, []byte("currentColor")) {
					t.Errorf("%s dark=%t size=%v lost monochrome currentColor tinting", tc.name, dark, sz)
				}
			}
		}
	}

	// 2. Colored ExpUI protocol, direction, and gutter icons must have distinct light & dark palettes
	// and never flatten to monochrome currentColor.
	colored := []struct {
		name          Name
		size          core.Points
		lightMustHave []string
		darkMustHave  []string
	}{
		{EndpointServer, 16, []string{"#208A3C", "#E9F5E6", "#6C707E"}, []string{"#57965C", "#253627", "#CED0D6"}},
		{EndpointClient, 16, []string{"#3574F0", "#E7EFFD", "#6C707E"}, []string{"#548AF7", "#25324D", "#CED0D6"}},
		{EndpointWebSocket, 16, []string{"#834DF0", "#F5EDFF"}, []string{"#A571E6", "#372B47"}},
		{EndpointGRPC, 16, []string{"#0E8A8A", "#E6F7F7"}, []string{"#36A8A8", "#1E3A3A"}},
		{EndpointOpenAPI, 16, []string{"#208A3C", "#E9F5E6"}, []string{"#57965C", "#253627"}},
		{GutterEndpoint, 14, []string{"#3574F0", "#208A3C", "#E7EFFD"}, []string{"#548AF7", "#57965C", "#25324D"}},
		{GutterEndpointClient, 14, []string{"#3574F0", "#E7EFFD", "#6C707E"}, []string{"#548AF7", "#25324D", "#CED0D6"}},
	}
	for _, tc := range colored {
		lightRaw := svgSource(variant{tc.name, false, false})
		darkRaw := svgSource(variant{tc.name, true, false})
		if bytes.Equal(lightRaw, darkRaw) {
			t.Errorf("%s light and dark SVGs must be distinct theme-aware variants", tc.name)
		}
		for _, dark := range []bool{false, true} {
			svg := tc.name.SVG(dark, tc.size)
			if svg == nil {
				t.Fatalf("%s dark=%t parsed to nil", tc.name, dark)
			}
			if w, h := svg.Size(); w != tc.size || h != tc.size {
				t.Errorf("%s dark=%t size = %v×%v, want %v×%v", tc.name, dark, w, h, tc.size, tc.size)
			}
			raw := lightRaw
			tokens := tc.lightMustHave
			if dark {
				raw = darkRaw
				tokens = tc.darkMustHave
			}
			if bytes.Contains(raw, []byte("currentColor")) {
				t.Errorf("%s dark=%t must not flatten to monochrome currentColor", tc.name, dark)
			}
			for _, tok := range tokens {
				if !bytes.Contains(raw, []byte(tok)) {
					t.Errorf("%s dark=%t missing expected ExpUI color %s", tc.name, dark, tok)
				}
			}
		}
	}

	// 3. Reused ExpUI file type icons must parse cleanly.
	for _, reused := range []Name{HTTPClient, GraphQLFile, ProtoFile} {
		for _, dark := range []bool{false, true} {
			if svg := reused.SVG(dark, 16); svg == nil {
				t.Fatalf("reused icon %s dark=%t resolved to nil", reused, dark)
			}
		}
	}

	// 4. OpenAPI / Swagger file names resolve to EndpointOpenAPI.
	for _, path := range []string{
		"openapi.yaml", "openapi.yml", "openapi.json",
		"swagger.yaml", "swagger.yml", "swagger.json",
		"api/openapi-v3.yaml", "specs/swagger.v2.json",
	} {
		if got := File(path); got != EndpointOpenAPI {
			t.Errorf("File(%q) = %q, want %q", path, got, EndpointOpenAPI)
		}
	}
}

func TestServicesIdeaExpUIIconsDarkAndLight(t *testing.T) {
	if SpringBean == SpringBoot {
		t.Fatal("SpringBean must be a distinct asset from SpringBoot")
	}

	// Colored ExpUI icons must preserve distinct light and dark palettes.
	colored := []struct {
		name          Name
		lightMustHave []string
		darkMustHave  []string
	}{
		{SpringBean, []string{"#208A3C", "#E9F5E6"}, []string{"#57965C", "#253627"}},
		{ServiceHealth, []string{"#C76B30"}, []string{"#E0864F"}},
		{ServiceMappings, []string{"#208A3C", "#E9F5E6"}, []string{"#57965C", "#253627"}},
		{ServiceEnvironment, []string{"#C76B30"}, []string{"#E0864F"}},
		{ServicePerformance, []string{"#3574F0", "#208A3C", "#6C707E"}, []string{"#548AF7", "#57965C", "#CED0D6"}},
		{ServiceRerun, []string{"#208A3C", "#F2FCF3"}, []string{"#57965C", "#253627"}},
		{RerunDebug, []string{"#208A3C", "#F2FCF3"}, []string{"#57965C", "#253627"}},
		{GracefulExit, []string{"#DB3B4B"}, []string{"#DB5C5C"}},
	}
	for _, tc := range colored {
		lightRaw := svgSource(variant{tc.name, false, false})
		darkRaw := svgSource(variant{tc.name, true, false})
		if bytes.Equal(lightRaw, darkRaw) {
			t.Errorf("%s light and dark SVGs must be distinct theme-aware variants", tc.name)
		}
		for _, dark := range []bool{false, true} {
			svg := tc.name.SVG(dark, 16)
			if svg == nil {
				t.Fatalf("%s dark=%t parsed to nil", tc.name, dark)
			}
			if w, h := svg.Size(); w != 16 || h != 16 {
				t.Errorf("%s dark=%t size = %v×%v, want 16×16", tc.name, dark, w, h)
			}
			raw := lightRaw
			tokens := tc.lightMustHave
			if dark {
				raw = darkRaw
				tokens = tc.darkMustHave
			}
			if bytes.Contains(raw, []byte("currentColor")) {
				t.Errorf("%s dark=%t must not flatten to monochrome currentColor", tc.name, dark)
			}
			for _, tok := range tokens {
				if !bytes.Contains(raw, []byte(tok)) {
					t.Errorf("%s dark=%t missing expected ExpUI color %s", tc.name, dark, tok)
				}
			}
		}
	}

	// Monochrome ServiceDashboard, ServiceNewTab, ServiceProfiler, Print, and ChevronLeft must auto-adapt via currentColor and parse at 16x16.
	for _, mono := range []Name{ServiceDashboard, ServiceNewTab, ServiceProfiler, Print, ChevronLeft} {
		for _, dark := range []bool{false, true} {
			raw := svgSource(variant{mono, dark, false})
			if !bytes.Contains(raw, []byte("currentColor")) {
				t.Errorf("%s dark=%t should resolve to monochrome currentColor", mono, dark)
			}
			svg := mono.SVG(dark, 16)
			if svg == nil {
				t.Fatalf("%s dark=%t parsed to nil", mono, dark)
			}
			if w, h := svg.Size(); w != 16 || h != 16 {
				t.Errorf("%s dark=%t size = %v×%v, want 16×16", mono, dark, w, h)
			}
		}
	}

	// Exposed built-in Docker, HTTP, and Tomcat icons must parse cleanly at 16x16 in both themes.
	for _, builtin := range []Name{Docker, HTTP, HTTPClient, Tomcat} {
		for _, dark := range []bool{false, true} {
			svg := builtin.SVG(dark, 16)
			if svg == nil {
				t.Fatalf("built-in service icon %s dark=%t resolved to nil", builtin, dark)
			}
			if w, h := svg.Size(); w != 16 || h != 16 {
				t.Errorf("built-in service icon %s dark=%t size = %v×%v, want 16×16", builtin, dark, w, h)
			}
		}
	}
}

func TestToolDatabaseMonochromeExpUIIconDarkAndLight(t *testing.T) {
	if ToolDatabase != "expui/toolwindows/database" {
		t.Fatalf("ToolDatabase = %q, want expui/toolwindows/database", ToolDatabase)
	}
	if keys := overrideNames[ToolDatabase]; len(keys) != 1 || keys[0] != "toolwindow-database" {
		t.Fatalf("overrideNames[ToolDatabase] = %v, want [toolwindow-database]", keys)
	}

	for _, sz := range []core.Points{16, 20} {
		for _, dark := range []bool{false, true} {
			raw := svgSource(variant{ToolDatabase, dark, sz >= 18})
			if !bytes.Contains(raw, []byte("currentColor")) {
				t.Fatalf("ToolDatabase dark=%t size=%v lost monochrome currentColor tinting", dark, sz)
			}
			if sz >= 18 && !bytes.Contains(raw, []byte(`stroke-width="1.5"`)) {
				t.Fatalf("ToolDatabase dark=%t size=%v expected stroke-width=\"1.5\" matching adjacent ExpUI 20x20 icons, got: %s", dark, sz, string(raw))
			}
			if colorPattern.Match(raw) {
				t.Fatalf("ToolDatabase dark=%t size=%v retained hardcoded hex color in resolved SVG: %s", dark, sz, string(raw))
			}
			svg := ToolDatabase.SVG(dark, sz)
			if svg == nil {
				t.Fatalf("ToolDatabase dark=%t size=%v resolved to nil", dark, sz)
			}
			if w, h := svg.Size(); w != sz || h != sz {
				t.Errorf("ToolDatabase dark=%t size=%v native dimensions = %v×%v, want %v×%v", dark, sz, w, h, sz, sz)
			}

			tint := core.RGB(0x6C707E)
			if dark {
				tint = core.RGB(0xCED0D6)
			}
			img, err := core.RasterizeSVG(svg, int(sz)*2, int(sz)*2, tint)
			if err != nil {
				t.Fatalf("RasterizeSVG ToolDatabase dark=%t size=%v: %v", dark, sz, err)
			}
			b := img.Bounds()
			for _, pt := range [][2]int{{0, 0}, {b.Max.X - 1, 0}, {0, b.Max.Y - 1}, {b.Max.X - 1, b.Max.Y - 1}} {
				if _, _, _, a := img.At(pt[0], pt[1]).RGBA(); a != 0 {
					t.Errorf("ToolDatabase dark=%t size=%v corner (%d,%d) alpha=%d, want 0", dark, sz, pt[0], pt[1], a>>8)
				}
			}
			drawn := 0
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					r, g, bl, a := img.At(x, y).RGBA()
					if a>>8 < 64 {
						continue
					}
					drawn++
					// Unpremultiply to check that rendered stroke stays neutral gray (not blue/colored).
					r8, g8, b8 := int(r*255/a), int(g*255/a), int(bl*255/a)
					spread := max(r8, max(g8, b8)) - min(r8, min(g8, b8))
					if spread > 24 {
						t.Fatalf("ToolDatabase dark=%t size=%v pixel (%d,%d) rgb=(%d,%d,%d) is colored (spread=%d)", dark, sz, x, y, r8, g8, b8, spread)
					}
				}
			}
			if drawn == 0 {
				t.Fatalf("ToolDatabase dark=%t size=%v rasterized with zero visible pixels", dark, sz)
			}
		}
	}
}

func TestSanitizeMonochromeSVG(t *testing.T) {
	colored := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">` +
		`<defs><linearGradient id="g"><stop offset="0" stop-color="#2563EB"/><stop offset="1" stop-color="#1D4ED8"/></linearGradient></defs>` +
		`<ellipse cx="8" cy="3.5" rx="5.5" ry="2" fill="#3B82F6"/>` +
		`<path d="M2.5 3.5 L2.5 12.5 C2.5 13.6 5 14.5 8 14.5 C11 14.5 13.5 13.6 13.5 12.5 L13.5 3.5" fill="none" stroke="#3B82F6" stroke-width="1.4"/>` +
		`<rect x="6" y="7" width="4" height="3" fill="url(#g)" stroke="transparent"/>` +
		`</svg>`

	out, err := SanitizeMonochromeSVG([]byte(colored))
	if err != nil {
		t.Fatalf("SanitizeMonochromeSVG failed: %v", err)
	}
	if colorPattern.MatchString(out) {
		t.Fatalf("SanitizeMonochromeSVG left hex color in output: %s", out)
	}
	if strings.Contains(out, "url(#g)") {
		t.Fatalf("SanitizeMonochromeSVG left gradient fill reference in output: %s", out)
	}
	if !strings.Contains(out, `fill="none"`) {
		t.Fatalf("SanitizeMonochromeSVG dropped fill=\"none\": %s", out)
	}
	if strings.Contains(out, `stroke="transparent"`) || !strings.Contains(out, `stroke="none"`) {
		t.Fatalf("SanitizeMonochromeSVG expected transparent stroke normalized to lowercase none: %s", out)
	}
	if !strings.Contains(out, `stroke="currentColor"`) || !strings.Contains(out, `fill="currentColor"`) {
		t.Fatalf("SanitizeMonochromeSVG missing currentColor paints: %s", out)
	}

	svg, ok, err := ParseMonochromeSanitizedSVG([]byte(colored))
	if err != nil {
		t.Fatalf("ParseMonochromeSanitizedSVG failed: %v", err)
	}
	if !ok || svg == nil {
		t.Fatalf("ParseMonochromeSanitizedSVG unexpectedly skipped valid non-blob icon (ok=%v, svg=%v)", ok, svg)
	}
	img, err := core.RasterizeSVG(svg, 32, 32, core.RGB(0xB0B0B0))
	if err != nil {
		t.Fatalf("RasterizeSVG monochrome parsed SVG: %v", err)
	}
	b := img.Bounds()
	drawn := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a>>8 < 64 {
				continue
			}
			drawn++
			r8, g8, b8 := int(r*255/a), int(g*255/a), int(bl*255/a)
			if max(r8, max(g8, b8))-min(r8, min(g8, b8)) > 4 {
				t.Fatalf("monochrome SVG pixel (%d,%d) retained color rgb=(%d,%d,%d)", x, y, r8, g8, b8)
			}
		}
	}
	if drawn == 0 {
		t.Fatal("ParseMonochromeSanitizedSVG rasterized zero pixels")
	}

	// Implicit fill, empty root fill, and root fill="inherit" all resolve to fill="currentColor".
	for _, tc := range []struct {
		name string
		src  string
	}{
		{"missingRootFill", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="2" y="2" width="12" height="12"/></svg>`},
		{"emptyRootFill", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill=""><rect x="2" y="2" width="12" height="12"/></svg>`},
		{"inheritRootFill", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="INHERIT"><rect x="2" y="2" width="12" height="12"/></svg>`},
	} {
		normalized, err := SanitizeMonochromeSVG([]byte(tc.src))
		if err != nil {
			t.Fatalf("SanitizeMonochromeSVG %s: %v", tc.name, err)
		}
		if !strings.Contains(normalized, `<svg viewBox="0 0 16 16" fill="currentColor"`) {
			t.Fatalf("%s: expected root fill=\"currentColor\", got %s", tc.name, normalized)
		}
	}

	// Child fill="inherit"/stroke="INHERIT" pass through as lowercase "inherit",
	// while case-insensitive NONE, transparent, and zero-alpha paints normalize to "none".
	transparentAndInherit := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="NONE">` +
		`<g fill="#3B82F6" stroke="#2563EB">` +
		`<path d="M2 2H14" fill="inherit" stroke="INHERIT"/>` +
		`<path d="M2 4H14" fill="NONE" stroke="Transparent"/>` +
		`<path d="M2 6H14" fill="#0000" stroke="#00000000"/>` +
		`<path d="M2 8H14" fill="rgba(255, 0, 0, 0)" stroke="hsla(210, 100%, 50%, 0.0)"/>` +
		`<path d="M2 10H14" fill="rgb(10 20 30 / 0%)" stroke="hsl(120 50% 50% / 0)"/>` +
		`</g></svg>`
	normTI, err := SanitizeMonochromeSVG([]byte(transparentAndInherit))
	if err != nil {
		t.Fatalf("SanitizeMonochromeSVG transparentAndInherit: %v", err)
	}
	if !strings.Contains(normTI, `fill="inherit" stroke="inherit"`) {
		t.Fatalf("expected child fill/stroke inherit passthrough, got %s", normTI)
	}
	for _, forbidden := range []string{"NONE", "Transparent", "transparent", "#0000", "rgba(", "hsla(", "rgb(", "hsl("} {
		if strings.Contains(normTI, forbidden) {
			t.Fatalf("expected %q to normalize to lowercase none, got %s", forbidden, normTI)
		}
	}
	if strings.Count(normTI, `fill="none"`) < 5 || strings.Count(normTI, `stroke="none"`) < 4 {
		t.Fatalf("expected all zero-alpha/none/transparent paints normalized to lowercase none, got %s", normTI)
	}

	// Solid-backdrop cards and overlapping multi-layer opaque colliding-color SVGs
	// must be skipped (ok=false, err=nil) so callers fall back to named ExpUI icons
	// rather than rendering a solid monochrome block.
	blobCases := []struct {
		name string
		src  string
	}{
		{
			name: "solidRoundedBackdropAppLogo",
			src: `<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 256 256">` +
				`<rect x="20" y="20" width="216" height="216" rx="44" fill="#0F172A"/>` +
				`<path d="M56 80 L56 176 C56 196 88 210 128 210 C168 210 200 196 200 176 L200 80 Z" fill="#2563EB"/>` +
				`<ellipse cx="128" cy="80" rx="72" ry="26" fill="#60A5FA"/>` +
				`<polygon points="166,172 184,182 166,192" fill="#FFFFFF"/>` +
				`</svg>`,
		},
		{
			name: "fullCanvasSolidRect",
			src: `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">` +
				`<rect x="1" y="1" width="14" height="14" rx="3" fill="#1E293B"/>` +
				`</svg>`,
		},
		{
			name: "collidingOpaqueColorLayers",
			src: `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">` +
				`<circle cx="8" cy="8" r="6" fill="#2563EB"/>` +
				`<polygon points="6,5 12,8 6,11" fill="#FFFFFF"/>` +
				`</svg>`,
		},
	}
	for _, tc := range blobCases {
		gotSVG, gotOK, gotErr := ParseMonochromeSanitizedSVG([]byte(tc.src))
		if gotErr != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, gotErr)
		}
		if gotOK || gotSVG != nil {
			t.Fatalf("%s: expected (nil, false, nil) fallback for blob-prone SVG, got (%v, %v, nil)", tc.name, gotSVG, gotOK)
		}
	}

	// Non-overlapping distinct colored shapes stay legible in monochrome and succeed.
	separateBars := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">` +
		`<rect x="2" y="3" width="4" height="10" fill="#3B82F6"/>` +
		`<rect x="10" y="5" width="4" height="8" fill="#10B981"/>` +
		`</svg>`
	if barsSVG, barsOK, barsErr := ParseMonochromeSanitizedSVG([]byte(separateBars)); barsErr != nil || !barsOK || barsSVG == nil {
		t.Fatalf("separateBars expected (svg, true, nil), got (%v, %v, %v)", barsSVG, barsOK, barsErr)
	}

	// Security rules still apply.
	if _, _, err := ParseMonochromeSanitizedSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)); err == nil {
		t.Fatal("expected malicious SVG to be rejected by ParseMonochromeSanitizedSVG")
	}
}
