package workbench

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func viewerPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width / 2 {
			im.SetNRGBA(x, y, color.NRGBA{R: 0x46, G: 0x84, B: 0xe0, A: 0xc0})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, im); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func viewerFixture(t *testing.T, files map[string][]byte) (*nsgotest.App, string) {
	t.Helper()
	root := t.TempDir()
	for path, data := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1100, 720), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	return app, root
}

func TestMarkdownPreview(t *testing.T) {
	const draft = "# Guide\n\nSearch **word** and word.\n\n[Details](other.md#destination)\n\n[Source line](source%20file.txt#L3)\n"
	app, root := viewerFixture(t, map[string][]byte{
		"README.md":       []byte(draft),
		"other.md":        []byte("# Other\n\n## Destination\n\nThe other content.\n"),
		"source file.txt": []byte("First\nSecond\nThird\n"),
	})
	app.DoublePress("id:folder-entries >> text:README.md")
	const source, preview = "id:document-editor", "id:markdown-preview"
	app.WaitFor(preview+" >> text:Guide", uiWait)
	app.WaitFor("id:markdown-split-handle-0", uiWait)
	editorID := app.Find(source).ID
	left, right := app.Find(source).Bounds(), app.Find(preview).Bounds()
	if left.Origin.X >= right.Origin.X || left.Size.Width <= 100 || right.Size.Width <= 100 {
		t.Fatalf("source and preview layout %v, %v", left, right)
	}
	app.Press("id:markdown.editorOnly")
	app.WaitForGone("id:markdown-split-handle-0", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("label:Code editor").Focused })
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "1:8")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("label:Code editor").Focused && app.Find("id:caret-position").Text == "1:8"
	})
	app.Commit("label:Code editor", " Draft")
	app.Press("id:markdown.previewOnly")
	app.WaitFor(preview+" >> text:Guide Draft", uiWait)
	app.WaitForGone("id:markdown-split-handle-0", uiWait)
	diskEquals(t, filepath.Join(root, "README.md"), draft)
	app.Key("mod+f")
	app.WaitFor("id:markdown-find-input", uiWait)
	app.Type("id:markdown-find-input", "word")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "1/2" })
	app.Key("mod+g")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "2/2" })
	app.Press("id:markdown-find.regex")
	app.Clear("id:markdown-find-input")
	app.Type("id:markdown-find-input", "[")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "Bad regex" })
	app.Clear("id:markdown-find-input")
	app.Type("id:markdown-find-input", "Search w.rd")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "1/1" })
	app.Press("id:markdown-find.close")
	beforeZoom := app.Find(preview + " >> text:Guide Draft").Bounds().Size.Height
	chooseActionByID(t, app, editorIncreaseFontID)
	app.WaitUntil(uiWait, func() bool { return app.Find(preview+" >> text:Guide Draft").Bounds().Size.Height > beforeZoom })
	app.ChooseMenu("View", "Reset Font Size")
	app.Press("id:markdown.editorAndPreview")
	app.WaitFor("id:markdown-split-handle-0", uiWait)
	if app.Find(source).ID != editorID {
		t.Fatal("changing Markdown layouts replaced the source editor")
	}
	chooseActionByID(t, app, markdownStackedID)
	app.WaitUntil(uiWait, func() bool {
		left, right := app.Find(source).Bounds(), app.Find(preview).Bounds()
		return right.Origin.Y > left.Origin.Y && right.Origin.X == left.Origin.X && app.Find("label:Code editor").Focused
	})
	if app.Find(source).ID != editorID {
		t.Fatal("changing orientation replaced the source editor")
	}
	app.Key("mod+z")
	app.WaitFor(preview+" >> text:Guide", uiWait)
	app.Press("id:markdown.previewOnly")
	app.PressAt(preview+" >> text:Details", core.Point{X: 12, Y: 10})
	app.WaitFor("role:tab other.md", uiWait)
	app.WaitFor(preview+" >> text:Destination", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "3:1" })
	app.Press("role:tab README.md")
	app.PressAt(preview+" >> text:Source line", core.Point{X: 12, Y: 10})
	app.WaitFor("role:tab source file.txt", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "3:1" && app.Find("label:Code editor").Focused
	})
}

