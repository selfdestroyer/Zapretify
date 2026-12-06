package zapret

import "sort"

func scoreBenchmarkStrategy(strategy Strategy, results, baseline []TargetResult, startFailed bool) StrategyScore {
	score := StrategyScore{
		StrategyID: strategy.ID, StrategyName: strategy.Name, Description: strategy.Description,
		TotalCount: len(results), TotalTargets: len(results), Results: results, StartFailed: startFailed, AvgLatencyMs: -1,
	}
	if startFailed {
		return score
	}
	score.Runs = 1
	var totalLatency float64
	for i, result := range results {
		if result.Success {
			score.SuccessCount++
			totalLatency += result.LatencyMs
		} else if result.Category == "baseline" && i < len(baseline) && baseline[i].Success {
			score.BreaksControl = true
		}
	}
	score.PassedTargets = score.SuccessCount
	if score.SuccessCount > 0 {
		score.AvgLatencyMs = totalLatency / float64(score.SuccessCount)
	}
	score.Passed = !score.BreaksControl && score.TotalCount > 0 && score.SuccessCount*10 >= score.TotalCount*7
	return score
}

// Only suggest applying strategies that open at least 40% of the measured targets.
func benchmarkCanRecommend(success, total int) bool {
	return total > 0 && success*5 >= total*2
}

func sortBenchmarkScores(scores []StrategyScore) {
	sort.SliceStable(scores, func(i, j int) bool {
		a, b := scores[i], scores[j]
		if a.StartFailed != b.StartFailed {
			return !a.StartFailed
		}
		if a.SuccessCount != b.SuccessCount {
			return a.SuccessCount > b.SuccessCount
		}
		if a.BreaksControl != b.BreaksControl {
			return !a.BreaksControl
		}
		// Video can break a tie in reachability. QUIC only reports UDP reachability.
		aVideo, bVideo := benchmarkVideoRating(a), benchmarkVideoRating(b)
		if aVideo != bVideo {
			return aVideo > bVideo
		}
		return a.AvgLatencyMs < b.AvgLatencyMs
	})
	for i := range scores {
		scores[i].Rank = i + 1
	}
}

func benchmarkVideoRating(score StrategyScore) float64 {
	if score.YouTube == nil || score.YouTube.Video.State != "ok" {
		return 0
	}
	return min(score.YouTube.Video.Mbps, 10)
}
