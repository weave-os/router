package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"

	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/catalog"
)

const catalogExportPath = "export/model_catalog.json"

type exportedPrice struct {
	InputUSDPerMillion   float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion  float64 `json:"output_usd_per_million"`
	CacheReadMultiplier  float64 `json:"cache_read_multiplier"`
	CacheWriteMultiplier float64 `json:"cache_write_multiplier"`
}

type exportedLongContext struct {
	ThresholdTokens int `json:"threshold_tokens"`
	exportedPrice
}

type exportedModel struct {
	ID          string               `json:"id"`
	Routable    bool                 `json:"routable"`
	Tier        string               `json:"tier"`
	Provider    string               `json:"provider"`
	RosterID    string               `json:"roster_id,omitempty"`
	Price       exportedPrice        `json:"price"`
	LongContext *exportedLongContext `json:"long_context,omitempty"`
}

type exportedRewrite struct {
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
}

type exportedModelIDRules struct {
	TrimmedCharacters string              `json:"trimmed_characters"`
	RemovedCharacters string              `json:"removed_characters"`
	CandidateStages   [][]exportedRewrite `json:"candidate_stages"`
}

type catalogExport struct {
	PricingVersion string               `json:"pricing_version"`
	Models         []exportedModel      `json:"models"`
	Aliases        map[string]string    `json:"aliases"`
	ModelIDRules   exportedModelIDRules `json:"model_id_rules"`
}

func buildCatalogExport() ([]byte, error) {
	export := catalogExport{Aliases: catalog.SpendReportingAliases, ModelIDRules: exportModelIDRules()}
	for _, model := range catalog.Models {
		export.Models = append(export.Models, exportModel(model, true))
	}
	for _, model := range catalog.SpendReportingModels {
		export.Models = append(export.Models, exportModel(model, false))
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
	exported := exportedModel{
		ID:       model.ID,
		Routable: routable,
		Tier:     model.Tier.String(),
		Provider: primary.Provider,
		RosterID: armid.ForModel(model),
		Price:    exportPrice(primary.Price.InputUSDPer1M, primary.Price.OutputUSDPer1M, primary.Price.EffectiveCacheReadMultiplier(), primary.Price.EffectiveCacheWriteMultiplier()),
	}
	if longContext := primary.Price.LongContext; longContext != nil {
		exported.LongContext = &exportedLongContext{
			ThresholdTokens: longContext.ThresholdTokens,
			exportedPrice:   exportPrice(longContext.InputUSDPer1M, longContext.OutputUSDPer1M, longContext.CacheReadMultiplier, longContext.CacheWriteMultiplier),
		}
	}
	return exported
}

func exportPrice(input, output, cacheRead, cacheWrite float64) exportedPrice {
	return exportedPrice{InputUSDPerMillion: input, OutputUSDPerMillion: output, CacheReadMultiplier: cacheRead, CacheWriteMultiplier: cacheWrite}
}

func exportModelIDRules() exportedModelIDRules {
	rules := exportedModelIDRules{TrimmedCharacters: catalog.ModelIDTrimmedCharacters, RemovedCharacters: catalog.ModelIDRemovedCharacters}
	for _, stage := range catalog.ModelIDCandidateStages {
		rewrites := make([]exportedRewrite, 0, len(stage))
		for _, rewrite := range stage {
			rewrites = append(rewrites, exportedRewrite{Pattern: rewrite.Pattern, Replacement: rewrite.Replacement})
		}
		rules.CandidateStages = append(rules.CandidateStages, rewrites)
	}
	return rules
}