func TestOpenImageViewer(t *testing.T) {
	const svg = "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"160\" height=\"80\"><rect width=\"160\" height=\"80\" fill=\"#3871e1\"/></svg>"
	app, root := viewerFixture(t, map[string][]byte{
		"picture.png": viewerPNG(t, 80, 60),
		"vector.svg":  []byte(svg),
		"note.txt":    []byte("Notes"),
	})
	app.DoublePress("id:folder-entries >> text:picture.png")
	app.WaitFor("id:image-content", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-dimensions").Text == "80 × 60" })
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "100%" })
	if bounds := app.Find("id:image-content").Bounds(); bounds.Size.Width != 80 || bounds.Size.Height != 60 {
		t.Fatalf("actual image size = %v", bounds)
	}
	if app.Exists("id:image-error") {
		t.Fatal("image viewer reported a load error")
	}
	if app.Exists("id:document-dirty") {
		t.Fatal("image viewer marked the file as modified")
	}
	app.Press("id:image.zoomIn")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "125%" })
	chooseActionByID(t, app, imageZoomOutID)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "100%" })
	if nsgotest.Target() == "" {
		// The synthetic wheel helper is unavailable on the native test host.
		app.Wheel("id:image-canvas", core.Point{Y: -40}, core.Modifiers{Platform: true})
		app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text != "100%" })
	}
	app.Press("id:image.actualSize")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "100%" })
	before := app.Find("id:image-content").Bounds()
	app.DragAt("id:image-canvas", core.Point{X: 30, Y: 40}, core.Point{X: 30, Y: 20})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-content").Bounds().Origin != before.Origin })
	app.Press("id:image.toggleChessboard")
	app.Press("id:image.fitToWindow")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:image-content").Bounds().Size.Width > 80 && app.Find("id:image-zoom").Text != "100%"
	})
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor >> text:Notes", uiWait)
	app.Press("role:tab picture.png")
	app.WaitFor("id:image-content", uiWait)
	if app.Find("id:image-zoom").Text == "100%" {
		t.Fatal("tab switch reset image zoom")
	}
	if err := os.WriteFile(filepath.Join(root, "picture.png"), viewerPNG(t, 120, 90), 0600); err != nil {
		t.Fatal(err)
	}
	app.Press("id:image-viewer >> id:document.reload")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-dimensions").Text == "120 × 90" })
	app.DoublePress("id:folder-entries >> text:vector.svg")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:image-dimensions") && app.Find("id:image-dimensions").Text == "160 × 80"
	})
	app.Press("id:viewer.openAsText")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitForGone("id:image-viewer", uiWait)
	chooseActionByID(t, app, "document.reload")
	app.Find("id:document-editor")
	diskEquals(t, filepath.Join(root, "vector.svg"), svg)
}

func TestMarkdownRichPreview(t *testing.T) {
	source := strings.Join([]string{
		"---", "title: Native preview", "tags:", "  - docs", "---",
		"", "# Rich content", "", "| Key | Value |", "| --- | --- |", "| Name | Preview |",
		"", "- [x] completed", "", "<details>", "<summary>More information</summary>",
		"", "Additional text.", "", "</details>", "", "A footnote.[^note]", "",
		"[^note]: Footnote content.", "", "```go", "fmt.Println(\"hello\")", "```",
		"", "Inline $E=mc^2$.", "", "$$x^2 + y^2 = z^2$$", "", "```mermaid", "flowchart TD", "A[Start] --> B[Finish]", "```",
		"", "![Local logo](logo.png)", "",
	}, "\n")
	app, _ := viewerFixture(t, map[string][]byte{"README.md": []byte(source), "logo.png": viewerPNG(t, 48, 32)})
	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:markdown-preview >> text:Rich content", uiWait)
	app.Press("id:markdown.previewOnly")
	app.WaitFor("id:markdown-preview >> text:Native preview", uiWait)
	app.WaitFor("id:markdown-preview >> text:Key", uiWait)
	app.WaitFor("id:markdown-preview >> text:completed", uiWait)
	app.WaitUntil(uiWait, func() bool { return len(app.Query("id:markdown-formula")) == 2 })
	app.WaitFor("id:markdown-diagram", uiWait)
	app.WaitFor("id:markdown-image", uiWait)
	app.WaitFor("id:markdown-preview >> text:Footnote content.", uiWait)
}

