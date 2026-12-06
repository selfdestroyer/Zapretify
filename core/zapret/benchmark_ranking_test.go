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

func TestBenchmarkRetestsNewLeaderAfterOriginalFinalistsFail(t *testing.T) {
	scores := make([]StrategyScore, 6)
	for i := 0; i < 5; i++ {
		scores[i] = StrategyScore{StrategyID: "finalist", SuccessCount: 9, TotalCount: 15, Runs: 1}
	}
	scores[5] = StrategyScore{StrategyID: "next", SuccessCount: 8, TotalCount: 15, Runs: 1, BreaksControl: true}
	sortBenchmarkScores(scores, true)
	first := benchmarkRetestCandidates(scores, true)
	if len(first) != 5 || first[4] != 4 {
		t.Fatalf("unexpected first batch: %v", first)
	}

	for _, i := range first {
		scores[i].Runs = 3
		scores[i].SuccessCount = 1
		scores[i].AvgLatencyMs = 57
		scores[i].Reliability = 1
	}
	sortBenchmarkScores(scores, true)
	next := benchmarkRetestCandidates(scores, false)
	if scores[0].StrategyID != "next" || scores[0].Rank != 1 || len(next) != 1 || next[0] != 0 {
		t.Fatalf("unexpected fallback: best=%+v, retest=%v", scores[0], next)
	}

	scores[0].Runs = 3
	sortBenchmarkScores(scores, true)
	if got := benchmarkRetestCandidates(scores, false); len(got) != 0 {
		t.Fatalf("confirmed leader should end retests, got %v", got)
	}
	if benchmarkCanRecommend(1, 15) || !benchmarkCanRecommend(8, 15) {
		t.Fatal("only the useful result should be recommended")
	}
}

func TestBenchmarkPrefersConfirmedScoreWhenAvailabilityTies(t *testing.T) {
	scores := []StrategyScore{
		{StrategyID: "first-pass", SuccessCount: 8, TotalCount: 15, Runs: 1, Reliability: 0.9},
		{StrategyID: "confirmed", SuccessCount: 8, TotalCount: 15, Runs: 3, Reliability: 0.6},
	}
	sortBenchmarkScores(scores, true)
	if scores[0].StrategyID != "confirmed" || len(benchmarkRetestCandidates(scores, false)) != 0 {
		t.Fatalf("unexpected ranking or retest after tie: %+v", scores)
	}
}
