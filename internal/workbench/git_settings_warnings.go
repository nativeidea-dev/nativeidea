package workbench

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitLargeFileDefaultMB = 50
const gitLargeFileMaximumMB = 100_000
const gitMiB = 1024 * 1024

func gitWarnCRLFField(p *gitSettingsValues) *gitPreference[bool]       { return &p.WarnCRLF }
func gitWarnDetachedField(p *gitSettingsValues) *gitPreference[bool]   { return &p.WarnDetachedHead }
func gitWarnFileNamesField(p *gitSettingsValues) *gitPreference[bool]  { return &p.WarnBadFileNames }
func gitWarnLargeFilesField(p *gitSettingsValues) *gitPreference[bool] { return &p.WarnLargeFiles }
func gitLargeFileMBField(p *gitSettingsValues) *gitPreference[int]     { return &p.LargeFileMB }

func (d gitSettingsDraft) largeFileMB() int {
	return min(gitLargeFileMaximumMB, max(1, readGitPreference(d, gitLargeFileMBField, gitLargeFileDefaultMB)))
}

func (d gitSettingsDraft) commitWarnings() workspace.GitCommitWarningOptions {
	options := workspace.GitCommitWarningOptions{
		CRLF:         readGitPreference(d, gitWarnCRLFField, true),
		DetachedHead: readGitPreference(d, gitWarnDetachedField, true),
		FileNames:    readGitPreference(d, gitWarnFileNamesField, true),
	}
	if readGitPreference(d, gitWarnLargeFilesField, true) {
		options.LargeFileBytes = int64(d.largeFileMB()) * gitMiB
	}
	return options
}

func gitWarningSettings(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	check := func(id string, label func() string, field func(*gitSettingsValues) *gitPreference[bool]) core.Node {
		return settingsCheckbox(cx, "settings.git."+id, label,
			func() bool { return readGitPreference(d.git.Get(), field, true) },
			func(on bool) { changeGitPreference(d.git, field, true, on) })
	}
	big := tr.SettingsGitWarnLargeFiles
	limits := settingsInteger(cx, "settings.git.largeFileMB", big, 1, gitLargeFileMaximumMB,
		func() int { return d.git.Get().largeFileMB() },
		func(value int) { changeGitPreference(d.git, gitLargeFileMBField, gitLargeFileDefaultMB, value) },
		func() bool { return !readGitPreference(d.git.Get(), gitWarnLargeFilesField, true) })
	return core.Group{
		gitSettingsToggle(cx, tr.SettingsGitWarnCRLF, nil, check("warnCRLF", tr.SettingsGitWarnCRLF, gitWarnCRLFField)),
		gitSettingsToggle(cx, tr.SettingsGitWarnDetachedHead, nil, check("warnDetachedHead", tr.SettingsGitWarnDetachedHead, gitWarnDetachedField)),
		settingsSearchRow(cx, big, core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			check("warnLargeFiles", settingsLabelWithColon(cx, big), gitWarnLargeFilesField),
			limits, core.Text{ContentFunc: tr.SettingsGitMegabytes},
		}}),
		gitSettingsToggle(cx, tr.SettingsGitWarnBadFileNames, nil, check("warnBadFileNames", tr.SettingsGitWarnBadFileNames, gitWarnFileNamesField)),
	}
}

func gitCommitWarningMessages(tr locales.Messages, root string, warnings workspace.GitCommitWarnings) []string {
	var messages []string
	if warnings.Rebase {
		messages = append(messages, tr.GitCommitDuringRebase(filepath.Base(root)))
	} else if warnings.DetachedHead {
		messages = append(messages, tr.GitCommitDetached(filepath.Base(root)))
	}
	if warnings.FileName != "" {
		message := tr.GitCommitInvalidName(warnings.FileName)
		if warnings.ReservedName {
			message = tr.GitCommitReservedName(warnings.FileName)
		}
		messages = append(messages, message)
	}
	size := strconv.FormatInt(warnings.LargeFileBytes/gitMiB, 10)
	if warnings.LargeFileCount == 1 {
		messages = append(messages, tr.GitCommitLargeFile(filepath.Base(warnings.LargeFileName), size))
	} else if warnings.LargeFileCount > 1 {
		messages = append(messages, tr.GitCommitLargeFiles(strconv.Itoa(warnings.LargeFileCount), size))
	}
	if len(warnings.CRLF) > 0 {
		names := make([]string, 0, 5)
		for _, path := range warnings.CRLF[:min(len(warnings.CRLF), 5)] {
			names = append(names, filepath.Base(path))
		}
		display := strings.Join(names, ", ")
		if len(warnings.CRLF) > 5 {
			display += ", …"
		}
		message := tr.GitCommitCRLFFiles(strconv.Itoa(len(warnings.CRLF)), display)
		if len(warnings.CRLF) == 1 {
			message = tr.GitCommitCRLFFile(display)
		}
		messages = append(messages, message)
	}
	return messages
}
