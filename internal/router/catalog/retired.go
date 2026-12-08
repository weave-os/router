package catalog

var RetiredModels = map[string]string{
	"claude-fable-5-1": "claude-fable-5-2",
}

func CurrentModelID(id string) string {
	if successor, retired := RetiredModels[id]; retired {
		return successor
	}
	return id
}
