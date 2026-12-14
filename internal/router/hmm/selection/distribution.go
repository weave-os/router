package selection

import (
	"fmt"
	"sort"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/rosterdata"
)

const defaultDistributionGrid = 21

type BucketWeight struct {
	Harness rosterdata.Harness
	Cluster string
	Weight  float64
}

type DistributionOptions struct {
	ExcludedModels          map[string]struct{}
	ExcludedProviders       map[string]struct{}
	AllowedModels           map[string]struct{}
	AutomaticExcludedModels map[string]struct{}
	Boundary                eligibility.Boundary
}

var ProductionBucketWeights = []BucketWeight{
	{Harness: rosterdata.HarnessClaudeCode, Cluster: "low", Weight: 0.128275},
	{Harness: rosterdata.HarnessClaudeCode, Cluster: "medium", Weight: 0.140764},
	{Harness: rosterdata.HarnessClaudeCode, Cluster: "high", Weight: 0.179149},
	{Harness: rosterdata.HarnessClaudeCode, Cluster: "maximum", Weight: 0.003961},
	{Harness: rosterdata.HarnessCodex, Cluster: "low", Weight: 0.067176},
	{Harness: rosterdata.HarnessCodex, Cluster: "medium", Weight: 0.069660},
	{Harness: rosterdata.HarnessCodex, Cluster: "high", Weight: 0.183610},
	{Harness: rosterdata.HarnessCodex, Cluster: "maximum", Weight: 0.010142},
	{Harness: "", Cluster: "low", Weight: 0.050424},
	{Harness: "", Cluster: "medium", Weight: 0.046883},
	{Harness: "", Cluster: "high", Weight: 0.116764},
	{Harness: "", Cluster: "maximum", Weight: 0.003191},
}

func RoutingDistribution(roster *rosterdata.Roster, gridN int, excludedModels, excludedProviders map[string]struct{}) ([]router.DistributionPoint, error) {
	return RoutingDistributionWithOptions(roster, gridN, DistributionOptions{
		ExcludedModels:    excludedModels,
		ExcludedProviders: excludedProviders,
	})
}

func RoutingDistributionWithOptions(roster *rosterdata.Roster, gridN int, opts DistributionOptions) ([]router.DistributionPoint, error) {
	if roster == nil || !isDynamicRoster(roster) {
		return nil, fmt.Errorf("HMM routing distribution requires a dynamic roster or compiled serving policy")
	}
	if gridN < 2 {
		gridN = defaultDistributionGrid
	}
	buckets := distributionBuckets(roster)
	points := make([]router.DistributionPoint, 0, gridN)
	for gridIndex := 0; gridIndex < gridN; gridIndex++ {
		qualityBias := float64(gridIndex) / float64(gridN-1)
		point, err := projectDistributionPoint(roster, buckets, qualityBias, opts)
		if err != nil {
			return nil, err
		}
		points = append(points, point)
	}
	return points, nil
}

func projectDistributionPoint(roster *rosterdata.Roster, buckets []BucketWeight, qualityBias float64, opts DistributionOptions) (router.DistributionPoint, error) {
	weights := make(map[string]float64)
	prices := make(map[string]float64)
	totalWeight := 0.0
	for _, bucket := range buckets {
		clusterRoster := roster.Clusters[bucket.Cluster]
		hardCandidates, softCandidates := clusterDistributionCandidates(clusterRoster, bucket.Harness, opts, prices)
		pick, _, ok := SelectGroupsWithPreference(
			roster,
			[]Group{{Label: bucket.Cluster}},
			string(bucket.Harness),
			hardCandidates,
			&qualityBias,
		)
		if !ok && len(softCandidates) > len(hardCandidates) {
			pick, _, ok = SelectGroupsWithPreference(
				roster,
				[]Group{{Label: bucket.Cluster}},
				string(bucket.Harness),
				softCandidates,
				&qualityBias,
			)
		}
		if !ok {
			continue
		}
		totalWeight += bucket.Weight
		weights[hmm.CatalogIDForRoster(pick.Arm)] += bucket.Weight
	}
	if totalWeight == 0 {
		return router.DistributionPoint{}, fmt.Errorf("exclusions leave no eligible candidates: %w", router.ErrNoEligibleProvider)
	}
	modelShares := make([]router.ModelShare, 0, len(weights))
	projectedCost := 0.0
	for model, weight := range weights {
		share := weight / totalWeight
		modelShares = append(modelShares, router.ModelShare{Model: model, Share: share})
		projectedCost += share * prices[model]
	}
	sort.Slice(modelShares, func(i, j int) bool {
		if modelShares[i].Share != modelShares[j].Share {
			return modelShares[i].Share > modelShares[j].Share
		}
		return modelShares[i].Model < modelShares[j].Model
	})
	return router.DistributionPoint{
		QualityBias:                qualityBias,
		Models:                     modelShares,
		ProjectedCostPer1KInputUSD: projectedCost,
	}, nil
}

func distributionBuckets(roster *rosterdata.Roster) []BucketWeight {
	covered := make(map[string]struct{}, len(roster.Clusters))
	buckets := make([]BucketWeight, 0, len(ProductionBucketWeights))
	for _, cell := range ProductionBucketWeights {
		if _, ok := roster.Clusters[cell.Cluster]; !ok {
			continue
		}
		buckets = append(buckets, cell)
		covered[cell.Cluster] = struct{}{}
	}
	var extra []string
	for label := range roster.Clusters {
		if _, ok := covered[label]; !ok {
			extra = append(extra, label)
		}
	}
	sort.Strings(extra)
	for _, label := range extra {
		buckets = append(buckets, BucketWeight{Cluster: label, Weight: 1.0})
	}
	return buckets
}

func clusterDistributionCandidates(
	clusterRoster rosterdata.Cluster,
	harness rosterdata.Harness,
	opts DistributionOptions,
	prices map[string]float64,
) (hard, soft map[string]struct{}) {
	arms, _ := ArmOrder(clusterRoster, string(harness))
	hard = make(map[string]struct{}, len(arms))
	soft = make(map[string]struct{}, len(arms))
	for _, arm := range arms {
		baseRosterID, _ := hmm.SplitEffort(arm)
		catalogID := hmm.CatalogIDForRoster(baseRosterID)
		model, ok := catalog.ByID(catalogID)
		if !ok || model.ForceModelOnly {
			continue
		}
		if catalog.CheckEligibility(opts.Boundary, catalogID) != nil {
			continue
		}
		if len(opts.AllowedModels) > 0 {
			if _, allowed := opts.AllowedModels[catalogID]; !allowed {
				continue
			}
		}
		if _, excluded := opts.ExcludedModels[catalogID]; excluded {
			continue
		}
		price, ok := eligibleServingPrice(model, opts.ExcludedProviders)
		if !ok {
			continue
		}
		prices[catalogID] = price
		soft[baseRosterID] = struct{}{}
		if _, autoExcluded := opts.AutomaticExcludedModels[catalogID]; !autoExcluded {
			hard[baseRosterID] = struct{}{}
		}
	}
	return hard, soft
}

func eligibleServingPrice(model catalog.Model, excludedProviders map[string]struct{}) (float64, bool) {
	for _, binding := range model.Providers {
		if binding.ForceModelOnly || binding.SubscriptionOverflowOnly {
			continue
		}
		if _, excluded := excludedProviders[binding.Provider]; excluded {
			continue
		}
		return binding.Price.InputUSDPer1M / 1000, true
	}
	return 0, false
}
