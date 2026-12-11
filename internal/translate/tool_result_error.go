package translate

func toolResultErrorText(isError bool, text string) string {
	if !isError {
		return text
	}
	if text != "" {
		return "[tool error] " + text
	}
	return "[tool error] The tool call failed and returned no output."
}
