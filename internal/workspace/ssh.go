package workspace

import (
	"strconv"
	"strings"
)

type SSHAuthentication string

const (
	SSHAuthenticationPassword SSHAuthentication = "password"
	SSHAuthenticationKeyPair  SSHAuthentication = "keyPair"
	SSHAuthenticationOpenSSH  SSHAuthentication = "openSsh"
)

type SSHConfiguration struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Host       string            `json:"host"`
	Port       int               `json:"port,omitempty"`
	User       string            `json:"user"`
	Auth       SSHAuthentication `json:"auth"`
	KeyFile    string            `json:"keyFile"`
	SaveSecret bool              `json:"saveSecret"`
}

// SSHProfileCredential carries a configured SSH profile and its secret to a
// single in-memory operation. Callers must resolve the secret through the
// platform credential store and must not persist this value.
type SSHProfileCredential struct {
	Configuration SSHConfiguration
	Secret        string
}

func DefaultSSHConfiguration() SSHConfiguration {
	return SSHConfiguration{Auth: SSHAuthenticationOpenSSH}
}

func CloneSSHConfigurations(configurations []SSHConfiguration) []SSHConfiguration {
	return append([]SSHConfiguration(nil), configurations...)
}

func NormalizeSSHConfigurations(configurations []SSHConfiguration) []SSHConfiguration {
	seen := make(map[string]struct{}, len(configurations))
	normalized := make([]SSHConfiguration, 0, len(configurations))
	for index, configuration := range configurations {
		configuration.ID = strings.TrimSpace(configuration.ID)
		if configuration.ID == "" {
			configuration.ID = "ssh-" + strconv.Itoa(index+1)
		}
		for {
			if _, exists := seen[configuration.ID]; !exists {
				break
			}
			configuration.ID += "_"
		}
		seen[configuration.ID] = struct{}{}
		configuration.Name = strings.TrimSpace(configuration.Name)
		configuration.Host = strings.TrimSpace(configuration.Host)
		configuration.User = strings.TrimSpace(configuration.User)
		configuration.KeyFile = strings.TrimSpace(configuration.KeyFile)
		if configuration.Port < 1 || configuration.Port > 65535 {
			configuration.Port = 0
		}
		switch configuration.Auth {
		case SSHAuthenticationPassword, SSHAuthenticationKeyPair, SSHAuthenticationOpenSSH:
		default:
			configuration.Auth = SSHAuthenticationOpenSSH
		}
		normalized = append(normalized, configuration)
	}
	return normalized
}

func SSHConfigurationLabel(configuration SSHConfiguration) string {
	host := strings.TrimSpace(configuration.Host)
	if host == "" {
		return configuration.Name
	}
	label := host
	if user := strings.TrimSpace(configuration.User); user != "" {
		label = user + "@" + label
	}
	if configuration.Port > 0 {
		label += ":" + strconv.Itoa(configuration.Port)
	}
	return label
}
