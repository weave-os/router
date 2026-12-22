package selection

import (
	"math"
	"slices"
	"sort"
	"strings"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/rosterdata"
)

type Pick struct {
	Group         string
	Arm           string
	FallbackDepth int
	HarnessOrder  bool
}

type Group struct {
	Label string
}

func ArmOrder(cluster rosterdata.Cluster, harness string) (order []string, harnessSpecific bool) {
	exactHarness := rosterdata.Harness(harness)
	if arms := cluster.ArmsByHarness[exactHarness]; len(arms) > 0 {
		return arms, true
	}
	normalizedHarness := rosterdata.Harness(strings.ReplaceAll(harness, "-", "_"))
	if arms := cluster.ArmsByHarness[normalizedHarness]; len(arms) > 0 {
		return arms, true
	}
	return cluster.Arms, false
}

func SelectGroupsWithPreference(roster *rosterdata.Roster, groups []Group, harness string, candidates map[string]struct{}, qualityBias *float64) (Pick, map[string]map[string]float32, bool) {
	pick, scoresByGroup, _, _, ok := SelectGroupsWithPreferences(roster, groups, harness, candidates, qualityBias, nil)
	return pick, scoresByGroup, ok
}

func SelectGroupsWithPreferences(
	roster *rosterdata.Roster,
	groups []Group,
	harness string,
	candidates map[string]struct{},
	qualityBias *float64,
	preferredModels []string,
) (Pick, map[string]map[string]float32, map[string]map[string]router.SelectionScoreComponents, map[string][]string, bool) {
	return SelectGroupsWithDomainPreferences(roster, groups, harness, candidates, qualityBias, preferredModels, nil, nil)
}

func SelectGroupsWithDomainPreferences(
	roster *rosterdata.Roster,
	groups []Group,
	harness string,
	candidates map[string]struct{},
	qualityBias *float64,
	preferredModels []string,
	evidence *DomainEvidence,
	profile DomainProfile,
) (Pick, map[string]map[string]float32, map[string]map[string]router.SelectionScoreComponents, map[string][]string, bool) {
	return selectGroups(roster, groups, harness, "", candidates, qualityBias, preferredModels, evidence, profile)
}

const (
	NoSubscriptionLadder    = "none"
	BothSubscriptionsLadder = "both"
)

func SelectGroupsWithSubscriptions(
	roster *rosterdata.Roster,
	groups []Group,
	harness string,
	subscriptionProviders []string,
	candidates map[string]struct{},
	qualityBias *float64,
	preferredModels []string,
	evidence *DomainEvidence,
	profile DomainProfile,
) (Pick, map[string]map[string]float32, map[string]map[string]router.SelectionScoreComponents, map[string][]string, bool) {
	if len(roster.SubscriptionLadders) == 0 {
		return selectGroups(roster, groups, harness, "", candidates, qualityBias, preferredModels, evidence, profile)
	}
	if len(subscriptionProviders) == 0 {
		return selectGroups(roster, groups, harness, NoSubscriptionLadder, candidates, qualityBias, preferredModels, evidence, profile)
	}
	ladderProvider := subscriptionLadder(roster, harness, selectableSubscriptionProviders(subscriptionProviders, candidates))
	if ladderProvider == "" {
		ladderProvider = subscriptionLadder(roster, harness, subscriptionProviders)
	}
	return selectGroups(roster, groups, harness, ladderProvider, candidates, qualityBias, preferredModels, evidence, profile)
}

func selectableSubscriptionProviders(subscriptionProviders []string, candidates map[string]struct{}) []string {
	selectable := make([]string, 0, len(subscriptionProviders))
	for _, provider := range subscriptionProviders {
		if hasCandidateFrom(provider, candidates) {
			selectable = append(selectable, provider)
		}
	}
	return selectable
}

func hasCandidateFrom(provider string, candidates map[string]struct{}) bool {
	for candidate := range candidates {
		if candidateProvider, _, ok := strings.Cut(candidate, "/"); ok && candidateProvider == provider {
			return true
		}
	}
	return false
}

func subscriptionLadder(roster *rosterdata.Roster, harness string, subscriptionProviders []string) string {
	_, hasBothLadder := roster.SubscriptionLadders[BothSubscriptionsLadder]
	if hasBothLadder && slices.Contains(subscriptionProviders, providers.ProviderAnthropic) && slices.Contains(subscriptionProviders, providers.ProviderOpenAI) {
		return BothSubscriptionsLadder
	}
	return SubscriptionLadderProvider(harness, subscriptionProviders)
}

