//go:build darwin

package workspace

import (
	"context"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

var macProxyCache struct {
	sync.Mutex
	updated time.Time
	values  AutoProxyConfig
}

var readMacScutilOutput = runMacScutilProxy

func runMacScutilProxy(ctx context.Context) (string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	data, err := procutil.CommandContext(cmdCtx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func readSystemHTTPProxy(ctx context.Context, fresh bool) AutoProxyConfig {
	macProxyCache.Lock()
	defer macProxyCache.Unlock()
	if fresh || macProxyCache.updated.IsZero() || time.Since(macProxyCache.updated) >= 3*time.Second {
		if ctx == nil {
			ctx = context.Background()
		} else if ctx.Err() != nil {
			return macProxyCache.values
		}
		if data, err := readMacScutilOutput(context.WithoutCancel(ctx)); err == nil {
			macProxyCache.values = parseMacProxySettings(data)
			macProxyCache.updated = time.Now()
		}
	}
	return macProxyCache.values
}
