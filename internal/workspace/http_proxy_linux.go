//go:build linux

package workspace

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

var linuxProxyCache struct {
	sync.Mutex
	updated time.Time
	values  AutoProxyConfig
}

func readSystemHTTPProxy(ctx context.Context, fresh bool) AutoProxyConfig {
	linuxProxyCache.Lock()
	defer linuxProxyCache.Unlock()
	if fresh || linuxProxyCache.updated.IsZero() || time.Since(linuxProxyCache.updated) >= 5*time.Second {
		if ctx == nil {
			ctx = context.Background()
		}
		cfg := readGNOMEProxySettings(ctx)
		if cfg.IsZero() {
			cfg = readKDEProxySettings()
		}
		linuxProxyCache.values = cfg
		linuxProxyCache.updated = time.Now()
	}
	return linuxProxyCache.values
}

func readGNOMEProxySettings(ctx context.Context) AutoProxyConfig {
	gsettingsPath, err := exec.LookPath("gsettings")
	if err != nil {
		return AutoProxyConfig{}
	}
	get := func(schema, key string) string {
		cmdCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		defer cancel()
		out, err := procutil.CommandContext(cmdCtx, gsettingsPath, "get", schema, key).Output()
		if err != nil {
			return ""
		}
		return strings.Trim(strings.TrimSpace(string(out)), "'\"")
	}
	mode := strings.ToLower(get("org.gnome.system.proxy", "mode"))
	switch mode {
	case "auto":
		pac := get("org.gnome.system.proxy", "autoconfig-url")
		if pac == "" {
			return AutoProxyConfig{}
		}
		return AutoProxyConfig{PACURL: pac, Source: "pac"}
	case "manual":
		endpoint := func(sub, scheme string) string {
			host := get("org.gnome.system.proxy."+sub, "host")
			portStr := get("org.gnome.system.proxy."+sub, "port")
			port, err := strconv.Atoi(portStr)
			if host == "" || err != nil || port <= 0 {
				return ""
			}
			return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))
		}
		var cfg AutoProxyConfig
		cfg.HTTPProxy = endpoint("http", "http")
		cfg.HTTPSProxy = endpoint("https", "http")
		cfg.SOCKSProxy = endpoint("socks", "socks5h")
		if cfg.HTTPProxy == "" && cfg.SOCKSProxy != "" {
			cfg.HTTPProxy = cfg.SOCKSProxy
		}
		if cfg.HTTPSProxy == "" && cfg.SOCKSProxy != "" {
			cfg.HTTPSProxy = cfg.SOCKSProxy
		}
		if rawIgnore := get("org.gnome.system.proxy", "ignore-hosts"); rawIgnore != "" {
			cfg.NoProxy = parseGNOMEIgnoreHosts(rawIgnore)
		}
		if !cfg.IsZero() {
			cfg.Source = "system"
		}
		return cfg
	default:
		return AutoProxyConfig{}
	}
}

func readKDEProxySettings() AutoProxyConfig {
	cfgDir, err := os.UserConfigDir()
	if err != nil || cfgDir == "" {
		return AutoProxyConfig{}
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, "kioslaverc"))
	if err != nil {
		return AutoProxyConfig{}
	}
	return parseKDEProxySettings(string(data))
}
