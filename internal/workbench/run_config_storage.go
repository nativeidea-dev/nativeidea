package workbench

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const sharedRunConfigDirectory = ".nativeidea"
const sharedRunConfigName = "run.json"

type sharedRunConfigFile struct {
	document *workspace.Document
	err      error
}

func sharedRunConfigs(items []goRunConfig) []goRunConfig {
	return slices.DeleteFunc(slices.Clone(items), func(config goRunConfig) bool { return !config.Shared })
}

func sharedRunConfigsChanged(before, after []goRunConfig) bool {
	return !reflect.DeepEqual(sharedRunConfigs(before), sharedRunConfigs(after))
}

func readSharedRunConfigs(root *workspace.Folder) (*sharedRunConfigFile, []goRunConfig) {
	path := filepath.Join(sharedRunConfigDirectory, sharedRunConfigName)
	doc, err := root.OpenDocument(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &sharedRunConfigFile{}, nil
	}
	state := &sharedRunConfigFile{document: doc, err: err}
	if err != nil {
		return state, nil
	}
	var items []goRunConfig
	if doc.ReadOnly {
		state.err = workspace.ErrReadOnly
	} else {
		state.err = json.Unmarshal([]byte(doc.Text), &items)
	}
	if state.err != nil {
		return state, nil
	}
	seen := make(map[string]bool)
	for _, config := range items {
		if config.ID == "" || seen[config.ID] || runConfigInvalid(config) ||
			config.Task.Kind > workspace.GoBuild {
			state.err = fs.ErrInvalid
			return state, nil
		}
		seen[config.ID] = true
	}
	for i := range items {
		items[i].Shared, items[i].Custom = true, true
	}
	return state, items
}

func (w *workbench) loadSharedRunConfigs(cx *core.Scope, tree *projectTree) {
	if tree.executions.shared.GetUntracked() != nil {
		return
	}
	go func() {
		state, shared := readSharedRunConfigs(tree.root)
		cx.Post(func() {
			if w.project.Get() != tree || tree.executions.shared.GetUntracked() != nil {
				return
			}
			tree.executions.shared.Set(state)
			if state.err != nil {
				return
			}
			configs := w.runConfigs(tree)
			if len(shared) == 0 && len(sharedRunConfigs(configs.Items)) == 0 {
				return
			}
			var active string
			if configs.Selected >= 0 {
				active = configs.Items[configs.Selected].ID
			}
			for i, existing := range configs.Items {
				if match := slices.IndexFunc(shared, func(c goRunConfig) bool { return c.ID == existing.ID }); match >= 0 {
					configs.Items[i] = shared[match]
					configs.Items[i].Pinned = existing.Pinned
					shared = slices.Delete(shared, match, match+1)
				} else if existing.Shared {
					configs.Items[i] = goRunConfig{}
				}
			}
			configs.Items = append(slices.DeleteFunc(configs.Items, func(c goRunConfig) bool { return c.ID == "" }), shared...)
			for _, c := range configs.Items {
				if c.Folder != "" && !slices.Contains(configs.Folders, c.Folder) {
					configs.Folders = append(slices.Clone(configs.Folders), c.Folder)
				}
			}
			configs.Selected = max(0, slices.IndexFunc(configs.Items, func(c goRunConfig) bool { return c.ID == active }))
			w.storeRunConfigs(tree, configs)
		})
	}()
}

func (w *workbench) saveSharedRunConfigs(cx *core.Scope, tree *projectTree, configs []goRunConfig, receive func(error)) {
	previous := tree.executions.shared.GetUntracked()
	items := sharedRunConfigs(configs)
	go func() {
		document, err := writeSharedRunConfigs(tree.root, previous, items)
		cx.Post(func() {
			if err == nil {
				tree.executions.shared.Set(&sharedRunConfigFile{document: document})
			}
			receive(err)
		})
	}()
}

func writeSharedRunConfigs(root *workspace.Folder, previous *sharedRunConfigFile, configs []goRunConfig) (*workspace.Document, error) {
	if err := root.RequireTrust(); err != nil {
		return nil, err
	}
	if previous == nil {
		previous, _ = readSharedRunConfigs(root)
	}
	if previous.err != nil {
		return nil, previous.err
	}
	if previous.document == nil && len(configs) == 0 {
		return nil, nil
	}
	for i := range configs {
		configs[i].Pinned = false
	}
	if configs == nil {
		configs = []goRunConfig{}
	}
	data, err := json.MarshalIndent(configs, "", "  ")
	if err != nil {
		return nil, err
	}
	content := string(data) + "\n"
	if previous.document != nil {
		return previous.document.Save(content)
	}
	if _, err = root.CreateEntry(".", sharedRunConfigDirectory, true); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	path, err := root.CreateTextFile(sharedRunConfigDirectory, sharedRunConfigName, content, 0644)
	if err != nil {
		return nil, err
	}
	return root.OpenDocument(path)
}