func TestMarkdownFormulaRenderingAndFallback(t *testing.T) {
	md := strings.Join([]string{
		"# Formulas",
		"",
		"Inline $E = mc^2$ in prose.",
		"",
		`$$\int_0^\infty e^{-x^2}\,dx = \frac{\sqrt{\pi}}{2}$$`,
		"",
		`Malformed inline $\unknowncmd{x}$ stays safe.`,
		"",
		`$$\frac{1}{$$`,
		"",
	}, "\n")
	rst := strings.Join([]string{
		"RST Math",
		"========",
		"",
		"Inline :math:`a^2 + b^2 = c^2`.",
		"",
		".. math::",
		"",
		"   x = \\frac{-b \\pm \\sqrt{b^2 - 4ac}}{2a}",
		"",
	}, "\n")
	app, _ := viewerFixture(t, map[string][]byte{
		"formulas.md": []byte(md),
		"math.rst":    []byte(rst),
	})

	app.DoublePress("id:folder-entries >> text:formulas.md")
	app.WaitFor("id:markdown-preview >> text:Formulas", uiWait)
	app.Press("id:markdown.previewOnly")
	app.WaitUntil(uiWait, func() bool {
		nodes := app.Query("id:markdown-formula")
		if len(nodes) != 4 {
			return false
		}
		for _, node := range nodes {
			if b := node.Bounds(); b.Size.Width <= 0 || b.Size.Height <= 0 {
				return false
			}
		}
		return true
	})
	for i, node := range app.Query("id:markdown-formula") {
		if node.Kind != nsgotest.KindCanvas {
			t.Fatalf("markdown formula %d rendered as %v, want native formula canvas", i, node.Kind)
		}
	}

	app.DoublePress("id:folder-entries >> text:math.rst")
	app.WaitFor("id:markdown-preview >> text:RST Math", uiWait)
	app.WaitUntil(uiWait, func() bool {
		nodes := app.Query("id:markdown-formula")
		if len(nodes) != 2 {
			return false
		}
		for _, node := range nodes {
			if b := node.Bounds(); b.Size.Width <= 0 || b.Size.Height <= 0 {
				return false
			}
		}
		return true
	})
	for i, node := range app.Query("id:markdown-formula") {
		if node.Kind != nsgotest.KindCanvas {
			t.Fatalf("reST formula %d rendered as %v, want native formula canvas", i, node.Kind)
		}
	}
}

