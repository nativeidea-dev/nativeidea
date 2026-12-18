package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const deploymentFTPPasswordPrefix = "deployment-ftp-password"

type deploymentCredentialSnapshot struct {
	Global            workspace.DeploymentSettings
	SSHConfigurations []workspace.SSHConfiguration
}

func (w *workbench) deploymentCredentialSnapshot() deploymentCredentialSnapshot {
	state := workspace.CloneDeploymentSettingsState(w.deployment.Get())
	return deploymentCredentialSnapshot{
		Global:            state.Global,
		SSHConfigurations: workspace.CloneSSHConfigurations(w.sshConfigurations.Get()),
	}
}

func deploymentFTPPasswordAccount(projectRoot, serverID string) string {
	scope := "global"
	if projectRoot != "" {
		digest := sha256.Sum256([]byte(projectRoot))
		scope = hex.EncodeToString(digest[:8])
	}
	return fmt.Sprintf("%s:%s:%s", deploymentFTPPasswordPrefix, scope, serverID)
}

func hasDeploymentFTPServers(draft deploymentSettingsDraft) bool {
	if hasDeploymentFTPServersInSettings(draft.Global) {
		return true
	}
	return draft.ProjectOverride && hasDeploymentFTPServersInSettings(draft.Project)
}

func hasDeploymentFTPServersInSettings(settings workspace.DeploymentSettings) bool {
	for _, server := range settings.Servers {
		if server.Kind == workspace.DeploymentFTP || server.Kind == workspace.DeploymentFTPS {
			return true
		}
	}
	return false
}

func loadFTPPasswords(secrets core.Secrets, settings workspace.DeploymentSettings, projectRoot string, fallback workspace.DeploymentSettings, allowUnavailable bool) (workspace.DeploymentSettings, error) {
	settings = workspace.CloneDeploymentSettings(settings)
	for index := range settings.Servers {
		server := &settings.Servers[index]
		if server.Kind != workspace.DeploymentFTP && server.Kind != workspace.DeploymentFTPS {
			continue
		}
		account := deploymentFTPPasswordAccount(projectRoot, server.ID)
		password, found, err := secrets.Get(account)
		if errors.Is(err, core.ErrSecretsUnavailable) && allowUnavailable {
			err = nil
		}
		if err != nil {
			return settings, err
		}
		if found {
			server.FTP.Password = password
			continue
		}
		if projectRoot != "" {
			password, found, err = secrets.Get(deploymentFTPPasswordAccount("", server.ID))
			if errors.Is(err, core.ErrSecretsUnavailable) && allowUnavailable {
				err = nil
			}
			if err != nil {
				return settings, err
			}
			if found {
				server.FTP.Password = password
				continue
			}
		}
		for _, inherited := range fallback.Servers {
			if inherited.ID == server.ID && (inherited.Kind == workspace.DeploymentFTP || inherited.Kind == workspace.DeploymentFTPS) {
				server.FTP.Password = inherited.FTP.Password
				break
			}
		}
	}
	return settings, nil
}

func loadDeploymentDraftFTPPasswords(secrets core.Secrets, draft deploymentSettingsDraft, projectRoot string, allowUnavailable bool) (deploymentSettingsDraft, error) {
	global, err := loadFTPPasswords(secrets, draft.Global, "", workspace.DeploymentSettings{}, allowUnavailable)
	if err != nil {
		return draft, err
	}
	draft.Global = global
	if !draft.ProjectOverride || projectRoot == "" {
		draft.Project = workspace.CloneDeploymentSettings(global)
		return draft, nil
	}
	draft.Project, err = loadFTPPasswords(secrets, draft.Project, projectRoot, global, allowUnavailable)
	return draft, err
}

func deploymentDraftFTPPasswords(draft deploymentSettingsDraft, projectRoot string) map[string]string {
	values := make(map[string]string)
	add := func(settings workspace.DeploymentSettings, root string) {
		for _, server := range settings.Servers {
			if server.Kind != workspace.DeploymentFTP && server.Kind != workspace.DeploymentFTPS || server.FTP.Password == "" {
				continue
			}
			values[deploymentFTPPasswordAccount(root, server.ID)] = server.FTP.Password
		}
	}
	add(draft.Global, "")
	if draft.ProjectOverride && projectRoot != "" {
		add(draft.Project, projectRoot)
	}
	return values
}

func deploymentFTPServerByID(settings workspace.DeploymentSettings, id string) (workspace.DeploymentServer, bool) {
	for _, server := range settings.Servers {
		if server.ID == id {
			return server, true
		}
	}
	return workspace.DeploymentServer{}, false
}

