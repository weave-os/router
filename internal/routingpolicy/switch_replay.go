package routingpolicy

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
)

var (
	ErrSwitchReplayEmpty       = errors.New("session has no turns")
	ErrSwitchReplayTooLong     = errors.New("session has too many turns to price")
	ErrSwitchReplayUnrated     = errors.New("session uses a model without a catalog price or tier")
	ErrSwitchReplayInterleaved = errors.New("session interleaves threads")
	ErrSwitchReplaySideRequest = errors.New("side requests do not belong to the session being replayed")
)

const (
	neverServed           = -1
	switchReplayMaxPrices = 32_000_000
)

type SwitchRule func(SwitchInput) SwitchVerdict

type SwitchReplayTurn struct {
	Input    SwitchInput
	Selected string
}

type SwitchReplay struct {
	Serves         []string
	CostUSD        float64
	Switches       int
	BelowPickTurns int
	Benchmark      SeenModelBenchmark
}

func (r SwitchReplay) RegretUSD() float64 { return r.CostUSD - r.Benchmark.CostUSD }

type SwitchSession struct {
	turns              []SwitchReplayTurn
	models             []string
	tiers              []catalog.Tier
	offeredFrom        []int
	usdByLastServed    [][][]float64
	maxHindsightStates int
}

func NewSwitchSession(turns []SwitchReplayTurn) (*SwitchSession, error) {
	if len(turns) == 0 {
		return nil, ErrSwitchReplayEmpty
	}
	session := &SwitchSession{turns: turns, maxHindsightStates: hindsightMaxStates}
	prior := turns[0].Input
	for turn, next := range turns {
		if threadsInterleave(prior, next.Input) {
			return nil, fmt.Errorf("turn %d: %w", turn+1, ErrSwitchReplayInterleaved)
		}
		if next.Input.SideRequest {
			return nil, fmt.Errorf("turn %d: %w", turn+1, ErrSwitchReplaySideRequest)
		}
		prior = next.Input
		if err := session.offerModels(turn); err != nil {
			return nil, fmt.Errorf("turn %d: %w", turn+1, err)
		}
	}
	if len(turns)*(len(turns)+1)/2*len(session.models) > switchReplayMaxPrices {
		return nil, ErrSwitchReplayTooLong
	}
	session.priceEveryServe()
	return session, nil
}

func threadsInterleave(prior, next SwitchInput) bool {
	return next.Now.Before(prior.Now) || (!next.PrefixBroken && next.MessageCount < prior.MessageCount)
}

func (s *SwitchSession) offerModels(turn int) error {
	logged := s.turns[turn]
	for _, model := range []string{logged.Input.Fresh, logged.Selected, logged.Input.Current} {
		if model == "" || slices.Contains(s.models, model) {
			continue
		}
		tier := catalog.TierFor(model)
		if _, priced := switchWarmTurnUSD(model, 0, 0); !priced || tier == catalog.TierUnknown {
			return ErrSwitchReplayUnrated
		}
		s.models = append(s.models, model)
		s.tiers = append(s.tiers, tier)
		s.offeredFrom = append(s.offeredFrom, turn)
	}
	return nil
}

func (s *SwitchSession) startingModel() string { return s.turns[0].Input.Current }

func (s *SwitchSession) priceEveryServe() {
	s.usdByLastServed = make([][][]float64, len(s.turns))
	for turn := range s.turns {
		s.usdByLastServed[turn] = make([][]float64, len(s.models))
		for model := range s.models {
			prices := make([]float64, turn+1)
			for lastServed := neverServed; lastServed < turn; lastServed++ {
				prices[lastServed+1] = s.priceServe(turn, model, lastServed)
			}
			s.usdByLastServed[turn][model] = prices
		}
	}
}

func (s *SwitchSession) serveUSD(turn, model, lastServed int) float64 {
	return s.usdByLastServed[turn][model][lastServed+1]
}

func (s *SwitchSession) priceServe(turn, model, lastServed int) float64 {
	input := s.turns[turn].Input
	tokens := switchPricingTokens(input)
	cache, known := s.cacheLeftBy(model, lastServed)
	known = known && !siblingThreadCache(cache, input)
	outlook := predictCacheOutlook(s.models[model], cache, known, switchTurn(input, tokens, turn-lastServed))
	usd, _ := expectedTurnUSD(s.models[model], outlook, tokens, switchDefaultOutputTokens, input.CacheWriteTTL)
	return usd
}

func (s *SwitchSession) cacheLeftBy(model, lastServed int) (sessionpin.ModelCacheState, bool) {
	if lastServed == neverServed {
		if s.models[model] != s.startingModel() {
			return sessionpin.ModelCacheState{}, false
		}
		return switchCurrentCache(s.turns[0].Input), true
	}
	served := s.turns[lastServed].Input
	return sessionpin.ModelCacheState{
		ServedAt:        served.Now,
		PromptTokens:    switchPricingTokens(served),
		MessageCount:    served.MessageCount,
		WriteTTLSeconds: int(served.CacheWriteTTL / time.Second),
	}, true
}

func (s *SwitchSession) Replay(rule SwitchRule) SwitchReplay {
	serves := make([]int, len(s.turns))
	lastServed := s.nothingServed()
	current := s.startingModel()
	for turn := range s.turns {
		current = rule(s.counterfactualInput(turn, current, lastServed)).Serve
		serves[turn] = slices.Index(s.models, current)
		lastServed[serves[turn]] = turn
	}
	return s.score(serves)
}

func (s *SwitchSession) ReplaySelected() SwitchReplay {
	serves := make([]int, len(s.turns))
	for turn := range s.turns {
		serves[turn] = slices.Index(s.models, s.turns[turn].Selected)
	}
	return s.score(serves)
}

func (s *SwitchSession) counterfactualInput(turn int, current string, lastServed []int) SwitchInput {
	input := s.turns[turn].Input
	input.Current = current
	input.ModelCaches = make(sessionpin.ModelCaches, len(s.models))
	for model, name := range s.models {
		if cache, known := s.cacheLeftBy(model, lastServed[model]); known {
			input.ModelCaches[name] = cache
		}
	}
	input.CacheCold = current != "" && counterfactualCacheCold(input)
	return input
}

func counterfactualCacheCold(input SwitchInput) bool {
	cache, known := input.ModelCaches[input.Current]
	if !known {
		return true
	}
	model, _ := catalog.ByID(input.Current)
	pin := sessionpin.Pin{Model: input.Current, Provider: model.PrimaryProvider(), LastTurnEndedAt: cache.ServedAt}
	return PinCacheCold(pin, input.PrefixBroken && trimLosesCache(input.Current), input.Now)
}

func (s *SwitchSession) score(serves []int) SwitchReplay {
	replay := SwitchReplay{Serves: make([]string, len(serves))}
	lastServed := s.nothingServed()
	floor := make([]catalog.Tier, len(serves))
	prior := slices.Index(s.models, s.startingModel())
	for turn, model := range serves {
		pickTier := catalog.TierFor(s.turns[turn].Input.Fresh)
		floor[turn] = min(pickTier, s.tiers[model])
		if s.tiers[model] < pickTier {
			replay.BelowPickTurns++
		}
		if prior >= 0 && model != prior {
			replay.Switches++
		}
		replay.Serves[turn] = s.models[model]
		replay.CostUSD += s.serveUSD(turn, model, lastServed[model])
		lastServed[model], prior = turn, model
	}
	replay.Benchmark = s.seenModelBenchmark(floor, replay.CostUSD)
	return replay
}

func (s *SwitchSession) nothingServed() []int {
	return slices.Repeat([]int{neverServed}, len(s.models))
}
