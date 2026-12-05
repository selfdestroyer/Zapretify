package tgproxy

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	replayTTL   = (2*tlsTimestampTolerance + 1) * time.Second
	replayLimit = 65536
)

type replayCache struct {
	mu        sync.Mutex
	until     map[string]time.Time
	nextSweep time.Time
}

// Keep authenticated ClientHellos across proxy restarts within this app process.
var fakeTLSReplays replayCache

func (c *replayCache) accept(random []byte, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	if !now.Before(c.nextSweep) {
		for key, expires := range c.until {
			if !now.Before(expires) {
				delete(c.until, key)
			}
		}
		c.nextSweep = now.Add(time.Second)
	}
	key := string(random)
	if now.Before(c.until[key]) || len(c.until) >= replayLimit {
		return false
	}
	c.until[key] = now.Add(replayTTL)
	return true
}

func (cfg *Config) workerDomains(now time.Time) []string {
	cfg.cfproxyMu.RLock()
	defer cfg.cfproxyMu.RUnlock()
	var domains []string
	for _, domain := range cfg.FallbackCFProxyWorkerDomains {
		if !now.Before(cfg.workerFailUntil[domain]) {
			domains = append(domains, domain)
		}
	}
	return domains
}

func (cfg *Config) workerFailed(domain string, status int, err error, now time.Time) {
	var until time.Time
	switch {
	case status == http.StatusTooManyRequests:
		until = now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	case status >= http.StatusInternalServerError, status == 0 && err != nil:
		until = now.Add(time.Minute)
	default:
		return
	}
	cfg.cfproxyMu.Lock()
	defer cfg.cfproxyMu.Unlock()
	if cfg.workerFailUntil == nil {
		cfg.workerFailUntil = make(map[string]time.Time)
	}
	if until.After(cfg.workerFailUntil[domain]) {
		cfg.workerFailUntil[domain] = until
	}
}

type cloudflareDial func(context.Context, string) (*websocket.Conn, *http.Response, error)

func dialCloudflare(ctx context.Context, cfg *Config, domain string, dial cloudflareDial) (*websocket.Conn, *http.Response, error) {
	if cfg.cfTransport == "ws" {
		return dial(ctx, "ws")
	}
	auto := cfg.cfTransport == "auto" || cfg.cfTransport == ""
	if auto {
		cfg.cfproxyMu.RLock()
		until := cfg.cfTLSUntil[domain]
		cfg.cfproxyMu.RUnlock()
		if time.Now().Before(until) {
			return dial(ctx, "ws")
		}
	}
	ws, resp, err := dial(ctx, "wss")
	if auto && ctx.Err() == nil && isTimeoutError(err) {
		closeResponse(resp)
		cfg.cfproxyMu.Lock()
		if cfg.cfTLSUntil == nil {
			cfg.cfTLSUntil = make(map[string]time.Time)
		}
		cfg.cfTLSUntil[domain] = time.Now().Add(30 * time.Second)
		cfg.cfproxyMu.Unlock()
		return dial(ctx, "ws")
	}
	return ws, resp, err
}

func closeResponse(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func ActiveConnections() int64 {
	return atomic.LoadInt64(&stats.connectionsActive)
}
