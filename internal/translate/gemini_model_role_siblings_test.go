package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const agyModelRoleToolResultBody = `{"contents":[
 {"role":"user","parts":[{"text":"read CONTRIBUTING.md"}]},
 {"role":"model","parts":[{"functionCall":{"id":"call-1","name":"read_file","args":{"path":"CONTRIBUTING.md"}}}]},
 {"role":"model","parts":[{"functionResponse":{"id":"call-1","name":"read_file","response":{"output":"Showing lines 1-2 of 254"}}}]}]}`

func TestRequestEnvelope_RoutingFeatures_Gemini_ModelRoleToolResult(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleToolResultBody))
	require.NoError(t, err)

	feats := env.RoutingFeatures()
	assert.Equal(t, "tool_result", feats.LastKind)
}

func TestRequestEnvelope_LastUserMessage_Gemini_ModelRoleToolResult(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleToolResultBody))
	require.NoError(t, err)

	info := env.LastUserMessage()
	assert.True(t, info.HasToolResult)
	assert.Equal(t, 1, info.ToolResultCount)
	assert.Positive(t, info.ToolResultBytes)
	assert.False(t, info.HasText)
}

func TestRequestEnvelope_EndsWithUserPrompt_Gemini_ModelRoleToolResult(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleToolResultBody))
	require.NoError(t, err)

	assert.False(t, env.EndsWithUserPrompt())
}

func TestConversationMessages_Gemini_ModelRoleToolResult(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleToolResultBody))
	require.NoError(t, err)

	messages := env.ConversationMessages()
	require.Len(t, messages, 3)
	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "read CONTRIBUTING.md", messages[0].Text)
	assert.Equal(t, "assistant", messages[1].Role)
	require.Len(t, messages[1].ToolCalls, 1)
	assert.Equal(t, "user", messages[2].Role)
	assert.Empty(t, messages[2].Text)
	require.Len(t, messages[2].ToolResults, 1)
	assert.Equal(t, "read_file", messages[2].ToolResults[0].ToolUseID)
	assert.Contains(t, messages[2].ToolResults[0].Text, "Showing lines 1-2 of 254")
}

func TestEscalationObservation_Gemini_ModelRoleToolResult(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleToolResultBody))
	require.NoError(t, err)

	observation, err := env.EscalationObservation()
	require.NoError(t, err)
	require.Len(t, observation.Messages, 3)
	assert.Equal(t, translate.EscalationRoleUser, observation.Messages[0].Role)
	assert.Equal(t, translate.EscalationRoleAssistant, observation.Messages[1].Role)
	assert.Equal(t, translate.EscalationRoleTool, observation.Messages[2].Role)
	require.Len(t, observation.Messages[2].Blocks, 1)
	assert.Equal(t, translate.EscalationBlockToolResult, observation.Messages[2].Blocks[0].Type)
	assert.Equal(t, "call-1", observation.Messages[2].Blocks[0].CallID)
	assert.Equal(t, translate.EscalationTurnToolResult, observation.TurnType)
}

func TestRequestEnvelope_RoutingFeatures_Gemini_ModelRoleMixedTurnStaysAssistant(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[
	 {"role":"model","parts":[{"text":"checking"},{"functionResponse":{"id":"call-1","name":"read_file","response":{"output":"ok"}}}]}
	]}`))
	require.NoError(t, err)

	assert.Equal(t, "assistant", env.RoutingFeatures().LastKind)
}

func TestConversationMessages_Gemini_ModelRoleMixedTurnStaysAssistant(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[
	 {"role":"model","parts":[{"text":"checking"},{"functionResponse":{"id":"call-1","name":"read_file","response":{"output":"ok"}}}]}
	]}`))
	require.NoError(t, err)

	messages := env.ConversationMessages()
	require.Len(t, messages, 1)
	assert.Equal(t, "assistant", messages[0].Role)
	assert.Equal(t, "checking", messages[0].Text)
	require.Len(t, messages[0].ToolResults, 1)
}

const agyModelRoleThoughtToolResultBody = `{"contents":[
 {"role":"user","parts":[{"text":"read CONTRIBUTING.md"}]},
 {"role":"model","parts":[{"text":"hidden reasoning","thought":true},{"functionResponse":{"id":"call-1","name":"read_file","response":{"output":"Showing lines 1-2 of 254"}}}]}]}`

func TestConversationMessages_Gemini_ModelRoleThoughtTextNeverBecomesUserText(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleThoughtToolResultBody))
	require.NoError(t, err)

	messages := env.ConversationMessages()
	require.Len(t, messages, 2)
	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, "read CONTRIBUTING.md", messages[0].Text)
	assert.Equal(t, "user", messages[1].Role)
	assert.Empty(t, messages[1].Text)
	require.Len(t, messages[1].ToolResults, 1)
	assert.NotContains(t, messages[1].Text, "hidden reasoning")
}

func TestRequestEnvelope_LastUserMessage_Gemini_ModelRoleThoughtTextNeverBecomesUserText(t *testing.T) {
	env, err := translate.ParseGemini([]byte(agyModelRoleThoughtToolResultBody))
	require.NoError(t, err)

	info := env.LastUserMessage()
	assert.True(t, info.HasToolResult)
	assert.Equal(t, 1, info.ToolResultCount)
	assert.False(t, info.HasText)
	assert.NotContains(t, info.Text, "hidden reasoning")
}
