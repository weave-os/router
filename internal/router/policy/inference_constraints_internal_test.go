package policy

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

func TestContextWindowConstraintDefersToOverflowAdmission(t *testing.T) {
	binding := plannedBinding{Binding: Binding{CatalogID: "claude-opus-4-8"}}
	request := router.Request{EstimatedInputTokens: catalog.ContextWindowFor("claude-opus-4-8") + 1}

	assert.NotEmpty(t, constraintViolation(ConstraintContextWindow, request, BudgetSpec{}, binding))

	request.Candidates.OverflowAdmittedModels = map[string]struct{}{"claude-opus-4-8": {}}
	assert.Empty(t, constraintViolation(ConstraintContextWindow, request, BudgetSpec{}, binding),
		"the plan's proof must agree with the resolver that kept the admitted model")
}

func TestContextWindowConstraintEnforcesInputLimitOnOverflowAdmission(t *testing.T) {
	const model = "gpt-5-mini"
	binding := plannedBinding{Binding: Binding{CatalogID: model}}
	req := router.Request{EstimatedInputTokens: 272_000}
	req.Candidates.OverflowAdmittedModels = map[string]struct{}{model: {}}
	assert.Empty(t, constraintViolation(ConstraintContextWindow, req, BudgetSpec{}, binding))
	req.EstimatedInputTokens++
	assert.NotEmpty(t, constraintViolation(ConstraintContextWindow, req, BudgetSpec{}, binding))
}
