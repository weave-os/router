package ingress_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/translate"
)

func TestResponsesDispatchBodiesConvertsTheInboundBodyOffTerminalSurfaces(t *testing.T) {
	body := []byte(`{"model":"gpt-5","input":[{"role":"user","content":"hi"}]}`)
	native, conversion, _, err := ingress.Responses{}.DispatchBodies(body, false, false)
	require.NoError(t, err)
	assert.JSONEq(t, string(body), string(native))
	assert.Equal(t, body, conversion)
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

func TestResponsesDispatchBodiesStripsCollaborationEncryptionOnlyForCodex(t *testing.T) {
	body := []byte(`{"model":"gpt-5","tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"send_message","parameters":{"type":"object","properties":{"message":{"type":"string","encrypted":true}}}}]}],"input":"hi"}`)
	const marker = "tools.0.tools.0.parameters.properties.message.encrypted"

	codexNative, _, codexPlaintext, err := ingress.Responses{}.DispatchBodies(body, false, true)
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(codexNative, marker).Exists())
	assert.True(t, codexPlaintext)

	otherNative, _, otherPlaintext, err := ingress.Responses{}.DispatchBodies(body, false, false)
	require.NoError(t, err)
	assert.True(t, gjson.GetBytes(otherNative, marker).Bool(), "only Codex selects plaintext delivery from the empty marker")
	assert.False(t, otherPlaintext, "kept markers must not be labelled plaintext on the response")
}
