package main

import (
	"context"
	"io"
	"net/http"
	"time"

	"zapretify/core/tgproxy"
	"zapretify/core/zapret"
)

func (a *App) cloudflareBenchmark() func(context.Context) []zapret.TargetResult {
	cfg := a.cfg.Clone().TGProxy
	var domains []string
	if cfg.CFProxy {
		domains = tgproxy.CloudflareDomains(cfg.CFUserDomain)
	}
	return func(ctx context.Context) []zapret.TargetResult {
		bulk := make(chan zapret.TargetResult, 1)
		go func() {
			bulk <- benchmarkCloudflareCheck(ctx, "Cloudflare · загрузка 64 КиБ", "discord", checkCloudflareDownload)
		}()
		var results []zapret.TargetResult
		if len(domains) > 0 {
			results = append(results, benchmarkCloudflareCheck(ctx, "Telegram · Cloudflare WSS", "telegram", func(ctx context.Context) bool {
				return tgproxy.CheckCloudflareRoute(ctx, domains)
			}))
		}
		return append(results, <-bulk)
	}
}

func benchmarkCloudflareCheck(ctx context.Context, name, category string, check func(context.Context) bool) zapret.TargetResult {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	result := zapret.TargetResult{Name: name, Category: category, LatencyMs: -1, DPIStatus: "error", CheckMethod: "https"}
	if check(ctx) {
		result.Success = true
		result.LatencyMs = float64(time.Since(start).Microseconds()) / 1000
		result.DPIStatus = "pass"
	}
	return result
}

func checkCloudflareDownload(ctx context.Context) bool {
	const size = 64 * 1024
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://speed.cloudflare.com/__down?bytes=65536", nil)
	if err != nil {
		return false
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	_, err = io.CopyN(io.Discard, res.Body, size)
	return err == nil
}
