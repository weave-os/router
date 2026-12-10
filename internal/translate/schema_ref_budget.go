package translate

const (
	maxSchemaRefExpansionNodes = 10_000
	maxSchemaRefExpansionDepth = 100
)

// schemaRefBudget bounds the expanded representation, not just the input.
// A compact schema can otherwise repeatedly reference the same definition and
// grow exponentially while it is inlined.
type schemaRefBudget struct {
	remaining int
}

func newSchemaRefBudget() *schemaRefBudget {
	return &schemaRefBudget{remaining: maxSchemaRefExpansionNodes}
}

func (b *schemaRefBudget) consume(depth int) bool {
	if depth > maxSchemaRefExpansionDepth || b.remaining == 0 {
		return false
	}
	b.remaining--
	return true
}
