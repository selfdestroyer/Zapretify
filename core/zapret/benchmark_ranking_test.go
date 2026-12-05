package zapret

import "testing"

func TestSummarizeBenchmarkRunsCountsFailuresAndControlRegression(t *testing.T) {
	pass := TargetResult{Name: "control", Category: "baseline", Success: true, LatencyMs: 100}
	fail := pass
	fail.Success = false
	runs := [][]TargetResult{{pass}, {fail}, {fail}}
	got := summarizeBenchmarkRuns(StrategyScore{}, runs, []TargetResult{pass})
	if got.Runs != 3 || got.Passed || got.SuccessCount != 0 || !got.BreaksControl || got.Reliability != 1.0/3 {
		t.Fatalf("unexpected result: %+v", got)
	}
	scores := []StrategyScore{got, {StrategyID: "working", Reliability: 1}}
	sortBenchmarkScores(scores, true)
	if scores[0].StrategyID != "working" || scores[0].Rank != 1 {
		t.Fatalf("unexpected ranking: %+v", scores)
	}
}
