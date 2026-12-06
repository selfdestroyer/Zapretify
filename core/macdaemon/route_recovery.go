package macdaemon

import (
	"context"
	"time"
)

type routeSnapshot struct {
	iface, gateway, gatewayMAC string
	gateway6, gateway6MAC      string
	vpn                        string
}

func (current routeSnapshot) changedFrom(active routeSnapshot) bool {
	// An ARP/NDP entry can expire while the interface and gateway stay unchanged.
	// Keep the last known MAC until a new value can actually be read.
	return current.iface != active.iface || current.gateway != active.gateway ||
		(current.gatewayMAC != "" && current.gatewayMAC != active.gatewayMAC) ||
		current.gateway6 != active.gateway6 ||
		(current.gateway6MAC != "" && current.gateway6MAC != active.gateway6MAC)
}

var recoveryDelays = [...]time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}

// retryRoute waits for the network at a regular interval and backs off engine start failures.
// wait is cancelable so a manual stop doesn't leave a sleeping goroutine or another attempt.
func retryRoute(ctx context.Context, wait func(context.Context, time.Duration) bool, attempt func() (ready, recovered bool)) {
	failures := 0
	for ctx.Err() == nil && wait(ctx, recoveryDelays[failures]) && ctx.Err() == nil {
		ready, recovered := attempt()
		switch {
		case recovered:
			return
		case !ready:
			failures = 0
		case failures < len(recoveryDelays)-1:
			failures++
		}
	}
}

func waitForRecovery(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
