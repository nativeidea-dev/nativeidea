package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kayrus/putty"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

const sshConnectionTimeout = 15 * time.Second

var knownHostsWrite sync.Mutex

type SSHConnectionError struct {
	Kind        string
	Message     string
	Trustable   bool
	Address     string
	Fingerprint string
}

func (e *SSHConnectionError) Error() string { return e.Message }

func SSHTestConnection(ctx context.Context, configuration SSHConfiguration, secret string) (string, error) {
	return testSSHConnection(ctx, configuration, secret, false, "")
}

func SSHTrustHostAndRetry(ctx context.Context, configuration SSHConfiguration, secret, expectedFingerprint string) (string, error) {
	return testSSHConnection(ctx, configuration, secret, true, expectedFingerprint)
}

func testSSHConnection(ctx context.Context, configuration SSHConfiguration, secret string, trustUnknown bool, expectedFingerprint string) (string, error) {
	connection, err := connectSSH(ctx, configuration, secret, trustUnknown, expectedFingerprint)
	if err != nil {
		return "", err
	}
	defer connection.Close()
	return fmt.Sprintf("SSH connection established to %s", connection.address), nil
}

// SSHConnection owns an authenticated SSH connection and any ProxyJump
// connections used to reach it. Call Close when the remote session is done.
type SSHConnection struct {
	clients []*ssh.Client
	client  *ssh.Client
	address string
	close   sync.Once
	err     error
}

// ConnectSSH opens an authenticated connection using the configured SSH
// profile. Unknown host keys must be explicitly trusted with
// SSHTrustHostAndRetry before this function succeeds.
func ConnectSSH(ctx context.Context, configuration SSHConfiguration, secret string) (*SSHConnection, error) {
	return connectSSH(ctx, configuration, secret, false, "")
}

// ConnectSSHTrustHostAndRetry opens an authenticated connection after the
// caller has explicitly accepted the host key fingerprint returned by a
// previous ConnectSSH call.
func ConnectSSHTrustHostAndRetry(ctx context.Context, configuration SSHConfiguration, secret, expectedFingerprint string) (*SSHConnection, error) {
	return connectSSH(ctx, configuration, secret, true, expectedFingerprint)
}

// NewSession opens an SSH session on the authenticated connection.
func (c *SSHConnection) NewSession() (*ssh.Session, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("SSH connection is closed")
	}
	return c.client.NewSession()
}

// DialContext opens a network connection through the authenticated SSH
// connection (such as a direct-tcpip forwarding channel to remoteHost:remotePort).
func (c *SSHConnection) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("SSH connection is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return c.client.DialContext(ctx, network, address)
}

// Close releases the authenticated connection and its ProxyJump connections.
func (c *SSHConnection) Close() error {
	if c == nil {
		return nil
	}
	c.close.Do(func() {
		for index := len(c.clients) - 1; index >= 0; index-- {
			if err := c.clients[index].Close(); err != nil && c.err == nil {
				c.err = err
			}
		}
	})
	return c.err
}

func connectSSH(ctx context.Context, configuration SSHConfiguration, secret string, trustUnknown bool, expectedFingerprint string) (*SSHConnection, error) {
	configuration = NormalizeSSHConfigurations([]SSHConfiguration{configuration})[0]
	resolved, err := resolveSSHConnection(configuration)
	if err != nil {
		return nil, err
	}
	if resolved.host == "" {
		return nil, errors.New("SSH host is required")
	}
	if strings.HasPrefix(resolved.host, "-") || strings.ContainsAny(resolved.host, "\r\n\t ") {
		return nil, errors.New("SSH host must be a host name or OpenSSH alias")
	}
	if resolved.user == "" {
		return nil, errors.New("SSH user name is required")
	}
	connectionContext, cancel := context.WithTimeout(ctx, sshConnectionTimeout)
	defer cancel()
	hops := append(resolved.proxyJump, resolved)
	clients := make([]*ssh.Client, 0, len(hops))
	connected := false
	defer func() {
		if !connected {
			for index := len(clients) - 1; index >= 0; index-- {
				_ = clients[index].Close()
			}
		}
	}()

	var previous *ssh.Client
	for _, hop := range hops {
		if hop.user == "" {
			return nil, fmt.Errorf("SSH user name is required for %s", hop.host)
		}
		methods, closeAuth, authErr := sshAuthenticationMethods(hop.configuration, hop, secret)
		if authErr != nil {
			return nil, authErr
		}
		address := net.JoinHostPort(hop.host, strconv.Itoa(hop.port))
		var connection net.Conn
		if previous == nil {
			connection, err = (&net.Dialer{}).DialContext(connectionContext, "tcp", address)
		} else {
			stopClosing := context.AfterFunc(connectionContext, func() { _ = previous.Close() })
			connection, err = previous.Dial("tcp", address)
			stopClosing()
		}
		if err != nil {
			closeAuth()
			return nil, fmt.Errorf("SSH connection to %s failed: %w", address, err)
		}
		if deadline, ok := connectionContext.Deadline(); ok {
			_ = connection.SetDeadline(deadline)
		}
		stopClosing := context.AfterFunc(connectionContext, func() { _ = connection.Close() })

		callback, callbackErr := sshHostKeyCallback(address, trustUnknown, expectedFingerprint)
		if callbackErr != nil {
			closeAuth()
			stopClosing()
			_ = connection.Close()
			return nil, callbackErr
		}
		connectionConfig := &ssh.ClientConfig{
			User:            hop.user,
			Auth:            methods,
			HostKeyCallback: callback,
			Timeout:         sshConnectionTimeout,
		}
		clientConn, channels, requests, connectErr := ssh.NewClientConn(connection, address, connectionConfig)
		closeAuth()
		stopClosing()
		if connectErr != nil {
			_ = connection.Close()
			return nil, connectErr
		}
		if err := connection.SetDeadline(time.Time{}); err != nil {
			_ = clientConn.Close()
			return nil, fmt.Errorf("clear SSH connection deadline: %w", err)
		}
		client := ssh.NewClient(clientConn, channels, requests)
		clients = append(clients, client)
		previous = client
	}
	connected = true
	return &SSHConnection{clients: clients, client: previous,
		address: net.JoinHostPort(resolved.host, strconv.Itoa(resolved.port))}, nil
}

