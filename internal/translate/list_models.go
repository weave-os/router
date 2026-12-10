package translate

var listModelsTokens = [...]string{
	"/list-models",
	"$list-models",
	// A force-model directive with no model name has nothing to pin, so it is
	// answered with the forceable models instead of reaching the model as
	// plain text.
	"/force-model",
	"$force-model",
	"/fm",
	"$fm",
}

func (e *RequestEnvelope) ExtractListModelsCommand() bool {
	return e.extractLeadingCommand(parseListModelsCommand)
}

func parseListModelsCommand(text string) (found bool, stripped string) {
	return parseBareDirective(text, listModelsTokens[:])
}