func SubscriptionLadderProvider(harness string, subscriptionProviders []string) string {
	if native, ok := harnessSubscriptionProvider[rosterdata.Harness(strings.ReplaceAll(harness, "-", "_"))]; ok {
		if slices.Contains(subscriptionProviders, native) {
			return native
		}
		return ""
	}
	if len(subscriptionProviders) == 1 {
		return subscriptionProviders[0]
	}
	return ""
}

var harnessSubscriptionProvider = map[rosterdata.Harness]string{
	rosterdata.HarnessClaudeCode: providers.ProviderAnthropic,
	rosterdata.HarnessCodex:      providers.ProviderOpenAI,
}

func selectGroups(
	roster *rosterdata.Roster,
	groups []Group,
	harness string,
	ladderProvider string,
	candidates map[string]struct{},
	qualityBias *float64,
	preferredModels []string,
	evidence *DomainEvidence,
	profile DomainProfile,
) (Pick, map[string]map[string]float32, map[string]map[string]router.SelectionScoreComponents, map[string][]string, bool) {
	if evidence != nil && len(ScoredDomains(profile)) > 0 && validateDomainEvidence(evidence, roster) != nil {
		evidence = nil
	}
	scoresByGroup := make(map[string]map[string]float32, len(groups))
	componentsByGroup := make(map[string]map[string]router.SelectionScoreComponents, len(groups))
	ordersByGroup := make(map[string][]string, len(groups))
	hasPreferenceInputs := len(preferredModels) > 0
	for _, group := range groups {
		if cluster, ok := roster.Clusters[group.Label]; ok {
			scores, components, domainActive := scoresWithDomainPreferences(roster, group.Label, cluster, qualityBias, preferredModels, evidence, profile)
			scoresByGroup[group.Label] = scores
			componentsByGroup[group.Label] = components
			order, _ := ArmOrder(cluster, harness)
			order = preferenceOrder(roster, cluster, harness, order, qualityBias, hasPreferenceInputs || domainActive, scores)
			ordersByGroup[group.Label] = leadWith(order, roster.SubscriptionLadders[ladderProvider][group.Label])
		}
	}
	depth := 0
	for _, group := range groups {
		cluster, ok := roster.Clusters[group.Label]
		if !ok {
			depth++
			continue
		}
		_, harnessSpecific := ArmOrder(cluster, harness)
		order := ordersByGroup[group.Label]
		for _, arm := range order {
			baseID, _ := hmm.SplitEffort(arm)
			if _, eligible := candidates[baseID]; !eligible {
				continue
			}
			return Pick{Group: group.Label, Arm: arm, FallbackDepth: depth, HarnessOrder: harnessSpecific}, scoresByGroup, componentsByGroup, ordersByGroup, true
		}
		depth++
	}
	return Pick{}, scoresByGroup, componentsByGroup, ordersByGroup, false
}

func Scores(roster *rosterdata.Roster, label string, cluster rosterdata.Cluster, qualityBias *float64) map[string]float32 {
	neutral := roster.Ranking.QualityBiasNeutral
	if qualityBias == nil || *qualityBias == neutral || !isDynamicRoster(roster) {
		scores := make(map[string]float32, len(cluster.ArmScores))
		for arm, score := range cluster.ArmScores {
			scores[arm] = float32(score)
		}
		return scores
	}
	alpha := EffectiveAlpha(roster, label, *qualityBias)
	scores := make(map[string]float32, len(cluster.ArmIndices))
	for arm, indices := range cluster.ArmIndices {
		scores[arm] = float32(alpha*indices.WII - (1-alpha)*indices.WPI)
	}
	return scores
}

func EffectiveAlpha(roster *rosterdata.Roster, label string, qualityBias float64) float64 {
	qualityBias = math.Max(0, math.Min(1, qualityBias))
	neutral := roster.Ranking.QualityBiasNeutral
	defaultAlpha := roster.Ranking.Alpha[label]
	if qualityBias <= neutral {
		return roster.Ranking.AlphaMin[label] + (defaultAlpha-roster.Ranking.AlphaMin[label])*(qualityBias/neutral)
	}
	return defaultAlpha + (roster.Ranking.AlphaMax[label]-defaultAlpha)*((qualityBias-neutral)/(1-neutral))
}

