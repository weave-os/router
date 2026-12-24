package proxy

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

func TestOpenCodeCompletionUsesRoutingViewForEachWireFormat(t *testing.T) {
	const notification = "<task id=\"ses_123abc\" state=\"completed\">\n<task_result>\nChild inspection complete\n</task_result>\n</task>"
	const running = "<task id=\"ses_123abc\" state=\"running\">\n<task_result>\nTask started\n</task_result>\n</task>"
	for _, test := range []struct {
		name  string
		body  string
		parse func([]byte) (*translate.RequestEnvelope, error)
	}{
		{name: "Anthropic", body: `{"messages":[{"role":"user","content":"Fix the test"},{"role":"assistant","content":[{"type":"tool_use","id":"task_start","name":"task","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"task_start","content":` + strconv.Quote(running) + `}]},{"role":"assistant","content":"Waiting for the background result"},{"role":"user","content":` + strconv.Quote(notification) + `}]}`, parse: translate.ParseAnthropic},
		{name: "OpenAI chat", body: `{"messages":[{"role":"user","content":"Fix the test"},{"role":"assistant","tool_calls":[{"type":"function","id":"task_start","function":{"name":"task","arguments":"{}"}}]},{"role":"tool","tool_call_id":"task_start","content":` + strconv.Quote(running) + `},{"role":"assistant","content":"Waiting for the background result"},{"role":"user","content":` + strconv.Quote(notification) + `}]}`, parse: translate.ParseOpenAI},
		{name: "Gemini", body: `{"contents":[{"role":"user","parts":[{"text":"Fix the test"}]},{"role":"model","parts":[{"functionCall":{"name":"task","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"task","response":{"output":` + strconv.Quote(running) + `}}}]},{"role":"model","parts":[{"text":"Waiting for the background result"}]},{"role":"user","parts":[{"text":` + strconv.Quote(notification) + `}]}]}`, parse: translate.ParseGemini},
	} {
		t.Run(test.name, func(t *testing.T) {
			env, err := test.parse([]byte(test.body))
			require.NoError(t, err)
			ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppOpencode})
			prompt, messages := routingInputForRequest(ctx, env, "unfiltered")
			require.Len(t, messages, 5)
			assert.Equal(t, "Fix the test", prompt)
			assert.Equal(t, string(translate.EscalationRoleAssistant), messages[4].Role)
			assert.Equal(t, notification, messages[4].Text)
			assert.False(t, routingEndsWithUserPrompt(ctx, env))
			assert.Equal(t, string(translate.EscalationRoleUser), env.ConversationMessages()[4].Role, "the provider envelope must stay intact")
			assert.True(t, routingEndsWithUserPrompt(context.Background(), env), "generic clients retain ordinary user-message semantics")
		})
	}
}

func TestOpenCodeCompletionBehindSystemNoticeIsNotAUserPrompt(t *testing.T) {
	const body = `{"messages":[
		{"role":"user","content":"Fix the test"},
		{"role":"assistant","tool_calls":[{"type":"function","id":"task_start","function":{"name":"task","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"task_start","content":"<task id=\"ses_123abc\" state=\"running\">\n<task_result>\nTask started\n</task_result>\n</task>"},
		{"role":"assistant","content":"Waiting for the background result"},
		{"role":"user","content":"<task id=\"ses_123abc\" state=\"completed\">\n<task_result>\nChild inspection complete\n</task_result>\n</task>"},
		{"role":"system","content":"A tool is available."}
	]}`
	env, err := translate.ParseOpenAI([]byte(body))
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppOpencode})
	assert.False(t, routingEndsWithUserPrompt(ctx, env))
	assert.True(t, routingEndsWithUserPrompt(context.Background(), env))
}

func TestOpenCodeCompletedTaskReceiptDoesNotConsumeLaterUserQuote(t *testing.T) {
	const body = `{"messages":[
		{"role":"user","content":"Fix the test"},
		{"role":"assistant","tool_calls":[{"type":"function","id":"task_start","function":{"name":"task","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"task_start","content":"<task id=\"ses_123abc\" state=\"running\">\n<task_result>\nTask started\n</task_result>\n</task>"},
		{"role":"assistant","content":"Waiting for the background result"},
		{"role":"user","content":"<task id=\"ses_123abc\" state=\"completed\">\n<task_result>\nChild inspection complete\n</task_result>\n</task>"},
		{"role":"assistant","content":"The child finished."},
		{"role":"user","content":"<task id=\"ses_123abc\" state=\"completed\">\n<task_result>\nChild inspection complete\n</task_result>\n</task>"}
	]}`
	env, err := translate.ParseOpenAI([]byte(body))
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppOpencode})
	_, messages := routingInputForRequest(ctx, env, "unfiltered")
	require.Len(t, messages, 7)
	assert.Equal(t, string(translate.EscalationRoleAssistant), messages[4].Role)
	assert.Equal(t, string(translate.EscalationRoleUser), messages[6].Role)
	assert.True(t, routingEndsWithUserPrompt(ctx, env))
}

