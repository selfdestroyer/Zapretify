package macdaemon

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestRouteDetectsGatewayChanges(t *testing.T) {
	active := routeSnapshot{iface: "en0", gateway: "192.0.2.1", gatewayMAC: "01", gateway6: "fe80::1%en0", gateway6MAC: "02"}
	expired := active
	expired.gatewayMAC, expired.gateway6MAC = "", ""
	if expired.changedFrom(active) {
		t.Fatal("an expired ARP or NDP entry alone must not restart the engine")
	}
	for _, change := range []func(*routeSnapshot){
		func(r *routeSnapshot) { r.gatewayMAC = "03" },
		func(r *routeSnapshot) { r.gateway6MAC = "04" },
		func(r *routeSnapshot) { r.gateway6 = "" },
		func(r *routeSnapshot) { r.iface = "en1" },
	} {
		current := active
		change(&current)
		if !current.changedFrom(active) {
			t.Fatalf("missed route change: %+v", current)
		}
	}
}

func TestRecoveryBackoffAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var delays []time.Duration
	attempts := 0
	retryRoute(ctx, func(_ context.Context, d time.Duration) bool {
		delays = append(delays, d)
		if len(delays) == 5 {
			cancel()
		}
		return true
	}, func() (bool, bool) {
		attempts++
		return attempts != 3, false
	})
	expected := []time.Duration{2, 5, 10, 2, 5}
	for i := range expected {
		expected[i] *= time.Second
	}
	if attempts != 4 || !slices.Equal(delays, expected) {
		t.Fatalf("attempts=%d delays=%v", attempts, delays)
	}
}
