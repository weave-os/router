package policy

import "weave-os/router/internal/router/catalog"

func (r *Resolver) withSuccessorsUnderRetiredArms(resolved ResolvedCandidates) ResolvedCandidates {
	for retired, successor := range catalog.RetiredModels {
		retiredModel, known := catalog.PricedModel(retired)
		successorModel, serving := catalog.ByID(successor)
		if !known || !serving {
			continue
		}
		successorRosterID, retiredRosterID := r.mapper(successorModel), r.mapper(retiredModel)
		if retiredRosterID == "" || successorRosterID == "" {
			continue
		}
		if resolved.retiredArmSuccessor == nil {
			resolved.retiredArmSuccessor = make(map[string]string, len(catalog.RetiredModels))
		}
		resolved.retiredArmSuccessor[retiredRosterID] = successorRosterID
		binding, offered := resolved.ByRosterID[successorRosterID]
		if !offered {
			continue
		}
		if _, taken := resolved.ByRosterID[retiredRosterID]; taken {
			continue
		}
		resolved.ByRosterID[retiredRosterID] = binding
		resolved.retiredRosterIDs = append(resolved.retiredRosterIDs, retiredRosterID)
	}
	return resolved
}
