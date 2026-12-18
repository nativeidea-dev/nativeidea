package workspace

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PlotCaptureEnvVar holds the directory where matplotlib figures are saved during Run / Python Console sessions.
const PlotCaptureEnvVar = "NATIVEIDEA_PLOT_DIR"

// PlotMarkerPrefix is emitted on stdout by the matplotlib capture hook when a figure is saved.
const PlotMarkerPrefix = "__NATIVEIDEA_PLOT__:"

// PlotFigure represents a single captured matplotlib or Jupyter figure (PNG or SVG).
type PlotFigure struct {
	ID        string
	Title     string
	Format    string // "png" or "svg"
	Data      []byte
	Source    string // e.g. "Python Console", "train.py", "analysis.ipynb"
	Timestamp time.Time
}

// Extension returns the file extension with leading dot (".png" or ".svg").
func (f PlotFigure) Extension() string {
	if strings.EqualFold(f.Format, "svg") {
		return ".svg"
	}
	return ".png"
}

// NewPlotFigure constructs a PlotFigure with a unique ID and current timestamp.
func NewPlotFigure(title, format, source string, data []byte) PlotFigure {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	fmtNorm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), "."))
	if fmtNorm != "svg" {
		fmtNorm = "png"
	}
	if strings.TrimSpace(title) == "" {
		title = "Figure"
	}
	return PlotFigure{
		ID:        "plot-" + hex.EncodeToString(buf[:]),
		Title:     title,
		Format:    fmtNorm,
		Data:      append([]byte(nil), data...),
		Source:    source,
		Timestamp: time.Now(),
	}
}

// PlotCaptureSiteCustomizePython is a lightweight sitecustomize.py shim injected via PYTHONPATH
// when NativeIDEA launches Python Console or Python Run sessions with plot capture enabled.
// It gracefully no-ops when matplotlib is not installed and never interferes with user code.
const PlotCaptureSiteCustomizePython = `import os, sys, time

def _nativeidea_install_plot_hook():
    plot_dir = os.environ.get("NATIVEIDEA_PLOT_DIR", "").strip()
    if not plot_dir:
        return
    try:
        os.makedirs(plot_dir, exist_ok=True)
    except Exception:
        return
    try:
        import matplotlib
        matplotlib.use("Agg", force=False)
        import matplotlib.pyplot as plt
    except Exception:
        return
    if getattr(plt, "_nativeidea_hooked", False):
        return
    orig_show = plt.show
    counter = [0]
    def _nativeidea_show(*args, **kwargs):
        try:
            for num in list(plt.get_fignums()):
                fig = plt.figure(num)
                counter[0] += 1
                title = ""
                try:
                    if fig._suptitle is not None:
                        title = fig._suptitle.get_text() or ""
                    if not title and fig.axes:
                        title = fig.axes[0].get_title() or ""
                except Exception:
                    pass
                fname = f"plot_{int(time.time() * 1000)}_{counter[0]}.png"
                fpath = os.path.join(plot_dir, fname)
                fig.savefig(fpath, format="png", dpi=120, bbox_inches="tight")
                safe_title = title.replace("\n", " ").replace("|", " ").strip()
                sys.stdout.write(f"__NATIVEIDEA_PLOT__:{fpath}|{safe_title}\n")
                sys.stdout.flush()
            plt.close("all")
        except Exception:
            try:
                orig_show(*args, **kwargs)
            except Exception:
                pass
    plt.show = _nativeidea_show
    plt._nativeidea_hooked = True

try:
    _nativeidea_install_plot_hook()
except Exception:
    pass
`

// PreparePlotCaptureDir creates a temporary shim directory containing sitecustomize.py
// and a plots output directory. Caller removes shimDir when the session finishes.
func PreparePlotCaptureDir() (shimDir, plotsDir string, err error) {
	base, err := os.MkdirTemp("", "nativeidea-plots-")
	if err != nil {
		return "", "", err
	}
	plotsDir = filepath.Join(base, "figures")
	if err := os.MkdirAll(plotsDir, 0o700); err != nil {
		_ = os.RemoveAll(base)
		return "", "", err
	}
	if err := os.WriteFile(filepath.Join(base, "sitecustomize.py"), []byte(PlotCaptureSiteCustomizePython), 0o600); err != nil {
		_ = os.RemoveAll(base)
		return "", "", err
	}
	return base, plotsDir, nil
}

// ParsePlotMarkerLine parses a stdout marker line emitted by the matplotlib capture hook.
func ParsePlotMarkerLine(line string) (filePath, title string, ok bool) {
	trimmed := strings.TrimSpace(line)
	rest, found := strings.CutPrefix(trimmed, PlotMarkerPrefix)
	if !found {
		return "", "", false
	}
	filePath, title, _ = strings.Cut(rest, "|")
	filePath = strings.TrimSpace(filePath)
	title = strings.TrimSpace(title)
	if filePath == "" {
		return "", "", false
	}
	return filePath, title, true
}

// LoadPlotFigureFromFile reads a captured PNG or SVG file from disk into a PlotFigure.
func LoadPlotFigureFromFile(filePath, title, source string) (PlotFigure, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return PlotFigure{}, err
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filePath), "."))
	if ext != "svg" && ext != "png" {
		return PlotFigure{}, fmt.Errorf("unsupported plot format: %q", ext)
	}
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	}
	return NewPlotFigure(title, ext, source, data), nil
}

// DecodeBase64PlotFigure decodes a base64 PNG/SVG payload (such as from a Jupyter display_data output).
func DecodeBase64PlotFigure(b64, format, title, source string) (PlotFigure, error) {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(b64), "\n", ""), "\r", "")
	data, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return PlotFigure{}, err
	}
	return NewPlotFigure(title, format, source, data), nil
}