type resolvedSSHConnection struct {
	host          string
	port          int
	user          string
	identityFiles []string
	proxyJump     []resolvedSSHConnection
	configuration SSHConfiguration
}

func resolveSSHConnection(configuration SSHConfiguration) (resolvedSSHConnection, error) {
	return resolveSSHConnectionDepth(configuration, make(map[string]bool), 0)
}

func resolveSSHConnectionDepth(configuration SSHConfiguration, seen map[string]bool, depth int) (resolvedSSHConnection, error) {
	if depth > 8 {
		return resolvedSSHConnection{}, errors.New("SSH ProxyJump chain exceeds 8 hosts")
	}
	resolved := resolvedSSHConnection{host: configuration.Host, port: configuration.Port, user: configuration.User}
	if resolved.port == 0 {
		resolved.port = 22
	}
	if configuration.Auth != SSHAuthenticationOpenSSH {
		resolved.configuration = configuration
		return resolved, nil
	}
	resolvedConfig, err := readOpenSSHConfig(configuration.Host)
	if err != nil {
		return resolvedSSHConnection{}, err
	}
	if resolvedConfig.hostName != "" {
		resolved.host = resolvedConfig.hostName
	}
	if resolvedConfig.port > 0 && configuration.Port == 0 {
		resolved.port = resolvedConfig.port
	}
	if resolved.user == "" {
		resolved.user = resolvedConfig.user
	}
	resolved.identityFiles = resolvedConfig.identityFiles
	if at := strings.LastIndex(resolved.host, "@"); at >= 0 {
		if resolved.user == "" {
			resolved.user = resolved.host[:at]
		}
		resolved.host = resolved.host[at+1:]
	}
	resolved.configuration = configuration
	if resolvedConfig.proxyJump == "" || strings.EqualFold(resolvedConfig.proxyJump, "none") {
		return resolved, nil
	}
	for _, target := range strings.Split(resolvedConfig.proxyJump, ",") {
		jump, err := parseSSHJumpTarget(target, resolved.host, resolved.port)
		if err != nil {
			return resolvedSSHConnection{}, err
		}
		if seen[jump.Host] {
			return resolvedSSHConnection{}, fmt.Errorf("SSH ProxyJump contains a cycle at %q", jump.Host)
		}
		seen[jump.Host] = true
		jumpConfiguration := SSHConfiguration{Host: jump.Host, User: jump.User, Port: jump.Port, Auth: SSHAuthenticationOpenSSH}
		resolvedJump, err := resolveSSHConnectionDepth(jumpConfiguration, seen, depth+1)
		delete(seen, jump.Host)
		if err != nil {
			return resolvedSSHConnection{}, err
		}
		resolved.proxyJump = append(resolved.proxyJump, resolvedJump.proxyJump...)
		resolvedJump.proxyJump = nil
		resolved.proxyJump = append(resolved.proxyJump, resolvedJump)
	}
	return resolved, nil
}

type sshJumpTarget struct {
	Host string
	User string
	Port int
}

