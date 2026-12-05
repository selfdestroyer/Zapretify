package zapret

import "sort"

const (
	benchmarkRetestCount = 5
	benchmarkExtraRuns   = 2
)

func summarizeBenchmarkRuns(score StrategyScore, runs [][]TargetResult, baseline []TargetResult) StrategyScore {
	if len(runs) == 0 {
		return score
	}
	score.Runs = len(runs)
	score.Results = make([]TargetResult, len(runs[0]))
	score.TotalCount = len(score.Results)
	score.TotalTargets = score.TotalCount
	score.SuccessCount = 0
	score.BreaksControl = false
	score.AvgLatencyMs = -1
	var latencies float64
	var successfulSamples int
	for i, first := range runs[0] {
		passed := 0
		result, lastFailure := first, first
		var latency float64
		for _, run := range runs {
			r := run[i]
			if r.Success {
				passed++
				latency += r.LatencyMs
				result = r
			} else {
				lastFailure = r
			}
		}
		result.Success = passed*2 > len(runs)
		if !result.Success {
			result = lastFailure
			result.Success = false
		}
		result.LatencyMs = -1
		if passed > 0 {
			successfulSamples += passed
		}
		if result.Success {
			score.SuccessCount++
			result.LatencyMs = latency / float64(passed)
			latencies += result.LatencyMs
		}
		if !result.Success && result.Category == "baseline" && i < len(baseline) && baseline[i].Success {
			score.BreaksControl = true
		}
		score.Results[i] = result
	}
	if score.TotalCount > 0 {
		score.Reliability = float64(successfulSamples) / float64(score.TotalCount*len(runs))
	}
	if score.SuccessCount > 0 {
		score.AvgLatencyMs = latencies / float64(score.SuccessCount)
	}
	score.PassedTargets = score.SuccessCount
	score.Passed = !score.BreaksControl && score.TotalCount > 0 && score.SuccessCount*10 >= score.TotalCount*7
	return score
}

func sortBenchmarkScores(scores []StrategyScore, advanced bool) {
	sort.SliceStable(scores, func(i, j int) bool {
		a, b := scores[i], scores[j]
		if advanced {
			if a.StartFailed != b.StartFailed {
				return !a.StartFailed
			}
			if (a.SuccessCount > 0) != (b.SuccessCount > 0) {
				return a.SuccessCount > 0
			}
			if a.BreaksControl != b.BreaksControl {
				return !a.BreaksControl
			}
			aRating, bRating := benchmarkRating(a), benchmarkRating(b)
			if aRating != bRating {
				return aRating > bRating
			}
		}
		if a.SuccessCount != b.SuccessCount {
			return a.SuccessCount > b.SuccessCount
		}
		return a.AvgLatencyMs < b.AvgLatencyMs
	})
	for i := range scores {
		scores[i].Rank = i + 1
	}
}

// Video can break a close tie. QUIC only reports UDP reachability: browsers can use TCP.
func benchmarkRating(score StrategyScore) float64 {
	if score.YouTube == nil || score.YouTube.Video.State != "ok" {
		return score.Reliability
	}
	return score.Reliability + min(score.YouTube.Video.Mbps/10, 1)*0.07
}
