package conversation

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

func TestRouterHelpMessage_UsesClientsOwnSigilAndLinksSettings(t *testing.T) {
	codex := RouterHelpMessage(requestcontext.ClientAppCodex, translate.FormatOpenAI)
	assert.Contains(t, codex, "Weave Router:")
	assert.Contains(t, codex, "$router-status")
	assert.Contains(t, codex, "$router-on")
	assert.Contains(t, codex, "$router-off")
	assert.Contains(t, codex, "$list-models")
	assert.Contains(t, codex, "$force-model")
	assert.Contains(t, codex, "$fm")
	assert.Contains(t, codex, "$force-parent")
	assert.Contains(t, codex, "$unforce-model")
	assert.Contains(t, codex, "$ufm")
	assert.Contains(t, codex, "$router-feedback")
	assert.Contains(t, codex, "$rf")
	assert.Contains(t, codex, "$router-session")
	assert.Contains(t, codex, "$router-help")
	assert.Contains(t, codex, "https://app.weaveos.com/home/router/settings/subscriptions")
	assert.NotContains(t, codex, "/router-status")
	assert.NotContains(t, codex, "router-models")

	claude := RouterHelpMessage(requestcontext.ClientAppClaudeCode, translate.FormatAnthropic)
	assert.Contains(t, claude, "/weave-subagents on|off")
	assert.NotContains(t, RouterHelpMessage("", translate.FormatAnthropic), "weave-subagents")
	assert.Contains(t, claude, routingMarkerPrefix)
	assert.Contains(t, claude, "/router-status")
	assert.Contains(t, claude, "/force-model")
	assert.Contains(t, claude, "/router-help")
	assert.Contains(t, claude, "https://app.weaveos.com/home/router/settings/subscriptions")
	assert.NotContains(t, claude, "$router-status")
	assert.NotContains(t, claude, "router-models")
}
