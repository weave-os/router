package catalog

type Pricing struct {
	InputUSDPer1M            float64
	OutputUSDPer1M           float64
	CacheWriteMultiplier     float64
	CacheReadMultiplier      float64
	USInferenceGeoMultiplier float64
	LongContext              *LongContextPricing
}

type LongContextPricing struct {
	ThresholdTokens      int
	InputUSDPer1M        float64
	OutputUSDPer1M       float64
	CacheWriteMultiplier float64
	CacheReadMultiplier  float64
	Above                *LongContextPricing
}

var opus55And56Price = Pricing{InputUSDPer1M: 4.00, OutputUSDPer1M: 20.00, CacheReadMultiplier: 0.05}

const DefaultCacheReadMultiplier = 0.5

const DefaultCacheWriteMultiplier = 1.25

func (p Pricing) EffectiveCacheReadMultiplier() float64 {
	if p.CacheReadMultiplier > 0 {
		return p.CacheReadMultiplier
	}
	return DefaultCacheReadMultiplier
}

func (p Pricing) EffectiveCacheWriteMultiplier() float64 {
	if p.CacheWriteMultiplier > 0 {
		return p.CacheWriteMultiplier
	}
	return DefaultCacheWriteMultiplier
}

func (p Pricing) ForInputTokens(inputTokens int) Pricing {
	var long *LongContextPricing
	for step := p.LongContext; step != nil && inputTokens > step.ThresholdTokens; step = step.Above {
		long = step
	}
	if long == nil {
		return p
	}
	return Pricing{
		InputUSDPer1M:            long.InputUSDPer1M,
		OutputUSDPer1M:           long.OutputUSDPer1M,
		CacheWriteMultiplier:     long.CacheWriteMultiplier,
		CacheReadMultiplier:      long.CacheReadMultiplier,
		USInferenceGeoMultiplier: p.USInferenceGeoMultiplier,
	}
}
