package translate

func schemaContainsDefinitionsOrRefs(node any) bool {
	return containsDefinitionsOrRefs(node, atKeywords)
}

func containsDefinitionsOrRefs(node any, at schemaPosition) bool {
	if at == atInstanceData {
		return false
	}
	switch typed := node.(type) {
	case map[string]any:
		for key, child := range typed {
			if at == atKeywords && (key == "$ref" || at.isDefinitionCatalog(key)) {
				return true
			}
			if containsDefinitionsOrRefs(child, at.child(key)) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsDefinitionsOrRefs(child, at) {
				return true
			}
		}
	}
	return false
}
