package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Claude Code returns parallel tool results in completion order. Upstreams that
// pair results with calls by position need them back in call order.
func TestAnthropicToolResultsAreEmittedInCallOrder(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":100,"messages":[
		{"role":"user","content":"look up alpha, beta and gamma"},
		{"role":"assistant","content":[
			{"type":"tool_use","id":"toolu_a","name":"lookup","input":{"key":"alpha"}},
			{"type":"tool_use","id":"toolu_b","name":"lookup","input":{"key":"beta"}},
			{"type":"tool_use","id":"toolu_c","name":"lookup","input":{"key":"gamma"}}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"toolu_c","content":"3"},
			{"type":"tool_result","tool_use_id":"toolu_a","content":"1"},
			{"type":"tool_result","tool_use_id":"toolu_b","content":"2"},
			{"type":"text","text":"now answer"}]}]}`)

	cases := []struct {
		name    string
		prepare func(*translate.RequestEnvelope) (providers.PreparedRequest, error)
		path    string
	}{
		{"chat completions", func(e *translate.RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4.1-mini"})
		}, `messages.#(role=="tool")#.content`},
		{"responses", func(e *translate.RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareOpenAIResponses(http.Header{}, translate.EmitOptions{TargetModel: "gpt-5.5"})
		}, `input.#(type=="function_call_output")#.output`},
		{"gemini", func(e *translate.RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-flash"})
		}, `contents.#.parts.#.functionResponse.response.result|@flatten`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := translate.ParseAnthropic(body)
			require.NoError(t, err)

			prepared, err := tc.prepare(env)
			require.NoError(t, err)

			var got []string
			for _, r := range gjson.GetBytes(prepared.Body, tc.path).Array() {
				got = append(got, r.String())
			}
			assert.Equal(t, []string{"1", "2", "3"}, got)
		})
	}
}

// Each result takes the position of its own call, including when an id repeats.
func TestAnthropicToolResultOrderForSplitTurnsAndRepeatedIDs(t *testing.T) {
	cases := map[string]string{
		"consecutive assistant messages": `[
			{"role":"user","content":"go"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}},
				{"type":"tool_use","id":"toolu_b","name":"lookup","input":{}}]},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_c","name":"lookup","input":{}}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_a","content":"1"},
				{"type":"tool_result","tool_use_id":"toolu_b","content":"2"},
				{"type":"tool_result","tool_use_id":"toolu_c","content":"3"}]}]`,
		"repeated tool_use id": `[
			{"role":"user","content":"go"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}},
				{"type":"tool_use","id":"toolu_b","name":"lookup","input":{}},
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_a","content":"1"},
				{"type":"tool_result","tool_use_id":"toolu_b","content":"2"},
				{"type":"tool_result","tool_use_id":"toolu_a","content":"3"}]}]`,
		"repeated id next to completion-order results": `[
			{"role":"user","content":"go"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}},
				{"type":"tool_use","id":"toolu_b","name":"lookup","input":{}}]},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_b","content":"2"},
				{"type":"tool_result","tool_use_id":"toolu_a","content":"1"},
				{"type":"tool_result","tool_use_id":"toolu_a","content":"3"}]}]`,
		"system message between calls with a repeated id": `[
			{"role":"user","content":"go"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}},
				{"type":"tool_use","id":"toolu_b","name":"lookup","input":{}}]},
			{"role":"system","content":"context"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_a","name":"lookup","input":{}}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_b","content":"2"},
				{"type":"tool_result","tool_use_id":"toolu_a","content":"1"},
				{"type":"tool_result","tool_use_id":"toolu_a","content":"3"}]}]`,
	}
	for name, messages := range cases {
		t.Run(name, func(t *testing.T) {
			env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5-5","max_tokens":100,"messages":` + messages + `}`))
			require.NoError(t, err)

			env.CoalesceDuplicateToolResults()
			prepared, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4.1-mini"})
			require.NoError(t, err)

			var got []string
			for _, r := range gjson.GetBytes(prepared.Body, `messages.#(role=="tool")#.content`).Array() {
				got = append(got, r.String())
			}
			assert.Equal(t, []string{"1", "2", "3"}, got)
		})
	}
}

func TestAnthropicRepeatedCallNamesFollowTheirResults(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5-5","max_tokens":100,"messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":[
			{"type":"tool_use","id":"a","name":"first","input":{}},
			{"type":"tool_use","id":"b","name":"second","input":{}}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"third","input":{}}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"b","content":"2"},
			{"type":"tool_result","tool_use_id":"a","content":"1"},
			{"type":"tool_result","tool_use_id":"a","content":"3"},
			{"type":"tool_result","tool_use_id":"a","content":"more"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"fourth","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"4"}]}]}`))
	require.NoError(t, err)
	assert.Equal(t, 1, env.CoalesceDuplicateToolResults())
	assert.Zero(t, env.SanitizeOrphanedToolCalls())
	prepared, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-flash"})
	require.NoError(t, err)
	var got []string
	for _, part := range gjson.GetBytes(prepared.Body, "contents.#.parts.#.functionResponse|@flatten").Array() {
		got = append(got, part.Get("name").String()+"="+part.Get("response.result").String())
	}
	assert.Equal(t, []string{"first=1", "second=2", "third=3\n\nmore", "fourth=4"}, got)
}

func TestAnthropicToolResultOrderAcrossUserMessages(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5-5","max_tokens":100,"messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":[
			{"type":"tool_use","id":"a","name":"first","input":{}},
			{"type":"tool_use","id":"b","name":"second","input":{}}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"z","content":"unknown 1"},
			{"type":"tool_result","tool_use_id":"b","content":"2"}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"y","content":"unknown 2"},
			{"type":"tool_result","tool_use_id":"a","content":"1"},
			{"type":"text","text":"next"}]}]}`))
	require.NoError(t, err)
	prepared, err := env.PrepareOpenAIResponses(http.Header{}, translate.EmitOptions{TargetModel: "gpt-5.5"})
	require.NoError(t, err)
	assert.JSONEq(t, `["1","2","unknown 1","unknown 2"]`, gjson.GetBytes(prepared.Body, `input.#(type=="function_call_output")#.output`).Raw)
	assert.Contains(t, string(prepared.Body), "next")
}

func TestAnthropicSplitResultsKeepChatToolBatchTogether(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5-5","max_tokens":100,"messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":[
			{"type":"tool_use","id":"a","name":"screenshot","input":{}},
			{"type":"tool_use","id":"b","name":"lookup","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"b","content":"2"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":[
			{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}]}]}`))
	require.NoError(t, err)
	prepared, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4.1-mini"})
	require.NoError(t, err)
	assert.JSONEq(t, `["user","assistant","tool","tool","user"]`, gjson.GetBytes(prepared.Body, "messages.#.role").Raw)
	assert.JSONEq(t, `["a","b"]`, gjson.GetBytes(prepared.Body, "messages.#.tool_call_id").Raw)
	assert.Contains(t, gjson.GetBytes(prepared.Body, "messages.4.content").Raw, "iVBORw0KGgo=")
}
