package translate

// toolResultErrorText preserves the Anthropic tool_result is_error flag for
// downstream formats that have no error field of their own (OpenAI Chat
// Completions, OpenAI Responses, Gemini). Without it, a failed tool call
// reads as a success to the routed model.
func toolResultErrorText(isError bool, text string) string {
	if !isError {
		return text
	}
	if text != "" {
		return "[tool error] " + text
	}
	return "[tool error] The tool call failed and returned no output."
}