func TestMarkdownScrollSync(t *testing.T) {
	draft := "# Wrapped source\n\n" + strings.Repeat("Long line with text and an emoji 😀 to wrap. ", 135) + "\n"
	var table, tallTable strings.Builder
	table.WriteString("| Name | Value |\n| --- | --- |\n")
	tallTable.WriteString(table.String())
	for i := range 76 {
		fmt.Fprintf(&table, "| Row %02d | Same width |\n", i)
		value := "Short cell"
		if i >= 2 && i <= 5 {
			value = strings.Repeat("This cell wraps. ", 28)
		}
		fmt.Fprintf(&tallTable, "| Tall table %02d | %s |\n", i, value)
	}
	app, _ := viewerFixture(t, map[string][]byte{
		"wrapped.md": []byte(draft), "table.md": []byte(table.String()), "tall.md": []byte(tallTable.String()),
	})
	settings := openSettingsPage(t, app, "General")
	settings.Clear("id:settings.editorGeneral.wrapFiles")
	settings.Type("id:settings.editorGeneral.wrapFiles", "*.md; *.txt; *.rst; *.adoc")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	const source = "id:editor-scroll"
	const preview = "id:markdown-scroll"
	app.DoublePress("id:folder-entries >> text:wrapped.md")
	app.WaitFor(preview+" >> text:Wrapped source", uiWait)
	offset := func(selector string) core.Points { return app.Find(selector).Offset.Y }
	app.Scroll(source, 280)
	app.WaitUntil(uiWait, func() bool { return offset(preview) > 60 })
	before := offset(preview)
	app.Scroll(source, 260)
	app.WaitUntil(uiWait, func() bool { return offset(preview) > before+60 })
	before = offset(source)
	app.Scroll(preview, 190)
	app.WaitUntil(uiWait, func() bool { return offset(source) > before+50 })

	app.DoublePress("id:folder-entries >> text:table.md")
	app.WaitFor(preview+" >> text:Row 00", uiWait)
	viewportTop := app.Find(preview).Bounds().Origin.Y
	app.Scroll(source, 440)
	app.WaitUntil(uiWait, func() bool {
		cell := app.Find(preview + " >> text:Row 22").Bounds()
		return cell.Origin.Y >= viewportTop && cell.Origin.Y < viewportTop+300
	})
	before = offset(source)
	app.Scroll(preview, 360)
	app.WaitUntil(uiWait, func() bool { return offset(source) > before+100 })

	app.DoublePress("id:folder-entries >> text:tall.md")
	app.WaitFor(preview+" >> text:Tall table 27", uiWait)
	viewportTop = app.Find(preview).Bounds().Origin.Y
	rowTop := app.Find(preview + " >> text:Tall table 27").Bounds().Origin.Y
	target := offset(preview) + rowTop - viewportTop + 4
	app.Scroll(preview, target-offset(preview))
	// The native test host reports integer deltas for each step in a long gesture.
	if remaining := target - offset(preview); remaining > 3 {
		app.Scroll(preview, remaining)
	}
	app.WaitUntil(uiWait, func() bool {
		matches := app.Query(source + " >> text:Tall table 27")
		if len(matches) != 1 {
			return false
		}
		top := app.Find(source).Bounds().Origin.Y
		return matches[0].Bounds().Origin.Y >= top-1 && matches[0].Bounds().Origin.Y < top+30
	})
}

func TestMarkdownFootnoteNavigation(t *testing.T) {
	gap := strings.Repeat("An intervening paragraph.\n\n", 24)
	source := "[^one] First citation.\n\n" + gap +
		"[^one] Second citation.\n\n" + gap +
		"[^two] Third citation.\n\n" + gap +
		"[^two]: A distinct definition.\n\n[^one]: The shared definition.\n"
	app, _ := viewerFixture(t, map[string][]byte{"notes.md": []byte(source)})
	app.DoublePress("id:folder-entries >> text:notes.md")
	const preview = "id:markdown-preview >> "
	const shared = preview + "text:The shared definition."
	const distinct = preview + "text:A distinct definition."
	const first = preview + "text:[1] First citation."
	const second = preview + "text:[1] Second citation."
	const third = preview + "text:[2] Third citation."
	waitInViewport := func(selector string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			matches := app.Query(selector)
			if len(matches) != 1 {
				return false
			}
			view, content := app.Find("id:markdown-scroll").Bounds(), matches[0].Bounds()
			return content.Origin.Y >= view.Origin.Y-1 && content.Origin.Y+content.Size.Height <= view.Origin.Y+view.Size.Height+1
		})
	}
	app.WaitFor(first, uiWait)
	app.Press("id:markdown.previewOnly")
	app.PressAt(first, core.Point{X: 5, Y: 8})
	waitInViewport(shared)

	app.Press("label:Return to footnote reference 2")
	waitInViewport(second)
	app.PressAt(second, core.Point{X: 5, Y: 8})
	waitInViewport(shared)
	app.Press("label:Return to footnote reference 1 >> nth=0")
	waitInViewport(first)

	app.Key("mod+f")
	app.WaitFor("id:markdown-find-input", uiWait)
	app.Type("id:markdown-find-input", "Third citation")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "1/1" })
	app.Press("id:markdown-find.close")
	waitInViewport(third)
	app.PressAt(third, core.Point{X: 5, Y: 8})
	waitInViewport(distinct)
	if app.Find(shared).Bounds().Origin.Y >= app.Find(distinct).Bounds().Origin.Y {
		t.Fatal("the definitions did not follow citation order")
	}
	app.Press("label:Return to footnote reference 1 >> nth=1")
	waitInViewport(third)

	app.Key("mod+f")
	app.WaitFor("id:markdown-find-input", uiWait)
	app.Clear("id:markdown-find-input")
	app.Type("id:markdown-find-input", "distinct definition")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "1/1" })
	waitInViewport(distinct)
	app.Press("id:markdown-find.regex")
	app.Clear("id:markdown-find-input")
	app.Type("id:markdown-find-input", "(shared|distinct) definition")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "1/2" })
	app.Key("mod+g")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-find-count").Text == "2/2" })
	waitInViewport(distinct)
}

