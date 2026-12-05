package tgproxy

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestFakeTLSReplayCache(t *testing.T) {
	var cache replayCache
	now := time.Unix(1000, 0)
	value := []byte("valid-client-random")
	if !cache.accept(value, now) || cache.accept(value, now.Add(time.Second)) {
		t.Fatal("first hello must be accepted and a repeated hello refused")
	}
	if !cache.accept(value, now.Add(replayTTL)) {
		t.Fatal("expired entry must leave the replay cache")
	}
}

func TestCloudflareTransportFallback(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want []string
	}{
		{"wss", []string{"wss"}},
		{"auto", []string{"wss", "ws"}},
		{"", []string{"wss", "ws"}},
		{"ws", []string{"ws"}},
	} {
		var tried []string
		cfg := &Config{cfTransport: tc.mode}
		dial := func(_ context.Context, scheme string) (*websocket.Conn, *http.Response, error) {
			tried = append(tried, scheme)
			return nil, nil, fmt.Errorf("dial: %w", context.DeadlineExceeded)
		}
		_, _, _ = dialCloudflare(context.Background(), cfg, "example.org", dial)
		if fmt.Sprint(tried) != fmt.Sprint(tc.want) {
			t.Errorf("%s: got %v, want %v", tc.mode, tried, tc.want)
		}
	}
}

func TestWorkerCooldown(t *testing.T) {
	cfg := &Config{FallbackCFProxyWorkerDomains: []string{"example.org", "example.net"}}
	now := time.Date(2026, 12, 5, 23, 45, 0, 0, time.UTC)
	cfg.workerFailed("example.org", http.StatusTooManyRequests, nil, now)
	cfg.workerFailed("example.net", http.StatusBadGateway, nil, now)
	if got := cfg.workerDomains(now); len(got) != 0 {
		t.Fatalf("wanted both domains cooling down, got %v", got)
	}
	if got := cfg.workerDomains(now.Add(time.Minute)); len(got) != 1 || got[0] != "example.net" {
		t.Fatalf("wanted only failed gateway to rejoin, got %v", got)
	}
	if got := cfg.workerDomains(now.Add(15 * time.Minute)); len(got) != 2 {
		t.Fatalf("wanted daily limit to reset at midnight UTC, got %v", got)
	}
}

func TestCloudflareDoesNotDowngradeOnHTTPError(t *testing.T) {
	cfg := &Config{cfTransport: "auto"}
	calls := 0
	_, resp, err := dialCloudflare(context.Background(), cfg, "example.org", func(_ context.Context, scheme string) (*websocket.Conn, *http.Response, error) {
		calls++
		if scheme != "wss" {
			t.Errorf("unexpected scheme %q", scheme)
		}
		return nil, &http.Response{StatusCode: http.StatusForbidden}, websocket.ErrBadHandshake
	})
	if calls != 1 || resp == nil || resp.StatusCode != http.StatusForbidden || err == nil {
		t.Fatalf("unexpected downgrade: %d attempts, response %v, error %v", calls, resp, err)
	}
}
