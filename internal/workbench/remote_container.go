package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const openDevContainerID = "remote.openDevContainer"

func (w *workbench) openDevContainerFromWelcome() {
	if w.remoteConnectCancel != nil || w.confirming || w.closing.Get() {
		return
	}
	tr := locales.For(w.cx)
	w.cx.PickDirectories(core.PickDirectoriesOptions{
		Title: tr.WelcomeOpenDevContainer(),
	}, func(dirs []core.Directory, err error) {
		if err != nil || len(dirs) == 0 {
			return
		}
		w.openDevContainerFolder(dirs[0].Path)
	})
}

func (w *workbench) openDevContainerFolder(dir string) {
	if _, err := workspace.FindDevContainerConfig(dir); err != nil {
		w.reportFolderError(err.Error())
		return
	}
	preferences := w.remoteDevelopment.Get()
	preferences.HostKind = remoteDevelopmentDevContainer
	preferences.ProjectPath = filepath.Clean(dir)
	w.connectRemoteProjectWithPreferences(preferences)
}

func resolveDevContainerProjectFolder(value string) (*workspace.Folder, string, string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, "", "", errors.New("local dev container project directory is empty")
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return nil, "", "", errors.New("local dev container project directory is invalid")
	}
	if value == "~" || strings.HasPrefix(value, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", "", err
		}
		if value == "~" {
			value = home
		} else {
			value = filepath.Join(home, strings.TrimPrefix(value, "~/"))
		}
	} else if strings.HasPrefix(value, "~") {
		return nil, "", "", errors.New("local dev container path supports only ~ and ~/ paths")
	}
	if !filepath.IsAbs(value) {
		return nil, "", "", errors.New("local dev container project directory must be absolute")
	}
	folder, err := workspace.OpenFolder(value)
	if err != nil {
		return nil, "", "", err
	}
	canonical, err := folder.CanonicalPath()
	if err != nil {
		return nil, "", "", err
	}
	return folder, filepath.Clean(value), canonical, nil
}

func remoteDevContainerIdentity(localPath, config string) string {
	identity := "devcontainer://" + filepath.Clean(localPath)
	if config != "" {
		identity += ":" + filepath.ToSlash(filepath.Clean(config))
	}
	return identity
}
