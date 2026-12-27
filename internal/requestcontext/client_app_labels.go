package requestcontext

func CompletionLogClientApp(id ClientIdentity) string {
	if id.ClientApp == "" {
		return ""
	}
	if id.Eval {
		return "eval"
	}
	switch id.ClientApp {
	case ClientAppClaudeCode:
		return ClientAppClaudeCode
	case ClientAppCodex:
		return ClientAppCodex
	case ClientAppCursor:
		return ClientAppCursor
	case ClientAppGeminiCLI:
		return ClientAppGeminiCLI
	case ClientAppOpencode:
		return ClientAppOpencode
	case ClientAppAntigravity:
		return ClientAppAntigravity
	case ClientAppFreeHand:
		return ClientAppFreeHand
	case ClientAppDevinDesktop:
		return ClientAppDevinDesktop
	default:
		return "other"
	}
}

func SupportsRoutingMarker(clientApp string) bool {
	switch clientApp {
	case ClientAppClaudeCode,
		ClientAppCodex,
		ClientAppCopilot,
		ClientAppCursor,
		ClientAppGeminiCLI,
		ClientAppOpencode,
		ClientAppPi,
		ClientAppAntigravity,
		ClientAppFreeHand,
		ClientAppDevinDesktop:
		return true
	default:
		return false
	}
}

func SupportsResponsesTerminalSurfaces(clientApp string) bool {
	return clientApp == ClientAppCodex || clientApp == ClientAppOpencode
}

func DirectivePrefix(clientApp string) string {
	if clientApp == ClientAppCodex {
		return "$"
	}
	return "/"
}