func TestMarkdownDiagramTools(t *testing.T) {
	source := "```mermaid\nflowchart TD\nA[Start] --> B[Finish]\n```\n"
	app, root := viewerFixture(t, map[string][]byte{"diagram.md": []byte(source)})
	app.DoublePress("id:folder-entries >> text:diagram.md")
	app.WaitFor("id:markdown-diagram", uiWait)
	app.Press("id:markdown.previewOnly")
	app.Press("id:markdown-diagram.fullscreen")
	app.WaitFor("id:markdown-diagram-dialog", uiWait)
	app.WaitFor("id:markdown-diagram-expanded", uiWait)
	const viewport = "id:markdown-diagram.viewport"
	const drawing = "id:markdown-diagram.drawing"
	transform := func() core.Transform { return app.Find(drawing).Style.Transform }
	app.WaitUntil(uiWait, func() bool { return transform().Scale > 0 })
	fitted := transform()
	var shift = core.Point{X: 45, Y: 38}
	app.DragAt(viewport, core.Point{X: 30, Y: 42}, shift)
	app.WaitUntil(uiWait, func() bool { return transform().TranslateX > fitted.TranslateX+20 })
	if nsgotest.Target() == "" {
		for range 2 {
			app.MouseDown(viewport, core.MouseButtonLeft)
			app.MouseUp(viewport, core.MouseButtonLeft)
		}
	} else {
		app.DoublePress(viewport)
	}
	app.WaitUntil(uiWait, func() bool { return transform() == fitted })
	if nsgotest.Target() == "" {
		app.Wheel(viewport, core.Point{Y: 100}, core.Modifiers{Platform: true})
		app.WaitUntil(uiWait, func() bool { return transform().Scale > fitted.Scale })
	}
	app.Key("escape")
	app.WaitForGone("id:markdown-diagram-dialog", uiWait)
	if nsgotest.Target() == "" {
		app.Press("id:markdown-diagram.copy")
		if !strings.Contains(app.Clipboard, "A[Start] --> B[Finish]") {
			t.Fatalf("copied diagram source: %q", app.Clipboard)
		}
		path := filepath.Join(root, "diagram.png")
		app.SaveFile = func(save nsgotest.FileSave) string { return path }
		app.Press("id:markdown-diagram.save")
		app.WaitUntil(uiWait, func() bool {
			_, err := os.Stat(path)
			return err == nil
		})
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		frame := img.Bounds()
		if frame.Dx() < 120 || frame.Dy() < 120 {
			t.Fatalf("export lost the diagram bounds: %v", frame)
		}
		darkInk := 0
		for y := frame.Min.Y; y < frame.Max.Y; y++ {
			for x := frame.Min.X; x < frame.Max.X; x++ {
				r, g, b, alpha := img.At(x, y).RGBA()
				if alpha != 0xffff {
					t.Fatalf("PNG has no opaque editor background at %d,%d", x, y)
				}
				if max(r, g, b) < 0x2800 {
					darkInk++
				}
			}
		}
		// The light theme's edges are muted. Near-black pixels come from
		// the Start and Finish glyphs.
		if darkInk < 50 {
			t.Fatalf("export lost the labels: %d dark pixels", darkInk)
		}
		path = filepath.Join(root, "diagram.svg")
		app.Press("id:markdown-diagram.saveSVG")
		app.WaitUntil(uiWait, func() bool {
			data, err := os.ReadFile(path)
			return err == nil && bytes.Contains(data, []byte("<svg")) && bytes.Contains(data, []byte("Finish"))
		})
	}
}

