package tgproxy

import (
	"context"
	"fmt"
)

// CheckCloudflareRoute checks the WSS upgrade on the configured fallback route.
// It does not open a Telegram session or change the proxy's runtime counters.
func CheckCloudflareRoute(ctx context.Context, domains []string) bool {
	if len(domains) == 0 {
		return false
	}
	// Probe the same fallback endpoint used for DC2, trying configured domains in order.
	for _, domain := range domains {
		conn, response, err := dialCFWebSocket(ctx, "wss", fmt.Sprintf("kws2.%s", domain), "")
		if err == nil {
			_ = conn.Close()
			return true
		}
		closeResponse(response)
		if ctx.Err() != nil {
			break
		}
	}
	return false
}