func persistDeploymentFTPPasswords(secrets core.Secrets, previous, next map[string]string) error {
	for account, value := range next {
		old, existed := previous[account]
		if existed && old == value {
			continue
		}
		if err := secrets.Set(account, value); err != nil {
			return err
		}
	}
	for account := range previous {
		if _, exists := next[account]; !exists {
			if err := secrets.Delete(account); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyDeploymentFTPPasswords(destination *workspace.DeploymentSettings, source workspace.DeploymentSettings) {
	passwords := make(map[string]string)
	for _, server := range source.Servers {
		if server.Kind == workspace.DeploymentFTP || server.Kind == workspace.DeploymentFTPS {
			passwords[server.ID] = server.FTP.Password
		}
	}
	for index := range destination.Servers {
		if password, exists := passwords[destination.Servers[index].ID]; exists {
			destination.Servers[index].FTP.Password = password
		}
	}
}

func mergeLoadedDeploymentDraftFTPPasswords(current, initial, loaded deploymentSettingsDraft) deploymentSettingsDraft {
	merge := func(destination *workspace.DeploymentSettings, before, source workspace.DeploymentSettings) {
		initialPasswords := make(map[string]string, len(before.Servers))
		loadedPasswords := make(map[string]string, len(source.Servers))
		for _, server := range before.Servers {
			initialPasswords[server.ID] = server.FTP.Password
		}
		for _, server := range source.Servers {
			loadedPasswords[server.ID] = server.FTP.Password
		}
		for index := range destination.Servers {
			server := &destination.Servers[index]
			if server.Kind != workspace.DeploymentFTP && server.Kind != workspace.DeploymentFTPS {
				continue
			}
			beforePassword, existed := initialPasswords[server.ID]
			loadedPassword, hasLoadedValue := loadedPasswords[server.ID]
			if existed && hasLoadedValue && server.FTP.Password == beforePassword {
				server.FTP.Password = loadedPassword
			}
		}
	}
	current = cloneDeploymentSettingsDraft(current)
	merge(&current.Global, initial.Global, loaded.Global)
	merge(&current.Project, initial.Project, loaded.Project)
	return current
}

func clearDeploymentFTPPasswords(settings *workspace.DeploymentSettings) {
	for index := range settings.Servers {
		settings.Servers[index].FTP.Password = ""
	}
}

func clearDeploymentStateFTPPasswords(state *workspace.DeploymentSettingsState) {
	clearDeploymentFTPPasswords(&state.Global)
	for root, settings := range state.Projects {
		clearDeploymentFTPPasswords(&settings)
		state.Projects[root] = settings
	}
}

func (w *workbench) deploymentSettingsWithSecrets(secrets core.Secrets, ctx context.Context, settings workspace.DeploymentSettings, projectRoot string, snapshot deploymentCredentialSnapshot) (workspace.DeploymentSettings, error) {
	if err := ctx.Err(); err != nil {
		return settings, err
	}
	global, err := loadFTPPasswords(secrets, snapshot.Global, "", workspace.DeploymentSettings{}, false)
	if err != nil {
		return settings, err
	}
	settings, err = loadFTPPasswords(secrets, settings, projectRoot, global, true)
	if err != nil {
		return settings, err
	}
	return loadDeploymentSSHProfiles(secrets, ctx, settings, snapshot.SSHConfigurations)
}

func loadDeploymentSSHProfiles(secrets core.Secrets, ctx context.Context, settings workspace.DeploymentSettings, configurations []workspace.SSHConfiguration) (workspace.DeploymentSettings, error) {
	settings = workspace.CloneDeploymentSettings(settings)
	profiles := workspace.NormalizeSSHConfigurations(configurations)
	for index := range settings.Servers {
		if err := ctx.Err(); err != nil {
			return settings, err
		}
		server := &settings.Servers[index]
		if server.Kind != workspace.DeploymentSFTP || server.SSHProfileID == "" {
			continue
		}
		profileIndex := slices.IndexFunc(profiles, func(profile workspace.SSHConfiguration) bool { return profile.ID == server.SSHProfileID })
		if profileIndex < 0 {
			return settings, fmt.Errorf("SSH profile %q is no longer configured", server.SSHProfileID)
		}
		configuration := profiles[profileIndex]
		secret := ""
		if configuration.Auth != workspace.SSHAuthenticationOpenSSH {
			var found bool
			var err error
			secret, found, err = secrets.Get(sshSecretAccount(configuration.ID, configuration.Auth))
			if err != nil {
				return settings, err
			}
			if !found {
				name := sshConfigurationName(configuration)
				return settings, fmt.Errorf("SSH profile %q has no saved credential", name)
			}
		}
		server.SSHProfile = &workspace.SSHProfileCredential{Configuration: configuration, Secret: secret}
	}
	return settings, nil
}
