package translate

func responsesSchemaFailureCode(budget *schemaRefBudget) string {
	if budget.exceeded {
		return "responses_function_schema_budget_exceeded"
	}
	return "responses_function_schema_native_only"
}

func schemaContainsDefinitionsOrRefs(node any) bool {
	var visit func(any) bool
	visit = func(value any) bool {
		switch typed := value.(type) {
		case map[string]any:
			if _, ok := typed["$ref"]; ok {
				return true
			}
			if _, ok := typed["$defs"]; ok {
				return true
			}
			if _, ok := typed["definitions"]; ok {
				return true
			}
			for key, child := range typed {
				if key == "properties" {
					if properties, ok := child.(map[string]any); ok {
						for _, propertySchema := range properties {
							if visit(propertySchema) {
								return true
							}
						}
					}
					continue
				}
				if visit(child) {
					return true
				}
			}
		case []any:
			for _, child := range typed {
				if visit(child) {
					return true
				}
			}
		}
		return false
	}
	return visit(node)
}
