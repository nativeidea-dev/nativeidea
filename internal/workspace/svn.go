package workspace

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrSVNNotInstalled  = errors.New("Subversion (svn) executable is not installed")
	ErrNoSVNWorkingCopy = errors.New("the project is not a Subversion (.svn) working copy")
	ErrNotSVNExecutable = errors.New("the program did not report a Subversion version")
)

// SVNSettings configures Subversion CLI integration for a project.
type SVNSettings struct {
	Executable      string
	NonInteractive  bool
	TrustServerCert bool
}

// DefaultSVNSettings returns safe defaults for SVN operations.
func DefaultSVNSettings() SVNSettings {
	return SVNSettings{NonInteractive: true}
}

func (f *Folder) SVNSettings() SVNSettings {
	if f == nil || f.project == nil {
		return DefaultSVNSettings()
	}
	if settings := f.project.rootOwner().svnSettings.Load(); settings != nil {
		return *settings
	}
	return DefaultSVNSettings()
}

func (f *Folder) SetSVNSettings(settings SVNSettings) {
	if f == nil || f.project == nil {
		return
	}
	f.project.rootOwner().svnSettings.Store(&settings)
}

type svnSettingsContextKey struct{ project *project }

func (f *Folder) SVNOperationContext(ctx context.Context) context.Context {
	key := svnSettingsContextKey{f.project.rootOwner()}
	if ctx.Value(key) != nil {
		return ctx
	}
	return context.WithValue(ctx, key, f.SVNSettings())
}

func (f *Folder) svnSettings(ctx context.Context) SVNSettings {
	if settings, ok := ctx.Value(svnSettingsContextKey{f.project.rootOwner()}).(SVNSettings); ok {
		return settings
	}
	return f.SVNSettings()
}

// DetectSVNExecutable locates `svn` on PATH or common system locations.
func DetectSVNExecutable() (string, error) {
	if path, err := exec.LookPath("svn"); err == nil {
		return path, nil
	}
	candidates := []string{"/opt/homebrew/bin/svn", "/usr/local/bin/svn", "/usr/bin/svn"}
	if runtime.GOOS == "windows" {
		candidates = nil
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(key); dir != "" {
				candidates = append(candidates,
					filepath.Join(dir, "TortoiseSVN", "bin", "svn.exe"),
					filepath.Join(dir, "Subversion", "bin", "svn.exe"),
				)
			}
		}
	}
	for _, candidate := range candidates {
		if found, err := exec.LookPath(candidate); err == nil {
			return found, nil
		}
	}
	return "", ErrSVNNotInstalled
}

func svnExecutable(path, directory string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return DetectSVNExecutable()
	}
	if filepath.Base(path) == path {
		found, err := exec.LookPath(path)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrSVNNotInstalled, err)
		}
		return found, nil
	}
	if !filepath.IsAbs(path) {
		if directory == "" {
			return "", fs.ErrInvalid
		}
		path = filepath.Join(directory, path)
	}
	found, err := exec.LookPath(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSVNNotInstalled, err)
	}
	return found, nil
}

// SVNVersion checks the configured or auto-detected svn executable and returns
// its version string.
func SVNVersion(ctx context.Context, path, directory string) (version, executable string, err error) {
	executable, err = svnExecutable(path, directory)
	if err != nil {
		return "", "", err
	}
	cmd := exec.CommandContext(ctx, executable, "--version", "--quiet")
	if directory != "" {
		cmd.Dir = directory
	}
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second
	useProcessGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", executable, err
	}
	version = strings.TrimSpace(string(out))
	if first, _, ok := strings.Cut(version, "\n"); ok {
		version = strings.TrimSpace(first)
	}
	if version == "" {
		return "", executable, ErrNotSVNExecutable
	}
	return version, executable, nil
}