func TestMarkdownImageLoading(t *testing.T) {
	data := viewerPNG(t, 40, 25)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer server.Close()
	draft := "![Embedded image](data:image/png;base64," + base64.StdEncoding.EncodeToString(data) + ")\n\n" +
		"![Local image](picture.png)\n\n" +
		"![Remote image](" + server.URL + "/picture.png)\n"
	app, _ := viewerFixture(t, map[string][]byte{"README.md": []byte(draft), "picture.png": data})
	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:markdown-image >> nth=1", uiWait)
	app.WaitFor("id:markdown-image.blocked >> text:Remote image", uiWait)
	app.Press("id:markdown.previewOnly")
	app.WaitFor("id:markdown-image.blocked >> text:Remote image", uiWait)
	if images := app.Query("id:markdown-image"); len(images) != 2 || requests.Load() != 0 {
		t.Fatalf("preview rendered %d images and made %d network requests", len(images), requests.Load())
	}
}

func TestMarkdownImageZoom(t *testing.T) {
	draft := "# Images\n\n![First](first.png)\n\n![Second](second.png)\n\n" +
		strings.Repeat("Document text after the images.\n\n", 30)
	app, _ := viewerFixture(t, map[string][]byte{
		"images.md": []byte(draft), "first.png": viewerPNG(t, 180, 130), "second.png": viewerPNG(t, 80, 60),
	})
	app.DoublePress("id:folder-entries >> text:images.md")
	app.WaitFor("id:markdown-image >> nth=1", uiWait)
	app.Press("id:markdown.previewOnly")
	const box = "id:markdown-image.viewport >> nth=0"
	const first = "id:markdown-image >> nth=0"
	const second = "id:markdown-image >> nth=1"
	app.WaitUntil(uiWait, func() bool { return app.Find(first).Bounds().Size.Width == 180 })
	firstFrame, secondFrame := app.Find(first).Bounds(), app.Find(second).Bounds()
	viewport := app.Find(box).Bounds()
	if nsgotest.Target() == "" {
		// Send the AppKit delta to the workbench's wheel handler.
		app.Wheel(box, core.Point{Y: 120}, core.Modifiers{Platform: true})
		app.WaitUntil(uiWait, func() bool { return app.Find(first).Bounds().Size.Width > firstFrame.Size.Width })
		if app.Find(box).Bounds() != viewport || app.Find(second).Bounds() != secondFrame {
			t.Fatal("zooming one image changed the preview layout")
		}
		zoomed := app.Find(first).Bounds()
		app.DragAt(box, core.Point{X: 60, Y: 50}, core.Point{X: 28, Y: 20})
		app.WaitUntil(uiWait, func() bool { return app.Find(first).Bounds().Origin != zoomed.Origin })
		app.DoublePress(box)
		app.WaitUntil(uiWait, func() bool { return app.Find(first).Bounds() == firstFrame })
	}
	app.TouchpadScroll(box, core.Point{}, core.Point{Y: -18}, core.Point{Y: -18})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-scroll").Offset.Y >= 30 })
	if app.Find(first).Bounds().Size != firstFrame.Size || app.Find(second).Bounds().Size != secondFrame.Size {
		t.Fatal("scrolling over an image changed its zoom")
	}
}

func TestHexViewer(t *testing.T) {
	data := []byte{0, 'A', 'B', 0xff, 0x20}
	app, root := viewerFixture(t, map[string][]byte{"data.bin": data, "huge.bin": {0}})
	huge := filepath.Join(root, "huge.bin")
	file, err := os.OpenFile(huge, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	const total int64 = 1<<32 + 17
	if err := file.Truncate(total); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{0x5a}, total-1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	app.DoublePress("id:folder-entries >> text:data.bin")
	app.WaitFor("id:hex-viewer", uiWait)
	app.WaitFor("id:hex-byte-1 >> text:41", uiWait)
	app.WaitFor("id:hex-ascii-1 >> text:A", uiWait)
	app.Press("id:hex-byte-1")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:hex-selection").Text == "Offset 0x1 (1) · 0x41 = 65" })
	app.WaitUntil(uiWait, func() bool { return app.Find("id:hex-viewer").Focused })
	app.Key("right")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:hex-selection").Text == "Offset 0x2 (2) · 0x42 = 66" })
	app.Press("id:hex-ascii-3")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:hex-selection").Text == "Offset 0x3 (3) · 0xFF = 255" })
	if app.Exists("id:viewer.openAsText") || app.Exists("id:document-dirty") {
		t.Fatal("binary view exposes a text-writing action")
	}
	app.DoublePress("id:folder-entries >> text:huge.bin")
	app.WaitFor("id:breadcrumbs >> text:huge.bin", uiWait)
	app.WaitFor("id:hex-viewer", uiWait)
	app.WaitFor("id:hex-byte-0 >> text:00", uiWait)
	app.Focus("id:hex-viewer")
	app.Key("mod+end")
	last := fmt.Sprintf("id:hex-byte-%d", total-1)
	app.WaitFor(last+" >> text:5A", uiWait)
	if n := len(app.Query("id:hex-row")); n > 80 {
		t.Fatalf("hex viewer mounted %d rows for a single viewport", n)
	}
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:hex-selection").Text == "Offset 0x100000010 (4294967312) · 0x5A = 90"
	})
	app.Key("mod+home")
	app.WaitFor("id:hex-byte-0 >> text:00", uiWait)
	diskEquals(t, filepath.Join(root, "data.bin"), string(data))
}

