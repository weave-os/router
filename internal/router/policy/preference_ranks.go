package policy

func preferenceRanks(models []string) map[string]*int {
	ranks := make(map[string]*int, len(models))
	for rank, model := range models {
		if _, exists := ranks[model]; exists {
			continue
		}
		rankCopy := rank
		ranks[model] = &rankCopy
	}
	return ranks
}
