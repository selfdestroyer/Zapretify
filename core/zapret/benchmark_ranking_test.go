package zapret

import "testing"

func TestBenchmarkScoresOneRunAndDetectsControlRegression(t *testing.T) {
	control := TargetResult{Name: "control", Category: "baseline", Success: true, LatencyMs: 100}
	fail := control
	fail.Success = false
	success := TargetResult{Name: "target", Success: true, LatencyMs: 60}

	score := scoreBenchmarkStrategy(Strategy{ID: "one"}, []TargetResult{fail, success}, []TargetResult{control, success}, false)
	if score.Runs != 1 || score.Passed || !score.BreaksControl || score.SuccessCount != 1 || score.PassedTargets != 1 ||
		score.TotalCount != 2 || score.AvgLatencyMs != 60 || !benchmarkCanRecommend(score.SuccessCount, score.TotalCount) {
		t.Fatalf("unexpected result: %+v", score)
	}
	failedStart := scoreBenchmarkStrategy(Strategy{ID: "failed"}, []TargetResult{control}, nil, true)
	if failedStart.Runs != 0 || failedStart.SuccessCount != 0 || failedStart.Passed {
		t.Fatalf("failed start counted as a run: %+v", failedStart)
	}
}

func TestBenchmarkRanksAvailableTargetsBeforeVideoAndLatency(t *testing.T) {
	scores := []StrategyScore{
		{StrategyID: "fast", SuccessCount: 1, TotalCount: 15, AvgLatencyMs: 50, YouTube: &YouTubeMeasurement{Video: VideoMeasurement{State: "ok", Mbps: 12}}},
		{StrategyID: "more-targets", SuccessCount: 8, TotalCount: 15, AvgLatencyMs: 600, BreaksControl: true},
		{StrategyID: "same-coverage-control-ok", SuccessCount: 8, TotalCount: 15, AvgLatencyMs: 800},
	}
	sortBenchmarkScores(scores)
	if scores[0].StrategyID != "same-coverage-control-ok" || scores[0].Rank != 1 || scores[1].StrategyID != "more-targets" || scores[2].Rank != 3 {
		t.Fatalf("unexpected ranking: %+v", scores)
	}
	if benchmarkCanRecommend(1, 15) || !benchmarkCanRecommend(8, 15) {
		t.Fatal("only the useful result should be recommended")
	}
}