// HasSVNWorkingCopy detects whether the folder (or an ancestor directory) has
// a `.svn` metadata directory without invoking any external process.
func (f *Folder) HasSVNWorkingCopy() bool {
	if f == nil || f.Path == "" {
		return false
	}
	dir := filepath.Clean(f.Path)
	for {
		info, err := os.Stat(filepath.Join(dir, ".svn"))
		if err == nil && info.IsDir() {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func (f *Folder) checkSVNWorkingCopy() error {
	if !f.HasSVNWorkingCopy() {
		return ErrNoSVNWorkingCopy
	}
	return nil
}

func isSVNReadOnlySubcommand(sub string) bool {
	switch sub {
	case "info", "status", "diff", "log", "blame", "list", "propget", "proplist", "mergeinfo":
		return true
	default:
		return false
	}
}

// svn executes the Subversion CLI using direct argv (never a shell).
// Write operations and custom executable paths are strictly blocked in
// Restricted Mode.
func (f *Folder) svn(ctx context.Context, writeOp bool, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fs.ErrInvalid
	}
	sub := args[0]
	restricted := f.RequireTrust() != nil
	if restricted && (writeOp || !isSVNReadOnlySubcommand(sub)) {
		return "", ErrRestricted
	}
	dir, err := f.taskDirectory(".")
	if err != nil {
		return "", err
	}
	settings := f.svnSettings(ctx)
	execPath := ""
	if !restricted {
		execPath = settings.Executable
	}
	executable, err := svnExecutable(execPath, dir)
	if err != nil {
		return "", err
	}
	finalArgs := make([]string, 0, len(args)+3)
	finalArgs = append(finalArgs, sub)
	if settings.NonInteractive || restricted {
		finalArgs = append(finalArgs, "--non-interactive")
	}
	if settings.TrustServerCert && !restricted {
		finalArgs = append(finalArgs, "--trust-server-cert")
	}
	finalArgs = append(finalArgs, args[1:]...)

	cmd := exec.CommandContext(ctx, executable, finalArgs...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second
	useProcessGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			detail := strings.TrimSpace(string(exit.Stderr))
			if detail == "" {
				detail = strings.TrimSpace(string(out))
			}
			if detail != "" {
				return string(out), fmt.Errorf("svn %s: %s", sub, detail)
			}
		}
		return string(out), err
	}
	return string(out), nil
}

// --- Data types ---

type SVNInfo struct {
	URL               string
	RepositoryRoot    string
	Revision          string
	WorkingCopyRoot   string
	LastChangedAuthor string
	LastChangedRev    string
	LastChangedDate   string
}

type SVNChange struct {
	Path       string
	ItemStatus string // modified, added, deleted, unversioned, conflicted, replaced, missing, external
	PropStatus string // normal, modified, conflicted, none
	Revision   string
	Author     string
	Changelist string
}

type SVNUpdateOptions struct {
	Revision string // "", "HEAD", or revision number
	Depth    string // "", "empty", "files", "immediates", "infinity"
}

type SVNLogPath struct {
	Action string
	Path   string
	Kind   string
}

type SVNLogEntry struct {
	Revision string
	Author   string
	Date     string
	Message  string
	Paths    []SVNLogPath
}

type SVNBlameLine struct {
	Line     int
	Revision string
	Author   string
	Date     string
	Content  string
}

type SVNRepoEntry struct {
	Name     string
	Kind     string // "file" or "dir"
	Size     int64
	Revision string
	Author   string
	Date     string
}

type SVNMergeOptions struct {
	SourceURL string
	Revisions []string
	Reverse   bool
	DryRun    bool
}

type SVNShelf struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
	Files     []string  `json:"files"`
	Patch     string    `json:"patch"`
}

// --- Parsers (exported for direct unit testing) ---

