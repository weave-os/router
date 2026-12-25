package conversation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

const refusalErrorText = "synthetic upstream error: account=example"

func refusedRow(id, provider string, cause ForceRefusalCause) ForceableModel {
	return ForceableModel{ID: id, Provider: provider, Refused: true, RefusalReason: refusalErrorText, RefusalCause: cause}
}

func forceableRows(msg string) []string {
	var rows []string
	for _, line := range strings.Split(msg, "\n") {
		if strings.Contains(line, "[x]") {
			rows = append(rows, line)
		}
	}
	return rows
}

// Two causes with equal counts: the footer alone reads the same either way, so
// the row labels are what say which model has which cause.
func TestListModelsMessage_MixedCausesLabelEachRefusedRow(t *testing.T) {
	render := func(gpt, grok ForceRefusalCause) string {
		return ListModelsMessage([]ForceableModel{
			{ID: "claude-opus-5-5", Provider: providers.ProviderAnthropic, Shorthands: []string{"opus"}},
			refusedRow("gpt-6.1-sol", providers.ProviderOpenAI, gpt),
			refusedRow("grok-4.7", providers.ProviderXAI, grok),
		}, "/", translate.FormatAnthropic)
	}

	msg := render(RefusedByPlan, RefusedUnreachable)
	swapped := render(RefusedUnreachable, RefusedByPlan)

	assert.Contains(t, msg, "[ ] gpt-6.1-sol - plan\n")
	assert.Contains(t, msg, "[ ] grok-4.7 - no access\n")
	assert.Contains(t, msg, "\n- 1 refused (plan): not included in your plan.")
	assert.Contains(t, msg, "\n- 1 refused (no access): this key can't reach a provider for the model.")
	assert.Contains(t, swapped, "[ ] gpt-6.1-sol - no access\n")
	assert.Contains(t, swapped, "[ ] grok-4.7 - plan\n")
	assert.Equal(t, []string{"  [x] claude-opus-5-5 (opus)"}, forceableRows(msg))
}

func TestListModelsMessage_SingleCauseLeavesRowsUnlabelled(t *testing.T) {
	msg := ListModelsMessage([]ForceableModel{
		refusedRow("gpt-6.1-sol", providers.ProviderOpenAI, RefusedByOrgList),
		refusedRow("grok-4.7", providers.ProviderXAI, RefusedByOrgList),
	}, "$", translate.FormatOpenAI)

	assert.Contains(t, msg, "[ ] gpt-6.1-sol\n")
	assert.Contains(t, msg, "[ ] grok-4.7\n")
	assert.Equal(t, 1, strings.Count(msg, "\n- "))
	assert.Contains(t, msg, "\n- 2 refused (org list): ")
}

func TestListModelsMessage_UntypedRefusalNeverPrintsItsErrorText(t *testing.T) {
	for name, cause := range map[string]ForceRefusalCause{"missing": "", "unrecognized": "not-a-cause"} {
		t.Run(name, func(t *testing.T) {
			msg := ListModelsMessage([]ForceableModel{
				refusedRow("gpt-6.1-sol", providers.ProviderOpenAI, cause),
				refusedRow("grok-4.7", providers.ProviderXAI, RefusedByPlan),
			}, "$", translate.FormatOpenAI)

			assert.Contains(t, msg, "[ ] gpt-6.1-sol - other\n")
			assert.Contains(t, msg, "\n- 1 refused (other): ")
			assert.NotContains(t, msg, refusalErrorText)
			assert.NotContains(t, msg, "not-a-cause")
		})
	}
}

func TestListModelsMessage_OnlyUntypedRefusalsGetOneGenericLine(t *testing.T) {
	msg := ListModelsMessage([]ForceableModel{
		refusedRow("gpt-6.1-sol", providers.ProviderOpenAI, ""),
		refusedRow("grok-4.7", providers.ProviderXAI, "not-a-cause"),
	}, "/", translate.FormatAnthropic)

	assert.Contains(t, msg, "[ ] gpt-6.1-sol\n")
	assert.Contains(t, msg, "[ ] grok-4.7\n")
	assert.Equal(t, 1, strings.Count(msg, "\n- "))
	assert.Contains(t, msg, "\n- 2 refused (other): no specific cause is recorded. Force one to see why.")
	assert.NotContains(t, msg, refusalErrorText)
}
