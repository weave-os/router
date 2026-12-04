package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"

	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/catalog"
)

const catalogExportPath = "export/model_catalog.json"

type exportedPrice struct {
	InputUSDPerMillion       float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion      float64 `json:"output_usd_per_million"`
	CacheReadMultiplier      float64 `json:"cache_read_multiplier"`
	CacheWriteMultiplier     float64 `json:"cache_write_multiplier"`
	CacheWrite1hMultiplier   float64 `json:"cache_write_1h_multiplier"`
	USInferenceGeoMultiplier float64 `json:"us_inference_geo_multiplier"`
}

type exportedLongContext struct {
	ThresholdTokens int `json:"threshold_tokens"`
	exportedPrice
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
	ModelIDRules   exportedModelIDRules `json:"model_id_rules"`
}

func buildCatalogExport() ([]byte, error) {
	export := catalogExport{Aliases: map[string]string{}, ModelIDRules: exportModelIDRules()}
	maps.Copy(export.Aliases, catalog.SpendReportingAliases)
	maps.Copy(export.Aliases, catalog.SpendReportingLabelAliases)
	for _, model := range catalog.Models {
		export.Models = append(export.Models, exportModel(model, true))
	}
	for _, model := range catalog.SpendReportingModels {
		export.Models = append(export.Models, exportModel(model, false))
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

func exportModel(model catalog.Model, routable bool) exportedModel {
	primary := model.Providers[0]
	price := exportPrice(primary.Price, primary.Provider)
	exported := exportedModel{
		ID:       model.ID,
		Routable: routable,
		Tier:     model.Tier.String(),
		Provider: primary.Provider,
		Vendor:   modelVendor(model.ID, primary.Provider),
		RosterID: armid.ForModel(model),
		Price:    &price,
	}
	if fastPricing, ok := primary.FastPricing(); ok {
		exported.FastPrice = &exportedFastPrice{exportedPrice: exportPrice(fastPricing, primary.Provider), LongContext: exportLongContext(fastPricing, primary.Provider)}
	}
	exported.LongContext = exportLongContext(primary.Price, primary.Provider)
	return exported
}

func exportLongContext(price catalog.Pricing, provider string) *exportedLongContext {
	if price.LongContext == nil {
		return nil
	}
	return &exportedLongContext{
		ThresholdTokens: price.LongContext.ThresholdTokens,
		exportedPrice:   exportPrice(price.ForInputTokens(price.LongContext.ThresholdTokens+1), provider),
	}
}

func modelVendor(modelID, primaryProvider string) string {
	if vendor, _, namespaced := strings.Cut(modelID, "/"); namespaced {
		return vendor
	}
	return primaryProvider
}

func exportPrice(price catalog.Pricing, provider string) exportedPrice {
	return exportedPrice{
		InputUSDPerMillion:       price.InputUSDPer1M,
		OutputUSDPerMillion:      price.OutputUSDPer1M,
		CacheReadMultiplier:      price.EffectiveCacheReadMultiplier(),
		CacheWriteMultiplier:     price.EffectiveCacheWriteMultiplier(),
		CacheWrite1hMultiplier:   price.EffectiveCacheWrite1hMultiplier(provider),
		USInferenceGeoMultiplier: price.EffectiveUSInferenceGeoMultiplier(),
	}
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
