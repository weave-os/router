package catalog

var weaveAutoSubagentStandInModels = map[string]bool{
	"claude-opus-5-5": true,
}

func IsWeaveAutoSubagentStandIn(model string) bool {
	return weaveAutoSubagentStandInModels[model]
}