func ParseSVNInfoXML(data string) (SVNInfo, error) {
	var doc struct {
		Entries []struct {
			Revision string `xml:"revision,attr"`
			URL      string `xml:"url"`
			Repo     struct {
				Root string `xml:"root"`
			} `xml:"repository"`
			WCInfo struct {
				RootAbsPath string `xml:"wcroot-abspath"`
			} `xml:"wc-info"`
			Commit struct {
				Revision string `xml:"revision,attr"`
				Author   string `xml:"author"`
				Date     string `xml:"date"`
			} `xml:"commit"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal([]byte(data), &doc); err != nil {
		return SVNInfo{}, err
	}
	if len(doc.Entries) == 0 {
		return SVNInfo{}, ErrNoSVNWorkingCopy
	}
	e := doc.Entries[0]
	return SVNInfo{
		URL:               strings.TrimSpace(e.URL),
		RepositoryRoot:    strings.TrimSpace(e.Repo.Root),
		Revision:          strings.TrimSpace(e.Revision),
		WorkingCopyRoot:   strings.TrimSpace(e.WCInfo.RootAbsPath),
		LastChangedAuthor: strings.TrimSpace(e.Commit.Author),
		LastChangedRev:    strings.TrimSpace(e.Commit.Revision),
		LastChangedDate:   strings.TrimSpace(e.Commit.Date),
	}, nil
}

func ParseSVNStatusXML(data string) ([]SVNChange, error) {
	var doc struct {
		Targets []struct {
			Entries []struct {
				Path     string `xml:"path,attr"`
				WCStatus struct {
					Item     string `xml:"item,attr"`
					Props    string `xml:"props,attr"`
					Revision string `xml:"revision,attr"`
					Commit   struct {
						Author string `xml:"author"`
					} `xml:"commit"`
				} `xml:"wc-status"`
			} `xml:"entry"`
		} `xml:"target"`
		Changelists []struct {
			Name    string `xml:"name,attr"`
			Entries []struct {
				Path     string `xml:"path,attr"`
				WCStatus struct {
					Item     string `xml:"item,attr"`
					Props    string `xml:"props,attr"`
					Revision string `xml:"revision,attr"`
					Commit   struct {
						Author string `xml:"author"`
					} `xml:"commit"`
				} `xml:"wc-status"`
			} `xml:"entry"`
		} `xml:"changelist"`
	}
	if err := xml.Unmarshal([]byte(data), &doc); err != nil {
		return nil, err
	}
	var out []SVNChange
	for _, target := range doc.Targets {
		for _, entry := range target.Entries {
			out = append(out, SVNChange{
				Path:       filepath.ToSlash(strings.TrimSpace(entry.Path)),
				ItemStatus: strings.TrimSpace(entry.WCStatus.Item),
				PropStatus: strings.TrimSpace(entry.WCStatus.Props),
				Revision:   strings.TrimSpace(entry.WCStatus.Revision),
				Author:     strings.TrimSpace(entry.WCStatus.Commit.Author),
			})
		}
	}
	for _, cl := range doc.Changelists {
		for _, entry := range cl.Entries {
			out = append(out, SVNChange{
				Path:       filepath.ToSlash(strings.TrimSpace(entry.Path)),
				ItemStatus: strings.TrimSpace(entry.WCStatus.Item),
				PropStatus: strings.TrimSpace(entry.WCStatus.Props),
				Revision:   strings.TrimSpace(entry.WCStatus.Revision),
				Author:     strings.TrimSpace(entry.WCStatus.Commit.Author),
				Changelist: strings.TrimSpace(cl.Name),
			})
		}
	}
	return out, nil
}

func ParseSVNLogXML(data string) ([]SVNLogEntry, error) {
	var doc struct {
		Entries []struct {
			Revision string `xml:"revision,attr"`
			Author   string `xml:"author"`
			Date     string `xml:"date"`
			Msg      string `xml:"msg"`
			Paths    []struct {
				Action string `xml:"action,attr"`
				Kind   string `xml:"kind,attr"`
				Path   string `xml:",chardata"`
			} `xml:"paths>path"`
		} `xml:"logentry"`
	}
	if err := xml.Unmarshal([]byte(data), &doc); err != nil {
		return nil, err
	}
	out := make([]SVNLogEntry, 0, len(doc.Entries))
	for _, e := range doc.Entries {
		paths := make([]SVNLogPath, 0, len(e.Paths))
		for _, p := range e.Paths {
			paths = append(paths, SVNLogPath{
				Action: strings.TrimSpace(p.Action),
				Kind:   strings.TrimSpace(p.Kind),
				Path:   strings.TrimSpace(p.Path),
			})
		}
		out = append(out, SVNLogEntry{
			Revision: strings.TrimSpace(e.Revision),
			Author:   strings.TrimSpace(e.Author),
			Date:     strings.TrimSpace(e.Date),
			Message:  strings.TrimSpace(e.Msg),
			Paths:    paths,
		})
	}
	return out, nil
}

func ParseSVNBlameXML(data string, fileContent string) ([]SVNBlameLine, error) {
	var doc struct {
		Targets []struct {
			Entries []struct {
				LineNumber int `xml:"line-number,attr"`
				Commit     struct {
					Revision string `xml:"revision,attr"`
					Author   string `xml:"author"`
					Date     string `xml:"date"`
				} `xml:"commit"`
			} `xml:"entry"`
		} `xml:"target"`
	}
	if err := xml.Unmarshal([]byte(data), &doc); err != nil {
		return nil, err
	}
	contentLines := strings.Split(strings.ReplaceAll(fileContent, "\r\n", "\n"), "\n")
	var out []SVNBlameLine
	for _, target := range doc.Targets {
		for _, entry := range target.Entries {
			text := ""
			if entry.LineNumber > 0 && entry.LineNumber <= len(contentLines) {
				text = contentLines[entry.LineNumber-1]
			}
			out = append(out, SVNBlameLine{
				Line:     entry.LineNumber,
				Revision: strings.TrimSpace(entry.Commit.Revision),
				Author:   strings.TrimSpace(entry.Commit.Author),
				Date:     strings.TrimSpace(entry.Commit.Date),
				Content:  text,
			})
		}
	}
	return out, nil
}

func ParseSVNListXML(data string) ([]SVNRepoEntry, error) {
	var doc struct {
		Lists []struct {
			Entries []struct {
				Kind   string `xml:"kind,attr"`
				Name   string `xml:"name"`
				Size   int64  `xml:"size"`
				Commit struct {
					Revision string `xml:"revision,attr"`
					Author   string `xml:"author"`
					Date     string `xml:"date"`
				} `xml:"commit"`
			} `xml:"entry"`
		} `xml:"list"`
	}
	if err := xml.Unmarshal([]byte(data), &doc); err != nil {
		return nil, err
	}
	var out []SVNRepoEntry
	for _, list := range doc.Lists {
		for _, e := range list.Entries {
			out = append(out, SVNRepoEntry{
				Name:     strings.TrimSpace(e.Name),
				Kind:     strings.TrimSpace(e.Kind),
				Size:     e.Size,
				Revision: strings.TrimSpace(e.Commit.Revision),
				Author:   strings.TrimSpace(e.Commit.Author),
				Date:     strings.TrimSpace(e.Commit.Date),
			})
		}
	}
	return out, nil
}

func ParseSVNPropertiesXML(data string) (map[string]string, error) {
	var doc struct {
		Targets []struct {
			Properties []struct {
				Name  string `xml:"name,attr"`
				Value string `xml:",chardata"`
			} `xml:"property"`
		} `xml:"target"`
	}
	if err := xml.Unmarshal([]byte(data), &doc); err != nil {
		return nil, err
	}
	props := make(map[string]string)
	for _, target := range doc.Targets {
		for _, prop := range target.Properties {
			props[strings.TrimSpace(prop.Name)] = strings.TrimRight(prop.Value, "\r\n")
		}
	}
	return props, nil
}

func ParseSVNMergeRevisions(output string) []string {
	var revs []string
	for line := range strings.SplitSeq(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "r")
		if _, err := strconv.Atoi(trimmed); err == nil {
			revs = append(revs, trimmed)
		}
	}
	return revs
}

// --- Folder SVN Operations ---

func (f *Folder) SVNInfo(ctx context.Context) (SVNInfo, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return SVNInfo{}, err
	}
	out, err := f.svn(ctx, false, "info", "--xml")
	if err != nil {
		return SVNInfo{}, err
	}
	return ParseSVNInfoXML(out)
}

func (f *Folder) SVNStatus(ctx context.Context) ([]SVNChange, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return nil, err
	}
	out, err := f.svn(ctx, false, "status", "--xml")
	if err != nil {
		return nil, err
	}
	return ParseSVNStatusXML(out)
}

func validSVNRevision(rev string) bool {
	if rev == "" {
		return true
	}
	switch strings.ToUpper(rev) {
	case "HEAD", "BASE", "COMMITTED", "PREV":
		return true
	}
	if strings.HasPrefix(rev, "{") && strings.HasSuffix(rev, "}") {
		return !strings.ContainsAny(rev, "\x00\r\n")
	}
	if a, b, ok := strings.Cut(rev, ":"); ok {
		return validSVNRevision(a) && validSVNRevision(b)
	}
	_, err := strconv.Atoi(strings.TrimPrefix(rev, "r"))
	return err == nil
}

func validSVNDepth(depth string) bool {
	switch depth {
	case "", "empty", "files", "immediates", "infinity":
		return true
	default:
		return false
	}
}

func validSVNRelativeTarget(path string) bool {
	if path == "" {
		return true
	}
	if strings.HasPrefix(path, "-") || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	if path == "." {
		return true
	}
	return filepath.IsLocal(filepath.Clean(path))
}

func validSVNURL(raw string) bool {
	u := strings.TrimSpace(raw)
	if u == "" || strings.HasPrefix(u, "-") || strings.ContainsAny(u, " \t\r\n\x00") {
		return false
	}
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "svn://") || strings.HasPrefix(lower, "svn+ssh://") ||
		strings.HasPrefix(lower, "file://")
}

func (f *Folder) SVNUpdate(ctx context.Context, opts SVNUpdateOptions) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	rev := strings.TrimSpace(opts.Revision)
	depth := strings.TrimSpace(opts.Depth)
	if !validSVNRevision(rev) || !validSVNDepth(depth) {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	args := []string{"update"}
	if rev != "" {
		args = append(args, "-r", rev)
	}
	if depth != "" {
		args = append(args, "--set-depth", depth)
	}
	return f.svn(ctx, true, args...)
}

func (f *Folder) SVNCommit(ctx context.Context, paths []string, message string) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		return "", fs.ErrInvalid
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !validSVNRelativeTarget(p) {
			return "", fs.ErrInvalid
		}
		cleanPaths = append(cleanPaths, filepath.ToSlash(p))
	}
	if len(cleanPaths) == 0 {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	args := []string{"commit", "-m", msg, "--"}
	args = append(args, cleanPaths...)
	return f.svn(ctx, true, args...)
}

func (f *Folder) SVNRevert(ctx context.Context, paths []string) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !validSVNRelativeTarget(p) {
			return "", fs.ErrInvalid
		}
		cleanPaths = append(cleanPaths, filepath.ToSlash(p))
	}
	if len(cleanPaths) == 0 {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	args := []string{"revert", "--"}
	args = append(args, cleanPaths...)
	return f.svn(ctx, true, args...)
}

func (f *Folder) SVNDiff(ctx context.Context, target, revRange string) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	target = strings.TrimSpace(target)
	revRange = strings.TrimSpace(revRange)
	if !validSVNRelativeTarget(target) || !validSVNRevision(revRange) {
		return "", fs.ErrInvalid
	}
	args := []string{"diff"}
	if revRange != "" {
		args = append(args, "-r", revRange)
	}
	if target != "" {
		args = append(args, "--", filepath.ToSlash(target))
	}
	return f.svn(ctx, false, args...)
}

func (f *Folder) SVNPropDiff(ctx context.Context, target string) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	target = strings.TrimSpace(target)
	if !validSVNRelativeTarget(target) {
		return "", fs.ErrInvalid
	}
	args := []string{"diff", "--properties-only"}
	if target != "" {
		args = append(args, "--", filepath.ToSlash(target))
	}
	return f.svn(ctx, false, args...)
}

func (f *Folder) SVNLog(ctx context.Context, target string, limit int) ([]SVNLogEntry, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return nil, err
	}
	target = strings.TrimSpace(target)
	if !validSVNRelativeTarget(target) {
		return nil, fs.ErrInvalid
	}
	if limit <= 0 {
		limit = 50
	}
	args := []string{"log", "--xml", "-v", "-l", strconv.Itoa(limit)}
	if target != "" {
		args = append(args, "--", filepath.ToSlash(target))
	}
	out, err := f.svn(ctx, false, args...)
	if err != nil {
		return nil, err
	}
	return ParseSVNLogXML(out)
}

func (f *Folder) SVNBlame(ctx context.Context, path string) ([]SVNBlameLine, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return nil, err
	}
	path = strings.TrimSpace(path)
	if path == "" || !validSVNRelativeTarget(path) {
		return nil, fs.ErrInvalid
	}
	out, err := f.svn(ctx, false, "blame", "--xml", "--", filepath.ToSlash(path))
	if err != nil {
		return nil, err
	}
	rawFile, _ := os.ReadFile(filepath.Join(f.Path, filepath.FromSlash(path)))
	return ParseSVNBlameXML(out, string(rawFile))
}

func (f *Folder) SVNMergeEligibleRevisions(ctx context.Context, sourceURL string) ([]string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return nil, err
	}
	if !validSVNURL(sourceURL) {
		return nil, fs.ErrInvalid
	}
	out, err := f.svn(ctx, false, "mergeinfo", "--show-revs", "eligible", strings.TrimSpace(sourceURL))
	if err != nil {
		return nil, err
	}
	return ParseSVNMergeRevisions(out), nil
}

func (f *Folder) SVNMerge(ctx context.Context, opts SVNMergeOptions) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	if !validSVNURL(opts.SourceURL) {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	args := []string{"merge"}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	for _, r := range opts.Revisions {
		rev := strings.TrimPrefix(strings.TrimSpace(r), "r")
		if rev == "" {
			continue
		}
		if _, err := strconv.Atoi(rev); err != nil {
			return "", fs.ErrInvalid
		}
		if opts.Reverse {
			args = append(args, "-c", "-"+rev)
		} else {
			args = append(args, "-c", rev)
		}
	}
	args = append(args, strings.TrimSpace(opts.SourceURL))
	return f.svn(ctx, true, args...)
}

func (f *Folder) SVNList(ctx context.Context, targetURL string) ([]SVNRepoEntry, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		if err := f.checkSVNWorkingCopy(); err != nil {
			return nil, err
		}
		out, err := f.svn(ctx, false, "list", "--xml")
		if err != nil {
			return nil, err
		}
		return ParseSVNListXML(out)
	}
	if !validSVNURL(targetURL) {
		return nil, fs.ErrInvalid
	}
	out, err := f.svn(ctx, false, "list", "--xml", targetURL)
	if err != nil {
		return nil, err
	}
	return ParseSVNListXML(out)
}

func (f *Folder) SVNExport(ctx context.Context, source, dest, revision string, force bool) (string, error) {
	source = strings.TrimSpace(source)
	dest = strings.TrimSpace(dest)
	revision = strings.TrimSpace(revision)
	if source == "" || dest == "" || strings.HasPrefix(dest, "-") || !validSVNRevision(revision) {
		return "", fs.ErrInvalid
	}
	if !validSVNURL(source) && !validSVNRelativeTarget(source) {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	args := []string{"export"}
	if revision != "" {
		args = append(args, "-r", revision)
	}
	if force {
		args = append(args, "--force")
	}
	args = append(args, source, dest)
	return f.svn(ctx, true, args...)
}

func (f *Folder) SVNPropGet(ctx context.Context, propName, target string) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	propName = strings.TrimSpace(propName)
	target = strings.TrimSpace(target)
	if propName == "" || strings.HasPrefix(propName, "-") || !validSVNRelativeTarget(target) {
		return "", fs.ErrInvalid
	}
	if target == "" {
		target = "."
	}
	out, err := f.svn(ctx, false, "propget", propName, "--", filepath.ToSlash(target))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\r\n"), nil
}

func (f *Folder) SVNPropList(ctx context.Context, target string) (map[string]string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return nil, err
	}
	target = strings.TrimSpace(target)
	if !validSVNRelativeTarget(target) {
		return nil, fs.ErrInvalid
	}
	if target == "" {
		target = "."
	}
	out, err := f.svn(ctx, false, "proplist", "-v", "--xml", "--", filepath.ToSlash(target))
	if err != nil {
		return nil, err
	}
	return ParseSVNPropertiesXML(out)
}

func (f *Folder) SVNSetIgnore(ctx context.Context, dir string, patterns []string) error {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "."
	}
	if !validSVNRelativeTarget(dir) {
		return fs.ErrInvalid
	}
	cleaned := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if len(cleaned) == 0 {
		_, err := f.svn(ctx, true, "propdel", "svn:ignore", "--", filepath.ToSlash(dir))
		return err
	}
	_, err := f.svn(ctx, true, "propset", "svn:ignore", strings.Join(cleaned, "\n"), "--", filepath.ToSlash(dir))
	return err
}

// SVNShelveChanges captures a unified diff of the selected paths and reverts
// them in the working copy, returning a self-contained SVNShelf snapshot.
func (f *Folder) SVNShelveChanges(ctx context.Context, name, message string, paths []string) (SVNShelf, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return SVNShelf{}, err
	}
	if err := f.RequireTrust(); err != nil {
		return SVNShelf{}, err
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !validSVNRelativeTarget(p) {
			return SVNShelf{}, fs.ErrInvalid
		}
		cleanPaths = append(cleanPaths, filepath.ToSlash(p))
	}
	if len(cleanPaths) == 0 {
		return SVNShelf{}, fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	diffArgs := append([]string{"diff", "--"}, cleanPaths...)
	patch, err := f.svn(ctx, false, diffArgs...)
	if err != nil {
		return SVNShelf{}, err
	}
	if strings.TrimSpace(patch) == "" {
		return SVNShelf{}, errors.New("no diff available to shelve")
	}
	revertArgs := append([]string{"revert", "--"}, cleanPaths...)
	if _, err := f.svn(ctx, true, revertArgs...); err != nil {
		return SVNShelf{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = "SVN Shelf " + time.Now().Format("2006-01-02 15:04")
	}
	return SVNShelf{
		ID:        strconv.FormatInt(time.Now().UnixNano(), 36),
		Name:      strings.TrimSpace(name),
		Message:   strings.TrimSpace(message),
		CreatedAt: time.Now(),
		Files:     slices.Clone(cleanPaths),
		Patch:     patch,
	}, nil
}

// SVNUnshelvePatch applies a previously shelved unified diff via `svn patch`.
func (f *Folder) SVNUnshelvePatch(ctx context.Context, patch string) (string, error) {
	if err := f.checkSVNWorkingCopy(); err != nil {
		return "", err
	}
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	if strings.TrimSpace(patch) == "" {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	tmp, err := os.CreateTemp("", "nativeidea-svn-shelf-*.patch")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.WriteString(patch); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return f.svn(ctx, true, "patch", tmpPath)
}