func preferenceOrder(roster *rosterdata.Roster, cluster rosterdata.Cluster, harness string, order []string, qualityBias *float64, hasPreferenceInputs bool, scores map[string]float32) []string {
	if (qualityBias == nil || *qualityBias == roster.Ranking.QualityBiasNeutral || !isDynamicRoster(roster)) && !hasPreferenceInputs {
		return order
	}
	pins := append([]string(nil), cluster.ManualPinsByHarness[rosterdata.HarnessAll]...)
	pins = append(pins, harnessList(cluster.ManualPinsByHarness, harness)...)
	preferredVendors := harnessList(cluster.PreferredVendorsByHarness, harness)
	pinPosition := make(map[string]int, len(pins))
	for index, arm := range pins {
		pinPosition[arm] = index
	}
	positions := make(map[string]int, len(order))
	for index, arm := range order {
		positions[arm] = index
	}
	ranked := append([]string(nil), order...)
	sort.SliceStable(ranked, func(i, j int) bool {
		left, right := ranked[i], ranked[j]
		leftPin, leftPinned := pinPosition[left]
		rightPin, rightPinned := pinPosition[right]
		if leftPinned != rightPinned {
			return leftPinned
		}
		if leftPinned && leftPin != rightPin {
			return leftPin < rightPin
		}
		leftVendor := vendorRank(left, preferredVendors)
		rightVendor := vendorRank(right, preferredVendors)
		if leftVendor != rightVendor {
			return leftVendor < rightVendor
		}
		leftScore, leftScored := scores[left]
		rightScore, rightScored := scores[right]
		if leftScored != rightScored {
			return leftScored
		}
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		return positions[left] < positions[right]
	})
	return ranked
}

func scoresWithDomainPreferences(
	roster *rosterdata.Roster,
	label string,
	cluster rosterdata.Cluster,
	qualityBias *float64,
	preferredModels []string,
	evidence *DomainEvidence,
	profile DomainProfile,
) (map[string]float32, map[string]router.SelectionScoreComponents, bool) {
	scores := Scores(roster, label, cluster, qualityBias)
	corrections := make(map[string]float32)
	domainActive := false
	if domains := ScoredDomains(profile); evidence != nil && len(domains) > 0 {
		alpha := roster.Ranking.Alpha[label]
		if qualityBias != nil {
			alpha = EffectiveAlpha(roster, label, *qualityBias)
		}
		for arm, score := range scores {
			correction := float32(alpha * DomainInfluence * TaskQualityDelta(domains, evidence.Arms[arm]))
			corrections[arm] = correction
			scores[arm] = score + correction
			domainActive = domainActive || scores[arm] != score
		}
	}
	preferredModelBonus := roster.Preferences.PreferredModelBonus
	if preferredModelBonus == 0 {
		preferredModelBonus = 0.5
	}
	preferredRanks := preferenceRanks(preferredModels)
	componentsByArm := make(map[string]router.SelectionScoreComponents, len(scores))
	for arm, score := range scores {
		baseID, _ := hmm.SplitEffort(arm)
		catalogID := hmm.CatalogIDForRoster(baseID)
		components := router.SelectionScoreComponents{BaseScore: score - corrections[arm], TaskDomainCorrection: corrections[arm]}
		if rank, preferred := preferredRanks[catalogID]; preferred {
			components.PreferredModelBonus = float32(preferredModelBonus / float64(rank+1))
		}
		components.TotalScore = score + components.PreferredModelBonus
		scores[arm] = components.TotalScore
		componentsByArm[arm] = components
	}
	return scores, componentsByArm, domainActive
}

func leadWith(order []string, arm string) []string {
	if arm == "" {
		return order
	}
	led := make([]string, 0, len(order)+1)
	led = append(led, arm)
	for _, member := range order {
		if member != arm {
			led = append(led, member)
		}
	}
	return led
}

func preferenceRanks(models []string) map[string]int {
	ranks := make(map[string]int, len(models))
	for rank, model := range models {
		if _, exists := ranks[model]; !exists {
			ranks[model] = rank
		}
	}
	return ranks
}

func harnessList(values map[rosterdata.Harness][]string, harness string) []string {
	if exact := values[rosterdata.Harness(harness)]; len(exact) > 0 {
		return exact
	}
	return values[rosterdata.Harness(strings.ReplaceAll(harness, "-", "_"))]
}

func vendorRank(arm string, preferred []string) int {
	vendor := strings.SplitN(arm, "/", 2)[0]
	for index, candidate := range preferred {
		if vendor == candidate {
			return index
		}
	}
	return len(preferred)
}

func isDynamicRoster(roster *rosterdata.Roster) bool {
	return roster.SchemaVersion == rosterdata.SchemaVersionV7 || roster.SchemaVersion == rosterdata.SchemaVersionV75C || roster.SchemaVersion == rosterdata.SchemaVersionPolicyV1
}