func TestOpenLargeTextReadOnly(t *testing.T) {
	app, root := viewerFixture(t, map[string][]byte{"large.txt": {}})
	path := filepath.Join(root, "large.txt")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte("large text " + string(bytes.Repeat([]byte{'x'}, 1000)) + "\n")
	chunk := bytes.Repeat(line, 64)
	for size := 0; size <= workspace.LargeFileThreshold; size += len(chunk) {
		if _, err := file.Write(chunk); err != nil {
			file.Close()
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	app.DoublePress("id:folder-entries >> text:large.txt")
	app.WaitFor("id:hex-viewer", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find("id:hex-file-info").Text, "Large file ·") })
	app.Press("id:viewer.openAsText")
	app.WaitFor("id:document-editor", 20*time.Second)
	app.WaitForGone("id:hex-viewer", uiWait)
	if app.Exists("id:document-dirty") {
		t.Fatal("large text viewer marked the file as modified")
	}
	app.Key("a")
	app.Key("mod+s")
	after, err := os.Stat(path)
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		t.Fatalf("the read-only file changed after editing and saving: %v", err)
	}
}

func TestRestoreViewerTabs(t *testing.T) {
	app, _ := viewerFixture(t, map[string][]byte{
		"README.md":   []byte("# Restored\n\n" + strings.Repeat("A separate paragraph.\n\n", 100)),
		"picture.png": viewerPNG(t, 80, 60),
		"data.bin":    {0, 1, 2, 3},
		"vector.svg":  []byte("<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"12\" height=\"20\"/>"),
	})
	app.DoublePress("id:folder-entries >> text:picture.png")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:image-zoom") && app.Find("id:image-zoom").Text == "100%"
	})
	app.Press("id:image.zoomIn")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "125%" })
	app.DoublePress("id:folder-entries >> text:data.bin")
	app.WaitFor("id:hex-byte-2 >> text:02", uiWait)
	app.Press("id:hex-byte-2")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:hex-selection").Text == "Offset 0x2 (2) · 0x02 = 2" })
	app.DoublePress("id:folder-entries >> text:vector.svg")
	app.WaitFor("id:viewer.openAsText", uiWait)
	app.Press("id:viewer.openAsText")
	app.WaitFor("id:document-editor", uiWait)
	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:markdown-preview >> text:Restored", uiWait)
	app.Press("id:markdown.previewOnly")
	app.WaitForGone("id:document-editor", uiWait)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor("id:markdown-preview >> text:Restored", uiWait)
	if app.Exists("id:document-editor") {
		t.Fatal("Markdown Preview Only mode was lost on reopen")
	}
	app.Press("role:tab picture.png")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:image-zoom") && app.Find("id:image-zoom").Text == "125%"
	})
	app.Press("role:tab data.bin")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:hex-selection") && app.Find("id:hex-selection").Text == "Offset 0x2 (2) · 0x02 = 2"
	})
	app.Press("role:tab vector.svg")
	app.WaitFor("id:document-editor", uiWait)
	if app.Exists("id:image-viewer") {
		t.Fatal("SVG source mode was lost on reopen")
	}
}
