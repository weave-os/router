package translate

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
)

func TestClaudeCodeRoutePreservesToolHistory(t *testing.T) {
	body := []byte(fmt.Sprintf(`{
		"model":"weave-auto","messages":[
			{"role":"user","content":"Review the failures"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"check","signature":"abc"},
				{"type":"tool_use","name":"Read","id":"a","input":{}},
				{"type":"tool_use","name":"Read","id":"b","input":{}}
			]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"a","content":"FAILED\n%s"},
				{"type":"tool_result","tool_use_id":"b","content":[
					{"type":"text","text":"caption"},
					{"type":"image","source":{"type":"base64","data":"%s"}},
					{"type":"image","source":{"type":"base64","data":"YQ=="}}
				],"cache_control":{"type":"ephemeral","ttl":"1h"}},
				{"type":"text","text":"What happened?"}
			]}
		],"metadata":{"user_id":"session"},"tools":[{"name":"Read"}],"max_tokens":1024
	}`, strings.Repeat(`café\t\"quoted\"\n`, 10000), strings.Repeat("QUJD", 40000)))
	require.Less(t, len(requireCompactRouteParity(t, body)), 2048)
}

func requireCompactRouteParity(t *testing.T, body []byte) []byte {
	t.Helper()
	full, err := ParseAnthropic(bytes.Clone(body))
	require.NoError(t, err)
	fast, err := ParseClaudeCodeRoute(body)
	require.NoError(t, err)
	require.Equal(t, full.body, fast.body)
	require.True(t, gjson.ValidBytes(fast.structuralBody()))
	require.Equal(t, full.RoutingFeatures(), fast.RoutingFeatures())
	require.Equal(t, full.LastUserMessage(), fast.LastUserMessage())
	require.Equal(t, full.CacheWriteTTL(), fast.CacheWriteTTL())
	require.Equal(t, full.EndsWithUserPrompt(), fast.EndsWithUserPrompt())
	require.Equal(t, full.TranslationRequirements(router.EndpointAnthropicMessages), fast.TranslationRequirements(router.EndpointAnthropicMessages))
	require.Equal(t, full.FullTokenEstimate(), fast.FullTokenEstimate())
	require.Equal(t, full.ContextOverflowTokenEstimate(), fast.ContextOverflowTokenEstimate())
	require.Equal(t, full.ToolResultErrors(), fast.ToolResultErrors())
	require.Equal(t, full.AssistantToolCallOutcomes(), fast.AssistantToolCallOutcomes())
	wantText, wantMessages := full.RoutingInput(RoutingHistoryClaudeCode, "review")
	gotText, gotMessages := fast.RoutingInput(RoutingHistoryClaudeCode, "review")
	require.Equal(t, wantText, gotText)
	require.Equal(t, wantMessages, gotMessages)
	return fast.structuralBody()
}

func TestClaudeCodeRouteRestoresHistoryBeforeRewrite(t *testing.T) {
	payload := strings.Repeat("abc", 100000)
	for _, tt := range []struct {
		name    string
		history string
		strip   func(*RequestEnvelope) int
	}{
		{"feedback", `{"role":"user","content":"/router-feedback slow"},`, (*RequestEnvelope).StripRouterFeedbackArtifacts},
		{"beta", `{"role":"user","content":"/beta"},{"role":"assistant","content":""},`, (*RequestEnvelope).StripRetiredBetaHistory},
		{"notice", `{"role":"user","content":"/beta\ncontinue"},{"role":"assistant","content":"✦ **Weave Router** → Usage: /beta"},`, (*RequestEnvelope).StripRetiredBetaNotices},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"messages":[%s{"role":"assistant","content":[{"type":"tool_use","name":"Read","id":"a","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"%s"}]}]}`, tt.history, payload))
			full, err := ParseAnthropic(body)
			require.NoError(t, err)
			fast, err := ParseClaudeCodeRoute(body)
			require.NoError(t, err)
			require.NotNil(t, fast.routeShape)
			require.Positive(t, tt.strip(full))
			require.Positive(t, tt.strip(fast))
			require.Nil(t, fast.routeShape)
			require.Equal(t, full.body, fast.body)
			require.Equal(t, full.ConversationMessages(), fast.ConversationMessages())
		})
	}
}

func TestClaudeCodeRouteReadsCommandFromLargeToolResult(t *testing.T) {
	body := []byte(fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"/force-model opus\n%s"}]}]}`, strings.Repeat("abc", 100000)))
	fast, err := ParseClaudeCodeRoute(body)
	require.NoError(t, err)
	require.NotNil(t, fast.routeShape)
	cmd, found := fast.ExtractForceModelCommand()
	require.True(t, found)
	require.Equal(t, "opus", cmd.Model)
	require.True(t, cmd.FromToolResult)
	require.Nil(t, fast.routeShape)
	require.Equal(t, strings.Repeat("abc", 100000), gjson.GetBytes(fast.body, "messages.0.content.0.content").String())
}

func TestClaudeCodeRouteSkipsSmallOrIneligibleBodies(t *testing.T) {
	for _, body := range []string{
		fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"tool_result","content":"%s"}]}]}`, strings.Repeat("x", 16000)),
		fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"text","text":"%s"}]}]}`, strings.Repeat("x", 300000)),
	} {
		env, err := ParseClaudeCodeRoute([]byte(body))
		require.NoError(t, err)
		require.Nil(t, env.routeShape)
		require.Equal(t, body, string(env.structuralBody()))
	}
}

func TestClaudeCodeRouteCompactsToolTextParts(t *testing.T) {
	const template = `{"model":"weave-auto","messages":[
		{"role":"user","content":"Review the output"},
		{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"Read","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","is_error":true,"content":[
			{"type":"text","text":"%s"},
			{"type":"text","text":"%s"},
			{"type":"text","text":"%s"}%s
		],"cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"text","text":"Why?"}]}
	]}`
	const image = `,{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}`
	payload := "FAILED " + strings.Repeat(`café\n\"quoted\"\t`, 18000)
	below := strings.Repeat("x", minToolPayloadBytes-3)
	at := strings.Repeat("y", minToolPayloadBytes-2)
	for _, tc := range []struct{ name, extra, compact string }{
		{"text", "", ""},
		{"mixed", fmt.Sprintf(image, strings.Repeat("QUJD", 4096)), fmt.Sprintf(image, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(template, payload, below, at, tc.extra)
			got := requireCompactRouteParity(t, []byte(body))
			want := fmt.Sprintf(template, "", below, "", tc.compact)
			require.Equal(t, want, string(got))
		})
	}
}
