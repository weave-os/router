package catalog

import "fmt"

var RetiredModels = map[string]string{
	"claude-fable-5-1":           "claude-fable-5-2",
	"inclusionai/ling-3.0-flash": "inclusionai/ling-3.2-flash",
}

func CurrentModelID(id string) string {
	for _, candidate := range append([]string{id}, ModelIDCandidates(id)...) {
		if successor, retired := RetiredModels[candidate]; retired {
			return successor
		}
	}
	return id
}

var successorTiers = mustSuccessorTiers(RetiredModels, Models)

func ReportingTier(model Model) Tier {
	if tier, retired := successorTiers[model.ID]; retired && model.Tier == TierUnknown {
		return tier
	}
	return model.Tier
}

func mustSuccessorTiers(retired map[string]string, models []Model) map[string]Tier {
	tiers, err := successorTiersFor(retired, models)
	if err != nil {
		panic(err)
	}
	return tiers
}

func successorTiersFor(retired map[string]string, models []Model) (map[string]Tier, error) {
	modelTiers := make(map[string]Tier, len(models))
	for _, m := range models {
		modelTiers[m.ID] = m.Tier
	}
	tiers := make(map[string]Tier, len(retired))
	for retiredID, successorID := range retired {
		tier, ok := modelTiers[successorID]
		if !ok {
			return nil, fmt.Errorf("retired model %s names successor %s, which is not in the catalog", retiredID, successorID)
		}
		if tier == TierUnknown {
			return nil, fmt.Errorf("retired model %s names successor %s, which has no tier", retiredID, successorID)
		}
		tiers[retiredID] = tier
	}
	return tiers, nil
}
