package catalog

var RetiredModels = map[string]string{
	"claude-fable-5-1": "claude-fable-5-2",
}

func CurrentModelID(id string) string {
	for _, candidate := range append([]string{id}, ModelIDCandidates(id)...) {
		if successor, retired := RetiredModels[candidate]; retired {
			return successor
		}
	}
	return id
}
