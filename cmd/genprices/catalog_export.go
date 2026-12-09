package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"sort"
	"strings"

	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/catalog"
)

const catalogExportPath = "export/model_catalog.json"

const (
	picoUSDPerTokenPerUSDPer1M = 1_000_000
	floatNoisePicoUSD          = 1e-6
)

type exportedRates struct {
	InputPicoUSDPerToken        int64 `json:"input_pico_usd_per_token"`
	OutputPicoUSDPerToken       int64 `json:"output_pico_usd_per_token"`
	CacheReadPicoUSDPerToken    int64 `json:"cache_read_pico_usd_per_token"`
	CacheWritePicoUSDPerToken   int64 `json:"cache_write_pico_usd_per_token"`
	CacheWrite1hPicoUSDPerToken int64 `json:"cache_write_1h_pico_usd_per_token"`
}

type exportedPrice struct {
	exportedRates
	USInferenceGeo *exportedRates `json:"us_inference_geo,omitempty"`
}

type exportedLongContext struct {
	ThresholdTokens int `json:"threshold_tokens"`
	exportedPrice
	Above *exportedLongContext `json:"above,omitempty"`
}

type exportedFastPrice struct {
	exportedPrice
	LongContext *exportedLongContext `json:"long_context,omitempty"`
}

type exportedModel struct {
	ID          string               `json:"id"`
	Routable    bool                 `json:"routable"`
	Tier        string               `json:"tier"`
	Provider    string               `json:"provider"`
	Vendor      string               `json:"vendor"`
	RosterID    string               `json:"roster_id,omitempty"`
	Price       *exportedPrice       `json:"price"`
	FastPrice   *exportedFastPrice   `json:"fast_price,omitempty"`
	LongContext *exportedLongContext `json:"long_context,omitempty"`
}

type exportedRewrite struct {
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
}

type exportedModelIDRules struct {
	TrimmedCharacters string              `json:"trimmed_characters"`
	Lowercase         string              `json:"lowercase"`
	RemovedCharacters string              `json:"removed_characters"`
	ReplacementSyntax string              `json:"replacement_syntax"`
	CandidateStages   [][]exportedRewrite `json:"candidate_stages"`
	Examples          []exportedExample   `json:"examples"`
}

type exportedExample struct {
	Input      string   `json:"input"`
	Candidates []string `json:"candidates"`
}

var modelIDRuleExampleInputs = []string{
	" Claude-Sonnet-4.6 ",
	"anthropic/claude-opus-4-5-20251101",
	"us.anthropic.claude-sonnet-4-5-20250929-v1:0",
	"claude-3.7-sonnet",
	"gpt-5.4-pro",
	"gpt-5.5-codex",
	"gpt-5.4-mini-2026-03-17",
	"claude-opus-4-8-thinking-high",
	"claude-sonnet-4-5 (thinking)",
	"deepseek-v3-0731",
	"claude-opus-4-6[1m]",
	"gemini-3-pro:free",
	"qwen/qwen3.8-max",
}

type catalogExport struct {
	PricingVersion string               `json:"pricing_version"`
	Models         []exportedModel      `json:"models"`
	Aliases        map[string]string    `json:"aliases"`
	DisplayGroups  map[string]string    `json:"display_groups"`
	ModelIDRules   exportedModelIDRules `json:"model_id_rules"`
}

func buildCatalogExport() ([]byte, error) {
	export := catalogExport{Aliases: map[string]string{}, DisplayGroups: catalog.SpendReportingDisplayGroups, ModelIDRules: exportModelIDRules()}
	maps.Copy(export.Aliases, catalog.SpendReportingAliases)
	maps.Copy(export.Aliases, catalog.SpendReportingLabelAliases)
	for _, modelGroup := range []struct {
		models   []catalog.Model
		routable bool
	}{{catalog.Models, true}, {catalog.SpendReportingModels, false}} {
		for _, model := range modelGroup.models {
			exported, err := exportModel(model, modelGroup.routable)
			if err != nil {
				return nil, err
			}
			export.Models = append(export.Models, exported)
		}
	}
	for _, label := range catalog.SpendReportingLabels {
		export.Models = append(export.Models, exportedModel{ID: label.ID, Vendor: label.Vendor})
	}
	sort.Slice(export.Models, func(i, j int) bool { return export.Models[i].ID < export.Models[j].ID })
	canonical, err := json.Marshal(export)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonical)
	export.PricingVersion = fmt.Sprintf("catalog-sha256:%x", sum[:8])
	encoded, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func reportingTier(model catalog.Model) (catalog.Tier, error) {
	successorID, retired := catalog.RetiredModels[model.ID]
	if model.Tier != catalog.TierUnknown || !retired {
		return model.Tier, nil
	}
	successor, ok := catalog.ByID(successorID)
	if !ok {
		return catalog.TierUnknown, fmt.Errorf("retired model %s names successor %s, which is not in the catalog", model.ID, successorID)
	}
	return successor.Tier, nil
}

