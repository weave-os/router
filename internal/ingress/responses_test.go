package ingress_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

func TestResponsesDispatchBodiesConvertsTheInboundBodyOffTerminalSurfaces(t *testing.T) {
	body := []byte(`{"model":"gpt-5","input":[{"role":"user","content":"hi"}]}`)
	native, conversion, err := ingress.Responses{}.DispatchBodies(t.Context(), body, "")
	require.NoError(t, err)
	assert.JSONEq(t, string(body), string(native))
	assert.Equal(t, body, conversion)
}

func TestResponsesDispatchBodiesCleansEachClientSurface(t *testing.T) {
	const (
		routerReasoning = `{"type":"reasoning","id":"rs_router_1","summary":[]}`
		nativeReasoning = `{"type":"reasoning","id":"rs_native","summary":[],"encrypted_content":"abc"}`
		carrier         = `{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"weave.gemini_thought_signature.v1:call_1:c2ln"}`
		forced          = `{"role":"user","content":"/force-model gpt-5"}`
		subagents       = `{"role":"user","content":"$weave-subagents on"}`
		commandOutput   = `{"type":"function_call_output","call_id":"call_1","output":"$rf good"}`
		cleanedOutput   = `{"type":"function_call_output","call_id":"call_1","output":""}`
		badged          = `{"role":"assistant","content":"` + "\u2063\u2060\u2063\u2060" + `**Weave Router** — model-a\n\nanswer"}`
		unbadged        = `{"role":"assistant","content":"answer"}`
		followUp        = `{"role":"user","content":"follow-up"}`
	)
	request := func(items ...string) string {
		return `{"model":"gpt-5","input":[` + strings.Join(items, ",") + `]}`
	}
	everything := request(routerReasoning, nativeReasoning, carrier, forced, subagents, commandOutput, badged, followUp)
	for name, tc := range map[string]struct {
		clientApp, body, native, conversion string
	}{
		"codex": {
			requestcontext.ClientAppCodex, everything,
			request(nativeReasoning, cleanedOutput, unbadged, followUp),
			request(routerReasoning, nativeReasoning, carrier, forced, subagents, commandOutput, unbadged, followUp),
		},
		"opencode": {
			requestcontext.ClientAppOpencode, everything,
			request(nativeReasoning, subagents, cleanedOutput, unbadged, followUp),
			request(routerReasoning, nativeReasoning, carrier, forced, subagents, commandOutput, unbadged, followUp),
		},
		"non-terminal": {
			"", everything,
			request(nativeReasoning, forced, subagents, commandOutput, badged, followUp),
			everything,
		},
		"badge only": {
			requestcontext.ClientAppCodex, request(nativeReasoning, badged, followUp),
			request(nativeReasoning, unbadged, followUp),
			request(nativeReasoning, unbadged, followUp),
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(tc.body)
			native, conversion, err := ingress.Responses{}.DispatchBodies(t.Context(), body, tc.clientApp)
			require.NoError(t, err)
			assert.JSONEq(t, tc.native, string(native))
			assert.JSONEq(t, tc.conversion, string(conversion))
			assert.Equal(t, tc.body, string(body))
		})
	}
}

func TestResponsesConvertSkipsTheLossyRescueForNonCodexClients(t *testing.T) {
	body := []byte(`{"model":"gpt-5","stream":true,"input":[{"role":"user","content":"hi"}]}`)
	conversion, err := ingress.Responses{}.ConvertCodexResponses(context.Background(), body, false, func(translate.ResponsesConversion) bool {
		t.Fatal("non-Codex conversion must not ask whether to rescue")
		return false
	})
	require.NoError(t, err)
	assert.Equal(t, "gpt-5", conversion.Model)
	assert.Equal(t, "hi", gjson.GetBytes(conversion.Body, "messages.0.content").String())
}

func TestResponsesDispatchBodiesOnLargeCommandNearMisses(t *testing.T) {
	const turns, outputBytes = 64, 24_000
	const nearMiss = "/r/fm/$rfx/model/u "
	nearMisses := strings.Repeat(`,{"type":"function_call_output","call_id":"call_1","output":"`+strings.Repeat(nearMiss, outputBytes/len(nearMiss))+`"}`, turns)
	body := func(beforeLatestTurn string) string {
		return `{"model":"m","input":[{"type":"message","role":"user","content":"hello"}` + nearMisses + beforeLatestTurn +
			`,{"type":"message","role":"user","content":"next"}]}`
	}
	for name, tc := range map[string]struct{ following, wantFollowing string }{
		"no command": {},
		"command in a tool output": {
			following:     `,{"type":"function_call_output","call_id":"call_2","output":"$rf + good"}`,
			wantFollowing: `,{"type":"function_call_output","call_id":"call_2","output":""}`,
		},
		"command in an earlier user message": {
			following: `,{"type":"message","role":"user","content":"/force-model gpt-5"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			inbound := body(tc.following)
			native, conversion, err := ingress.Responses{}.DispatchBodies(t.Context(), []byte(inbound), requestcontext.ClientAppCodex)
			require.NoError(t, err)
			assert.True(t, bytes.Equal([]byte(body(tc.wantFollowing)), native), "native body ends %q", native[len(native)-200:])
			assert.True(t, bytes.Equal([]byte(inbound), conversion), "conversion body changed")
		})
	}
}
