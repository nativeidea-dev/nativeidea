//go:build windows

package workspace

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

var windowsProxyCache struct {
	sync.Mutex
	updated time.Time
	values  AutoProxyConfig
}

func readSystemHTTPProxy(_ context.Context, fresh bool) AutoProxyConfig {
	windowsProxyCache.Lock()
	defer windowsProxyCache.Unlock()
	if fresh || windowsProxyCache.updated.IsZero() || time.Since(windowsProxyCache.updated) >= 3*time.Second {
		windowsProxyCache.values = readWindowsProxyRegistry()
		windowsProxyCache.updated = time.Now()
	}
	return windowsProxyCache.values
}

func readWindowsProxyRegistry() AutoProxyConfig {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return AutoProxyConfig{}
	}
	defer key.Close()
	enabledVal, _, _ := key.GetIntegerValue("ProxyEnable")
	server, _, _ := key.GetStringValue("ProxyServer")
	override, _, _ := key.GetStringValue("ProxyOverride")
	autoConfigURL, _, _ := key.GetStringValue("AutoConfigURL")
	return parseWindowsAutoProxySettings(enabledVal != 0, server, override, autoConfigURL)
}
