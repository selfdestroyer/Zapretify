package zapret

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestBenchmarkNetworkErrorDistinguishesFailedStage(t *testing.T) {
	for _, tc := range []struct {
		name, stage, status, message string
		err                          error
	}{
		{"dns", "TCP", "error", "DNS: не удалось разрешить имя", &net.DNSError{IsNotFound: true}},
		{"dns timeout", "TCP", "error", "DNS: таймаут разрешения имени", &net.DNSError{IsTimeout: true}},
		{"no route", "TCP", "error", "TCP: нет маршрута до ресурса", syscall.ENETUNREACH},
		{"refused", "TCP", "error", "TCP: соединение отклонено", syscall.ECONNREFUSED},
		{"reset", "TLS", "blocked_rst", "TLS: соединение сброшено", syscall.ECONNRESET},
		{"response timeout", "HTTP: ожидание ответа", "blocked_timeout", "HTTP: ожидание ответа: таймаут", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got TargetResult
			setTargetNetworkError(&got, tc.stage, fmt.Errorf("wrapped: %w", tc.err))
			if got.DPIStatus != tc.status || got.DPIMessage != tc.message {
				t.Fatalf("unexpected result %+v", got)
			}
		})
	}
}

func TestAutoBenchmarkReportIncludesBaselineAndWinnerFailureReasons(t *testing.T) {
	baseline := TargetResult{Name: "control", Category: "baseline", DPIStatus: "error", DPIMessage: "DNS: не удалось разрешить имя"}
	failed := TargetResult{Name: "resource", DPIStatus: "blocked_timeout", DPIMessage: "HTTP: ожидание ответа: таймаут"}
	path := filepath.Join(t.TempDir(), "report.txt")
	st := AutoBenchmarkStatus{Baseline: []TargetResult{baseline}, Leaderboard: []StrategyScore{{Results: []TargetResult{failed}}}}
	if err := SaveAutoBenchmarkReport(path, st); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- control: " + baseline.DPIMessage, "✗ " + failed.DPIMessage} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q", want)
		}
	}
}
