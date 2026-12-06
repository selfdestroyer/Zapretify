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

// Only suggest applying strategies that open at least 40% of the measured targets.
func benchmarkCanRecommend(success, total int) bool {
	return total > 0 && success*5 >= total*2
}

// Retest the original leaders, then confirm an unchecked contender if it can lead the full ranking.
func benchmarkRetestCandidates(scores []StrategyScore, firstBatch bool) []int {
	if !firstBatch && (len(scores) == 0 || scores[0].Runs > 1 || !benchmarkCanRecommend(scores[0].SuccessCount, scores[0].TotalCount)) {
		return nil
	}
	var candidates []int
	for i, score := range scores {
		if score.StartFailed || score.SuccessCount == 0 || score.Runs > 1 {
			continue
		}
		if !firstBatch && !benchmarkCanRecommend(score.SuccessCount, score.TotalCount) {
			break
		}
		candidates = append(candidates, i)
		if len(candidates) == benchmarkRetestCount {
			break
		}
	}
	return candidates
}

func sortBenchmarkScores(scores []StrategyScore, advanced bool) {
	sort.SliceStable(scores, func(i, j int) bool {
		a, b := scores[i], scores[j]
		if a.StartFailed != b.StartFailed {
			return !a.StartFailed
		}
		if a.SuccessCount != b.SuccessCount {
			return a.SuccessCount > b.SuccessCount
		}
		if advanced {
			if a.BreaksControl != b.BreaksControl {
				return !a.BreaksControl
			}
			if (a.Runs > 1) != (b.Runs > 1) {
				return a.Runs > 1
			}
			aRating, bRating := benchmarkRating(a), benchmarkRating(b)
			if aRating != bRating {
				return aRating > bRating
			}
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
