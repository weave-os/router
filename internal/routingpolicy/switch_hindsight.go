package routingpolicy

import (
	"math"
	"slices"

	"weave-os/router/internal/router/catalog"
)

const (
	hindsightMaxModels = 8
	hindsightMaxStates = 200_000
)

type SeenModelBenchmark struct {
	CostUSD float64
	Exact   bool
}

type lastServedByModel [hindsightMaxModels]int32

func (s *SwitchSession) seenModelBenchmark(floor []catalog.Tier, achievedUSD float64) SeenModelBenchmark {
	leastRemainingUSD := s.leastRemainingUSD(floor)
	if len(s.models) > hindsightMaxModels {
		return SeenModelBenchmark{CostUSD: leastRemainingUSD[0]}
	}
	var start lastServedByModel
	for model := range start {
		start[model] = neverServed
	}
	cheapestUSD := map[lastServedByModel]float64{start: 0}
	for turn := range s.turns {
		next := make(map[lastServedByModel]float64, len(cheapestUSD))
		for history, spentUSD := range cheapestUSD {
			s.extendSchedule(next, turn, history, spentUSD, floor[turn], achievedUSD-leastRemainingUSD[turn+1])
		}
		if len(next) > s.maxHindsightStates {
			return SeenModelBenchmark{CostUSD: min(achievedUSD, leastUSD(next)+leastRemainingUSD[turn+1])}
		}
		cheapestUSD = next
	}
	return SeenModelBenchmark{CostUSD: min(achievedUSD, leastUSD(cheapestUSD)), Exact: true}
}

func (s *SwitchSession) extendSchedule(next map[lastServedByModel]float64, turn int, history lastServedByModel, spentUSD float64, floor catalog.Tier, ceilingUSD float64) {
	for model := range s.models {
		if !s.admissible(turn, model, floor) {
			continue
		}
		totalUSD := spentUSD + s.serveUSD(turn, model, int(history[model]))
		if totalUSD > ceilingUSD {
			continue
		}
		extended := history
		extended[model] = int32(turn)
		if known, seen := next[extended]; !seen || totalUSD < known {
			next[extended] = totalUSD
		}
	}
}

func (s *SwitchSession) admissible(turn, model int, floor catalog.Tier) bool {
	return s.offeredFrom[model] <= turn && s.tiers[model] >= floor
}

func (s *SwitchSession) leastRemainingUSD(floor []catalog.Tier) []float64 {
	remaining := make([]float64, len(s.turns)+1)
	for turn := len(s.turns) - 1; turn >= 0; turn-- {
		cheapestServe := math.Inf(1)
		for model := range s.models {
			if s.admissible(turn, model, floor[turn]) {
				cheapestServe = min(cheapestServe, slices.Min(s.usdByLastServed[turn][model]))
			}
		}
		remaining[turn] = remaining[turn+1] + cheapestServe
	}
	return remaining
}

func leastUSD(spent map[lastServedByModel]float64) float64 {
	least := math.Inf(1)
	for _, usd := range spent {
		least = min(least, usd)
	}
	return least
}
