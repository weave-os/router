package translate

var routerHelpTokens = [...]string{
	"/router-help",
	"$router-help",
}

func (e *RequestEnvelope) ExtractRouterHelpCommand() bool {
	return e.extractLeadingCommand(parseRouterHelpCommand)
}

func parseRouterHelpCommand(text string) (found bool, stripped string) {
	return parseBareDirective(text, routerHelpTokens[:])
}
