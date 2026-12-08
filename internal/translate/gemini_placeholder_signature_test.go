package translate_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func geminiFunctionCallSignatures(t *testing.T, body []byte) []string {
	t.Helper()
	var sigs []string
	gjson.GetBytes(body, "contents").ForEach(func(_, content gjson.Result) bool {
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			if part.Get("functionCall").Exists() {
				sigs = append(sigs, part.Get("thoughtSignature").String())
			}
			return true
		})
		return true
	})
	return sigs
}

func TestPrepareGeminiPlaceholderSignsUnsignedToolHistory(t *testing.T) {
	placeholder := translate.GeminiPlaceholderThoughtSignature
	for _, tc := range []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
		body  string
		want  []string
	}{
		{
			name:  "anthropic tool calls from another model",
			parse: translate.ParseAnthropic,
			body: `{"model":"claude-opus-4-7","max_tokens":1024,"messages":[{"role":"user","content":"list files"},` +
				`{"role":"assistant","content":[{"type":"text","text":"listing"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"ls"}},{"type":"tool_use","id":"toolu_2","name":"Read","input":{"path":"a"}}]},` +
				`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"a"},{"type":"tool_result","tool_use_id":"toolu_2","content":"b"}]},` +
				`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_3__thought__c2lnbmVk","name":"Bash","input":{"command":"pwd"}}]},` +
				`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_3__thought__c2lnbmVk","content":"/"}]}]}`,
			want: []string{placeholder, placeholder, "signed"},
		},
		{
			name:  "openai tool calls from another model",
			parse: translate.ParseOpenAI,
			body: `{"model":"gpt-5","messages":[{"role":"user","content":"do two things"},` +
				`{"role":"assistant","content":null,"tool_calls":[{"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{}"}},{"id":"call_b","type":"function","function":{"name":"Read","arguments":"{}"}}]},` +
				`{"role":"tool","tool_call_id":"call_a","content":"a"},{"role":"tool","tool_call_id":"call_b","content":"b"},{"role":"user","content":"thanks"}]}`,
			want: []string{placeholder, placeholder},
		},
		{
			name:  "gemini content keeps its own signature on parallel calls",
			parse: translate.ParseGemini,
			body: `{"contents":[{"role":"user","parts":[{"text":"go"}]},` +
				`{"role":"model","parts":[{"functionCall":{"name":"Bash","args":{}}},{"functionCall":{"name":"Read","args":{}}}]},` +
				`{"role":"user","parts":[{"functionResponse":{"name":"Bash","response":{}}},{"functionResponse":{"name":"Read","response":{}}}]},` +
				`{"role":"model","parts":[{"functionCall":{"name":"Bash","args":{}},"thoughtSignature":"signed"},{"functionCall":{"name":"Read","args":{}}}]},` +
				`{"role":"user","parts":[{"functionResponse":{"name":"Bash","response":{}}},{"functionResponse":{"name":"Read","response":{}}}]}]}`,
			want: []string{placeholder, placeholder, "signed", ""},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := tc.parse([]byte(tc.body))
			require.NoError(t, err)
			_, err = env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: router.ModelGemini4Neon})
			require.ErrorIs(t, err, translate.ErrGeminiUnsignedToolHistory)

			prepared, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: router.ModelGemini4Neon, PlaceholderUnsignedToolSignatures: true})
			require.NoError(t, err)
			require.Equal(t, tc.want, geminiFunctionCallSignatures(t, prepared.Body))
			require.True(t, env.HasUnsignedToolCallHistory(), "the caller's envelope is left unchanged")
		})
	}
}

func TestPrepareGeminiPlaceholderReplacesAnEmptySignatureField(t *testing.T) {
	body := `{"model":"gpt-5","messages":[{"role":"user","content":"go"},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"call_a","type":"function","thought_signature":"","function":{"name":"Bash","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"call_a","content":"a"},{"role":"user","content":"next"}]}`
	env, err := translate.ParseOpenAI([]byte(body))
	require.NoError(t, err)

	prepared, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: router.ModelGemini4Neon, PlaceholderUnsignedToolSignatures: true})

	require.NoError(t, err)
	require.Equal(t, []string{translate.GeminiPlaceholderThoughtSignature}, geminiFunctionCallSignatures(t, prepared.Body))
}

func TestPrepareGeminiPlaceholderSignsManyToolCallsInLinearTime(t *testing.T) {
	const calls = 20000
	var b strings.Builder
	b.WriteString(`{"model":"claude-opus-4-7","max_tokens":1024,"messages":[{"role":"user","content":"go"},{"role":"assistant","content":[`)
	for i := range calls {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"type":"tool_use","id":"toolu_%d","name":"Bash","input":{"command":"ls"}}`, i)
	}
	b.WriteString(`]},{"role":"user","content":[`)
	for i := range calls {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"type":"tool_result","tool_use_id":"toolu_%d","content":"ok"}`, i)
	}
	b.WriteString(`]}]}`)
	env, err := translate.ParseAnthropic([]byte(b.String()))
	require.NoError(t, err)

	started := time.Now()
	prepared, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: router.ModelGemini4Neon, PlaceholderUnsignedToolSignatures: true})

	require.NoError(t, err)
	require.Less(t, time.Since(started), 5*time.Second)
	sigs := geminiFunctionCallSignatures(t, prepared.Body)
	require.Len(t, sigs, calls)
	for _, sig := range sigs {
		require.Equal(t, translate.GeminiPlaceholderThoughtSignature, sig)
	}
}
