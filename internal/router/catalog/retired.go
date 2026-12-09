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

func ReportingTier(model Model) (Tier, error) {
	successorID, retired := RetiredModels[model.ID]
	if model.Tier != TierUnknown || !retired {
		return model.Tier, nil
	}
	successor, ok := ByID(successorID)
	if !ok {
		return TierUnknown, fmt.Errorf("retired model %s names successor %s, which is not in the catalog", model.ID, successorID)
	}
	if successor.Tier == TierUnknown {
		return TierUnknown, fmt.Errorf("retired model %s names successor %s, which has no tier", model.ID, successorID)
	}
	return successor.Tier, nil
}