func parseSSHJumpTarget(target, destinationHost string, destinationPort int) (sshJumpTarget, error) {
	target = strings.TrimSpace(strings.ReplaceAll(target, "%h", destinationHost))
	target = strings.ReplaceAll(target, "%p", strconv.Itoa(destinationPort))
	if target == "" {
		return sshJumpTarget{}, errors.New("SSH ProxyJump contains an empty host")
	}
	user, hostAndPort, _ := strings.Cut(target, "@")
	if hostAndPort == "" {
		hostAndPort = user
		user = ""
	}
	host := hostAndPort
	port := 0
	if strings.HasPrefix(hostAndPort, "[") {
		parsedHost, parsedPort, err := net.SplitHostPort(hostAndPort)
		if err == nil {
			host = parsedHost
			value, parseErr := strconv.Atoi(parsedPort)
			if parseErr != nil || value < 1 || value > 65535 {
				return sshJumpTarget{}, fmt.Errorf("invalid SSH ProxyJump port %q", parsedPort)
			}
			port = value
		} else if strings.HasSuffix(hostAndPort, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(hostAndPort, "["), "]")
		} else {
			return sshJumpTarget{}, fmt.Errorf("invalid SSH ProxyJump host %q", hostAndPort)
		}
	} else if strings.Count(hostAndPort, ":") == 1 {
		var portText string
		host, portText, _ = strings.Cut(hostAndPort, ":")
		value, err := strconv.Atoi(portText)
		if err != nil || value < 1 || value > 65535 {
			return sshJumpTarget{}, fmt.Errorf("invalid SSH ProxyJump port %q", portText)
		}
		port = value
	}
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, "\r\n\t ") {
		return sshJumpTarget{}, fmt.Errorf("invalid SSH ProxyJump host %q", host)
	}
	return sshJumpTarget{Host: host, User: user, Port: port}, nil
}

type openSSHConfig struct {
	hostName      string
	user          string
	port          int
	identityFiles []string
	proxyJump     string
}

func readOpenSSHConfig(host string) (openSSHConfig, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return openSSHConfig{}, err
	}
	path := filepath.Join(home, ".ssh", "config")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return openSSHConfig{}, nil
	}
	if err != nil {
		return openSSHConfig{}, fmt.Errorf("read SSH config: %w", err)
	}
	defer file.Close()

	var config openSSHConfig
	active := false
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, " ")
		if !found {
			key, value, found = strings.Cut(line, "\t")
		}
		if !found {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if key == "host" {
			active = sshHostPatternMatches(host, strings.Fields(value))
			continue
		}
		if !active || value == "" {
			continue
		}
		value = strings.Trim(value, "\"'")
		switch key {
		case "hostname":
			if config.hostName == "" {
				config.hostName = value
			}
		case "user":
			if config.user == "" {
				config.user = value
			}
		case "port":
			if config.port == 0 {
				if port, err := strconv.Atoi(value); err == nil && port > 0 && port <= 65535 {
					config.port = port
				}
			}
		case "identityfile":
			if path := expandSSHPath(value, home); path != "" {
				config.identityFiles = append(config.identityFiles, path)
			}
		case "proxyjump":
			if config.proxyJump == "" {
				config.proxyJump = value
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return openSSHConfig{}, fmt.Errorf("read SSH config: %w", err)
	}
	return config, nil
}

func sshHostPatternMatches(host string, patterns []string) bool {
	matched := false
	for _, pattern := range patterns {
		negated := strings.HasPrefix(pattern, "!")
		pattern = strings.TrimPrefix(pattern, "!")
		matches, err := filepath.Match(pattern, host)
		if err != nil || !matches {
			continue
		}
		if negated {
			return false
		}
		matched = true
	}
	return matched
}

func expandSSHPath(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(home, path)
}

func sshAuthenticationMethods(configuration SSHConfiguration, resolved resolvedSSHConnection, secret string) ([]ssh.AuthMethod, func(), error) {
	methods := make([]ssh.AuthMethod, 0, 2)
	var closers []io.Closer
	closeAll := func() {
		for _, closer := range closers {
			_ = closer.Close()
		}
	}
	addKey := func(path string) error {
		privateKey, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read SSH private key %s: %w", path, err)
		}
		signer, err := parseSSHPrivateKey(privateKey, secret)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "passphrase") {
				return errors.New("SSH key passphrase required or rejected")
			}
			return fmt.Errorf("parse SSH private key %s: %w", path, err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
		return nil
	}

	switch configuration.Auth {
	case SSHAuthenticationPassword:
		if secret == "" {
			return nil, closeAll, errors.New("SSH password required")
		}
		methods = append(methods, ssh.Password(secret))
	case SSHAuthenticationKeyPair:
		keyFile := expandSSHPath(configuration.KeyFile, mustUserHome())
		if configuration.KeyFile == "" {
			return nil, closeAll, errors.New("SSH private key file is required")
		}
		if err := addKey(keyFile); err != nil {
			return nil, closeAll, err
		}
	case SSHAuthenticationOpenSSH:
		identityFiles := resolved.identityFiles
		if len(identityFiles) == 0 {
			home := mustUserHome()
			identityFiles = []string{
				filepath.Join(home, ".ssh", "id_ed25519"),
				filepath.Join(home, ".ssh", "id_ecdsa"),
				filepath.Join(home, ".ssh", "id_rsa"),
			}
		}
		for _, path := range identityFiles {
			if len(resolved.identityFiles) == 0 {
				if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
					continue
				}
			}
			if err := addKey(path); err != nil {
				return nil, closeAll, err
			}
		}
		if socket := os.Getenv("SSH_AUTH_SOCK"); socket != "" {
			connection, err := net.DialTimeout("unix", socket, 2*time.Second)
			if err != nil {
				return nil, closeAll, fmt.Errorf("connect to SSH authentication agent: %w", err)
			}
			closers = append(closers, connection)
			methods = append(methods, ssh.PublicKeysCallback(agent.NewClient(connection).Signers))
		}
	default:
		return nil, closeAll, errors.New("unsupported SSH authentication type")
	}
	if len(methods) == 0 {
		return nil, closeAll, errors.New("no SSH private key or authentication agent is available")
	}
	return methods, closeAll, nil
}

