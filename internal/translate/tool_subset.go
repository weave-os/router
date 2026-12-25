package translate

func openAIToolSubset(body []byte) bool {
	_, _, ok := openAIAllowedTools(body)
	return ok
}
