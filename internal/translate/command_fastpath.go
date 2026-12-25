package translate

import "bytes"

var (
	jsonEscapedSlashBytes             = []byte(`\/`)
	routerReasoningPrefixBytes        = []byte(routerReasoningItemIDPrefix + "_")
	geminiSignatureCarrierPrefixBytes = []byte(geminiSignatureCarrierIDPrefix + "_")
	routerCommandKeyBytes             = []byte("router_command")
	commandReferencePrefixBytes       = []byte("[weave-router-command-v")
	functionCallOutputTypeBytes       = []byte("function_call_output")
	customToolCallOutputTypeBytes     = []byte("custom_tool_call_output")

	routerToolCommandTokens = [...][]byte{
		[]byte("/force-model"),
		[]byte("$force-model"),
		[]byte("/fm "),
		[]byte("$fm "),
		[]byte("/force-parent"),
		[]byte("$force-parent"),
		[]byte("/unforce-model"),
		[]byte("$unforce-model"),
		[]byte("/ufm"),
		[]byte("$ufm"),
		[]byte("/router-feedback"),
		[]byte("$router-feedback"),
		[]byte("/rf"),
		[]byte("$rf"),
	}

	historicalDirectiveTokens = buildHistoricalDirectiveTokens()
)

func buildHistoricalDirectiveTokens() [][]byte {
	tokens := make([][]byte, 0, len(routerDirectives)*4+1)
	tokens = append(tokens, []byte("/model "))
	for _, directive := range routerDirectives {
		for _, name := range directive.names {
			tokens = append(tokens, []byte("/"+name), []byte("$"+name))
		}
	}
	return tokens
}

func bodyMayContainRouterReasoning(body []byte) bool {
	return bytes.Contains(body, routerReasoningPrefixBytes) ||
		bytes.Contains(body, geminiSignatureCarrierPrefixBytes) ||
		bytes.Contains(body, jsonUnicodeEscapeBytes)
}

func bodyMayContainCommandOutcome(body []byte) bool {
	return bytes.Contains(body, routerCommandKeyBytes) ||
		bytes.Contains(body, commandReferencePrefixBytes) ||
		bytes.Contains(body, jsonUnicodeEscapeBytes)
}

func bodyMayContainRouterToolCommand(body []byte) bool {
	if !bytes.Contains(body, functionCallOutputTypeBytes) &&
		!bytes.Contains(body, customToolCallOutputTypeBytes) &&
		!bytes.Contains(body, jsonUnicodeEscapeBytes) {
		return false
	}
	if bytes.Contains(body, jsonEscapedSlashBytes) || bytes.Contains(body, jsonUnicodeEscapeBytes) {
		return true
	}
	for _, token := range routerToolCommandTokens {
		if bytes.Contains(body, token) {
			return true
		}
	}
	return false
}

func bodyMayContainHistoricalDirective(body []byte) bool {
	if bytes.Contains(body, jsonEscapedSlashBytes) || bytes.Contains(body, jsonUnicodeEscapeBytes) {
		return true
	}
	for _, token := range historicalDirectiveTokens {
		if bytes.Contains(body, token) {
			return true
		}
	}
	return false
}
