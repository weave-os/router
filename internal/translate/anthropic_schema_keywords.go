package translate

func sanitizeAnthropicSchemaKeyword(keyword string, value any) any {
	switch keyword {
	case "default", "example", "examples", "enum", "const":
		return value
	case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies", "dependentRequired":
		return sanitizeAnthropicNamedSchemas(value)
	default:
		return sanitizeAnthropicSchema(value)
	}
}

func sanitizeAnthropicNamedSchemas(value any) any {
	named, ok := value.(map[string]any)
	if !ok {
		return sanitizeAnthropicSchema(value)
	}
	out := make(map[string]any, len(named))
	for name, schema := range named {
		out[name] = sanitizeAnthropicSchema(schema)
	}
	return out
}
