package selection

import (
	"fmt"
	"maps"
	"slices"
	"sort"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
)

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

const defaultDistributionGrid = 21

func RoutingDistributionWithOptions(roster *rosterdata.Roster, gridN int, opts DistributionOptions) ([]router.DistributionPoint, error) {
	if roster == nil {
		return nil, fmt.Errorf("roster is nil")
	}
	if gridN <= 0 {
		gridN = defaultDistributionGrid
	}
	if gridN < 2 {
		return nil, fmt.Errorf("gridN must be >= 2, got %d", gridN)
	}
	if len(roster.Clusters) == 0 {
		return nil, fmt.Errorf("roster has no clusters")
	}

	buckets := distributionBuckets(roster)
	points := make([]router.DistributionPoint, 0, gridN)
	for i := 0; i < gridN; i++ {
		qualityBias := float64(i) / float64(gridN-1)
		point, err := projectDistributionPoint(roster, buckets, qualityBias, opts)
		if err != nil {
			return nil, err
		}
		points = append(points, point)
	}
	return points, nil
}

func projectDistributionPoint(roster *rosterdata.Roster, buckets []BucketWeight, qualityBias float64, opts DistributionOptions) (router.DistributionPoint, error) {
	point, ok := projectDistributionPass(roster, buckets, qualityBias, opts, false)
	if !ok && len(opts.AutomaticExcludedModels) > 0 {
		point, ok = projectDistributionPass(roster, buckets, qualityBias, opts, true)
	}
	if !ok {
		return router.DistributionPoint{}, fmt.Errorf("exclusions leave no eligible candidates: %w", router.ErrNoEligibleProvider)
	}
	return point, nil
}

func projectDistributionPass(roster *rosterdata.Roster, buckets []BucketWeight, qualityBias float64, opts DistributionOptions, allowAutomaticExcluded bool) (router.DistributionPoint, bool) {
	weights := make(map[string]float64)
	prices := make(map[string]float64)
	totalWeight := 0.0
	for _, bucket := range buckets {
		candidates := clusterDistributionCandidates(roster.Clusters[bucket.Cluster], bucket.Harness, opts, allowAutomaticExcluded, prices)
		pick, _, ok := SelectGroupsWithPreference(
			roster,
			[]Group{{Label: bucket.Cluster}},
			string(bucket.Harness),
			candidates,
			&qualityBias,
		)
		if !ok {
			continue
		}
		totalWeight += bucket.Weight
		weights[hmm.CatalogIDForRoster(pick.Arm)] += bucket.Weight
	}
	if totalWeight == 0 {
		return router.DistributionPoint{}, false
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
	}, true
}

func distributionBuckets(roster *rosterdata.Roster) []BucketWeight {
	covered := make(map[string]struct{}, len(roster.Clusters))
	buckets := make([]BucketWeight, 0, len(ProductionBucketWeights))
	coveredWeight := 0.0
	for _, cell := range ProductionBucketWeights {
		if _, ok := roster.Clusters[cell.Cluster]; !ok {
			continue
		}
		buckets = append(buckets, cell)
		covered[cell.Cluster] = struct{}{}
		coveredWeight += cell.Weight
	}
	extraWeight := 1.0
	if len(covered) > 0 {
		extraWeight = coveredWeight / float64(len(covered))
	}
	for _, label := range slices.Sorted(maps.Keys(roster.Clusters)) {
		if _, ok := covered[label]; ok {
			continue
		}
		buckets = append(buckets, BucketWeight{Cluster: label, Weight: extraWeight})
	}
	return buckets
}

func clusterDistributionCandidates(
	clusterRoster rosterdata.Cluster,
	harness rosterdata.Harness,
	opts DistributionOptions,
	allowAutomaticExcluded bool,
	prices map[string]float64,
) map[string]struct{} {
	arms, _ := ArmOrder(clusterRoster, string(harness))
	filter := router.Candidates{
		AllowedModels:           opts.AllowedModels,
		ExcludedModels:          opts.ExcludedModels,
		AutomaticExcludedModels: opts.AutomaticExcludedModels,
	}
	candidates := make(map[string]struct{}, len(arms))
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
		if _, violated := filter.HardFilterViolation(catalogID); violated {
			continue
		}
		if !allowAutomaticExcluded && filter.AutomaticallyExcludes(catalogID) {
			continue
		}
		price, ok := eligibleServingPrice(model, opts.ExcludedProviders)
		if !ok {
			continue
		}
		prices[catalogID] = price
		candidates[baseRosterID] = struct{}{}
	}
	return candidates
}

func eligibleServingPrice(model catalog.Model, excludedProviders map[string]struct{}) (float64, bool) {
	providerPolicy := policy.ManagedProviderPolicy()
	for _, binding := range catalog.RoutableBindings(model) {
		if !providerPolicy.Allows(binding.Provider) {
			continue
		}
		if _, excluded := excludedProviders[binding.Provider]; excluded {
			continue
		}
		return binding.Price.InputUSDPer1M / 1000, true
	}
	return 0, false
}