func TestClaudeNotificationProjectionDoesNotRewriteGenericUserInput(t *testing.T) {
	const notification = "<task-notification><task-id>1</task-id></task-notification>"
	const body = `{"messages":[{"role":"user","content":"Fix the test"},{"role":"assistant","content":"Working"},{"role":"user","content":"` + notification + `"}]}`
	env, err := translate.ParseAnthropic([]byte(body))
	require.NoError(t, err)
	_, genericMessages := routingInputForRequest(context.Background(), env, "unfiltered")
	require.Len(t, genericMessages, 3)
	assert.Equal(t, notification, genericMessages[2].Text)
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode})
	prompt, claudeMessages := routingInputForRequest(ctx, env, "unfiltered")
	require.Len(t, claudeMessages, 2)
	assert.Equal(t, "Fix the test", prompt)
}

func TestConversationMessagesForRoutingConvertsAtProxyBoundary(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{
		"model":"claude-opus-4-7",
		"messages":[
			{
				"role":"assistant",
				"content":[{"type":"tool_use","name":"Read","input":{"file_path":"README.md"}}]
			},
			{
				"role":"user",
				"content":[{"type":"tool_result","tool_use_id":"toolu_123","is_error":true,"content":"raw output"}]
			}
		]
	}`))
	require.NoError(t, err)

	messages := conversationMessagesForRouting(env)
	require.Len(t, messages, 2)
	assert.Equal(t, "assistant", messages[0].Role)
	require.Len(t, messages[0].ToolCalls, 1)
	assert.Equal(t, "Read", messages[0].ToolCalls[0].Name)
	assert.Equal(t, []string{"file_path"}, messages[0].ToolCalls[0].InputKeys)
	assert.Equal(t, `{"file_path":"README.md"}`, messages[0].ToolCalls[0].InputJSON)
	assert.Equal(t, "user", messages[1].Role)
	assert.Empty(t, messages[1].Text)
	require.Len(t, messages[1].ToolResults, 1)
	assert.Equal(t, "toolu_123", messages[1].ToolResults[0].ToolUseID)
	assert.True(t, messages[1].ToolResults[0].IsError)
	assert.Equal(t, "raw output", messages[1].ToolResults[0].Text)
}

func TestResponsesRoutingEnvelopeDropsHistoricalDirectives(t *testing.T) {
	body := []byte(`{"model":"gpt","messages":[` +
		`{"role":"user","content":"/fm astra"},` +
		`{"role":"user","content":"now write the parser"}]}`)
	ctx, err := withResponsesRoutingEnvelope(context.Background(), body)
	require.NoError(t, err)
	routingEnv := routingEnvelopeForRequest(ctx, nil)
	require.NotNil(t, routingEnv)
	assert.Equal(t, "now write the parser", routingEnv.FirstUserMessageText(), "a prior-turn directive must not shape model selection")
}

func TestDevinSkillsCatalogRoutingGolden(t *testing.T) {
	const body = `{"model":"example","input":[
		{"role":"user","content":"Investigate the failure"},
		{"role":"user","content":"<available_skills>search</available_skills>"}
	]}`
	converted, err := translate.ConvertResponsesToChatCompletions([]byte(body))
	require.NoError(t, err)
	env, err := translate.ParseOpenAI(converted.Body)
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppDevinDesktop})
	prompt, messages := routingInputForRequest(ctx, env, env.RoutingFeatures().OnlyUserMessageText)
	require.Len(t, messages, 1)
	assert.Equal(t, "Investigate the failure", messages[0].Text)
	assert.Equal(t, "Investigate the failure", prompt)
	assert.True(t, routingEndsWithUserPrompt(ctx, env))
	assert.Len(t, env.ConversationMessages(), 2)
	_, generic := routingInputForRequest(context.Background(), env, "original")
	assert.Len(t, generic, 2)
}

func TestDevinRoutingKeepsQuestionBetweenSkillCatalogs(t *testing.T) {
	const question = "<available_skills>old</available_skills> What changed? <available_skills>new</available_skills>"
	env, err := translate.ParseOpenAI([]byte(`{"messages":[
		{"role":"user","content":` + strconv.Quote(question) + `},
		{"role":"user","content":"<available_skills>refresh</available_skills>"}
	]}`))
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppDevinDesktop})
	prompt, messages := routingInputForRequest(ctx, env, "original")
	require.Len(t, messages, 1)
	assert.Equal(t, question, messages[0].Text)
	assert.Equal(t, question, prompt)
}

func TestDevinSkillsRefreshAfterToolResult(t *testing.T) {
	const body = `{"messages":[
		{"role":"user","content":"Explain <available_skills> here"},
		{"role":"user","content":"<available_skills>old</available_skills>"},
		{"role":"assistant","tool_calls":[{"id":"one","type":"function","function":{"name":"lookup","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"one","content":"result"},
		{"role":"user","content":[{"type":"text","text":"<available_skills>new</available_skills>"}]}
	]}`
	env, err := translate.ParseOpenAI([]byte(body))
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppDevinDesktop})
	features, prompt, messages := routingTurnInputForRequest(ctx, env, env.RoutingFeatures(), "original")
	require.Len(t, messages, 3)
	assert.Equal(t, "Explain <available_skills> here", prompt)
	assert.Equal(t, "tool_result", features.LastKind)
	assert.False(t, routingEndsWithUserPrompt(ctx, env))
	assert.Len(t, env.ConversationMessages(), 5)
}
