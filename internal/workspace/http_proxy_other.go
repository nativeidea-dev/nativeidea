//go:build !darwin && !windows && !linux

package workspace

import "context"

func readSystemHTTPProxy(context.Context, bool) AutoProxyConfig {
	return AutoProxyConfig{}
}