func parseSSHPrivateKey(data []byte, passphrase string) (ssh.Signer, error) {
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("PuTTY-User-Key-File-")) {
		signer, err := ssh.ParsePrivateKey(data)
		if err == nil || passphrase == "" {
			return signer, err
		}
		return ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
	}
	key, err := putty.New(data)
	if err != nil {
		return nil, fmt.Errorf("parse PuTTY private key: %w", err)
	}
	if key.Version >= 3 && key.Encryption != "none" &&
		(key.Argon2Memory > 256*1024 || key.Argon2Passes > 20 || key.Argon2Parallelism > 16) {
		return nil, errors.New("PuTTY key Argon2 settings exceed the supported resource limits")
	}
	var password []byte
	if key.Encryption != "none" {
		if passphrase == "" {
			return nil, errors.New("SSH key passphrase required or rejected")
		}
		password = []byte(passphrase)
	}
	privateKey, err := key.ParseRawPrivateKey(password)
	if err != nil {
		return nil, fmt.Errorf("decode PuTTY private key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("use PuTTY private key: %w", err)
	}
	return signer, nil
}

func mustUserHome() string {
	home, _ := os.UserHomeDir()
	return home
}

func sshHostKeyCallback(address string, trustUnknown bool, expectedFingerprint string) (ssh.HostKeyCallback, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	knownHostsFile := filepath.Join(home, ".ssh", "known_hosts")
	callback := func(string, net.Addr, ssh.PublicKey) error {
		return &knownhosts.KeyError{}
	}
	if _, err := os.Stat(knownHostsFile); err == nil {
		callback, err = knownhosts.New(knownHostsFile)
		if err != nil {
			return nil, fmt.Errorf("read SSH known_hosts: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read SSH known_hosts: %w", err)
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		checkAddress := hostname
		if checkAddress == "" && remote != nil {
			checkAddress = remote.String()
		}
		err := callback(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyError *knownhosts.KeyError
		if !errors.As(err, &keyError) {
			return err
		}
		if len(keyError.Want) != 0 {
			return &SSHConnectionError{Kind: "hostKeyChanged", Address: checkAddress,
				Fingerprint: ssh.FingerprintSHA256(key), Message: fmt.Sprintf("SSH host key of %s has changed", checkAddress)}
		}
		fingerprint := ssh.FingerprintSHA256(key)
		if trustUnknown && expectedFingerprint != "" && expectedFingerprint == fingerprint {
			if err := addSSHKnownHost(knownHostsFile, checkAddress, key); err != nil {
				return err
			}
			return nil
		}
		return &SSHConnectionError{Kind: "unknownHostKey", Trustable: true, Address: checkAddress,
			Fingerprint: fingerprint,
			Message:     fmt.Sprintf("Unknown SSH host key for %s (%s)", checkAddress, fingerprint)}
	}, nil
}

func addSSHKnownHost(path, address string, key ssh.PublicKey) error {
	knownHostsWrite.Lock()
	defer knownHostsWrite.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create SSH directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open SSH known_hosts: %w", err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(address)}, key) + "\n"
	_, writeErr := file.WriteString(line)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write SSH known_hosts: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close SSH known_hosts: %w", closeErr)
	}
	return nil
}