func exportModel(model catalog.Model, routable bool) (exportedModel, error) {
	primary := model.Providers[0]
	price, err := exportPrice(primary.Price, primary.Provider)
	if err != nil {
		return exportedModel{}, fmt.Errorf("model %s: %w", model.ID, err)
	}
	tier, err := reportingTier(model)
	if err != nil {
		return exportedModel{}, err
	}
	rosterID := armid.ForModel(model)
	exported := exportedModel{
		ID:       model.ID,
		Routable: routable,
		Tier:     tier.String(),
		Provider: primary.Provider,
		Vendor:   modelVendor(model.ID, rosterID, primary.Provider),
		RosterID: rosterID,
		Price:    &price,
	}
	if exported.LongContext, err = exportLongContext(primary.Price, primary.Provider); err != nil {
		return exportedModel{}, fmt.Errorf("model %s long context: %w", model.ID, err)
	}
	fastPricing, hasFastPricing := primary.FastPricing()
	if !hasFastPricing {
		return exported, nil
	}
	fastPrice, err := exportPrice(fastPricing, primary.Provider)
	if err != nil {
		return exportedModel{}, fmt.Errorf("model %s fast price: %w", model.ID, err)
	}
	fastLongContext, err := exportLongContext(fastPricing, primary.Provider)
	if err != nil {
		return exportedModel{}, fmt.Errorf("model %s fast long context: %w", model.ID, err)
	}
	exported.FastPrice = &exportedFastPrice{exportedPrice: fastPrice, LongContext: fastLongContext}
	return exported, nil
}

func exportLongContext(price catalog.Pricing, provider string) (*exportedLongContext, error) {
	return exportLongContextStep(price, price.LongContext, provider)
}

func exportLongContextStep(price catalog.Pricing, step *catalog.LongContextPricing, provider string) (*exportedLongContext, error) {
	if step == nil {
		return nil, nil
	}
	longContextPrice, err := exportPrice(price.ForInputTokens(step.ThresholdTokens+1), provider)
	if err != nil {
		return nil, err
	}
	above, err := exportLongContextStep(price, step.Above, provider)
	if err != nil {
		return nil, err
	}
	return &exportedLongContext{ThresholdTokens: step.ThresholdTokens, exportedPrice: longContextPrice, Above: above}, nil
}

func modelVendor(modelID, rosterID, primaryProvider string) string {
	for _, namespacedID := range []string{modelID, rosterID} {
		if vendor, _, namespaced := strings.Cut(namespacedID, "/"); namespaced {
			return vendor
		}
	}
	return primaryProvider
}

func exportPrice(price catalog.Pricing, provider string) (exportedPrice, error) {
	rates, err := exportRates(price, provider, 1)
	if err != nil {
		return exportedPrice{}, err
	}
	exported := exportedPrice{exportedRates: rates}
	if geoMultiplier := price.EffectiveUSInferenceGeoMultiplier(); geoMultiplier != 1 {
		geoRates, err := exportRates(price, provider, geoMultiplier)
		if err != nil {
			return exportedPrice{}, err
		}
		exported.USInferenceGeo = &geoRates
	}
	return exported, nil
}

func exportRates(price catalog.Pricing, provider string, geoMultiplier float64) (exportedRates, error) {
	inputUSDPer1M := price.InputUSDPer1M * geoMultiplier
	var rates exportedRates
	var err error
	for _, rate := range []struct {
		target    *int64
		usdPer1M  float64
		rateLabel string
	}{
		{&rates.InputPicoUSDPerToken, inputUSDPer1M, "input"},
		{&rates.OutputPicoUSDPerToken, price.OutputUSDPer1M * geoMultiplier, "output"},
		{&rates.CacheReadPicoUSDPerToken, inputUSDPer1M * price.EffectiveCacheReadMultiplier(), "cache read"},
		{&rates.CacheWritePicoUSDPerToken, inputUSDPer1M * price.EffectiveCacheWriteMultiplier(), "cache write"},
		{&rates.CacheWrite1hPicoUSDPerToken, inputUSDPer1M * price.EffectiveCacheWrite1hMultiplier(provider), "1h cache write"},
	} {
		if *rate.target, err = picoUSDPerToken(rate.usdPer1M); err != nil {
			return exportedRates{}, fmt.Errorf("%s rate: %w", rate.rateLabel, err)
		}
	}
	return rates, nil
}

func picoUSDPerToken(usdPer1M float64) (int64, error) {
	scaled := usdPer1M * picoUSDPerTokenPerUSDPer1M
	rounded := math.Round(scaled)
	if math.Abs(scaled-rounded) > floatNoisePicoUSD || rounded < 0 || rounded > math.MaxInt64/2 {
		return 0, fmt.Errorf("$%v per 1M tokens is not a whole number of pico-USD per token", usdPer1M)
	}
	return int64(rounded), nil
}

func exportModelIDRules() exportedModelIDRules {
	rules := exportedModelIDRules{
		TrimmedCharacters: catalog.ModelIDTrimmedCharacters,
		RemovedCharacters: catalog.ModelIDRemovedCharacters,
		Lowercase:         "ascii",
		ReplacementSyntax: "${N} inserts capture group N; every other character is literal",
	}
	for _, input := range modelIDRuleExampleInputs {
		rules.Examples = append(rules.Examples, exportedExample{Input: input, Candidates: catalog.ModelIDCandidates(input)})
	}
	for _, stage := range catalog.ModelIDCandidateStages {
		rewrites := make([]exportedRewrite, 0, len(stage))
		for _, rewrite := range stage {
			rewrites = append(rewrites, exportedRewrite{Pattern: rewrite.Pattern, Replacement: rewrite.Replacement})
		}
		rules.CandidateStages = append(rules.CandidateStages, rewrites)
	}
	return rules
}
