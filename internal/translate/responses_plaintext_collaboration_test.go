package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestStripCollaborationEncryptionMarkersCoversEveryToolLayout(t *testing.T) {
	sendMessage := `{"type":"function","name":"send_message","parameters":{"type":"object","properties":{"target":{"type":"string"},"message":{"type":"string","encrypted":true}}}}`
	otherTool := `{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"q":{"type":"string","encrypted":true}}}}`
	body := []byte(`{"tools":[` +
		`{"type":"namespace","name":"collaboration","tools":[` + sendMessage + `]},` +
		`{"type":"namespace","name":"functions","tools":[{"type":"namespace","name":"collaboration","tools":[` + sendMessage + `]}]},` +
		`{"type":"namespace","name":"other","tools":[` + otherTool + `]}],` +
		`"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration","tools":[` + sendMessage + `]}]}]}`)

	stripped, changed, err := translate.StripCollaborationEncryptionMarkers(body)

	require.NoError(t, err)
	assert.True(t, changed)
	for _, path := range []string{
		"tools.0.tools.0",
		"tools.1.tools.0.tools.0",
		"input.0.tools.0.tools.0",
	} {
		assert.False(t, gjson.GetBytes(stripped, path+".parameters.properties.message.encrypted").Exists(), path)
		assert.Equal(t, "string", gjson.GetBytes(stripped, path+".parameters.properties.message.type").Str, path)
	}
	assert.True(t, gjson.GetBytes(stripped, "tools.2.tools.0.parameters.properties.q.encrypted").Bool(), "only collaboration tools change")
}

func TestStripCollaborationEncryptionMarkersKeepsEveryMarkerPastTheBudget(t *testing.T) {
	sendMessage := `{"type":"function","name":"send_message","parameters":{"type":"object","properties":{"message":{"type":"string","encrypted":true}}}}`
	tools := sendMessage
	for range 8 {
		tools += "," + sendMessage
	}
	body := []byte(`{"tools":[{"type":"namespace","name":"collaboration","tools":[` + tools + `]}]}`)

	stripped, changed, err := translate.StripCollaborationEncryptionMarkers(body)

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, body, stripped)
}

func TestStripCollaborationEncryptionMarkersKeepsEveryMarkerWhenANamespaceIsTooDeep(t *testing.T) {
	sendMessage := `{"type":"function","name":"send_message","parameters":{"type":"object","properties":{"message":{"type":"string","encrypted":true}}}}`
	body := []byte(`{"tools":[{"type":"namespace","name":"collaboration","tools":[` + sendMessage + `]},` +
		`{"type":"namespace","name":"a","tools":[{"type":"namespace","name":"b","tools":[{"type":"namespace","name":"collaboration","tools":[` + sendMessage + `]}]}]}]}`)

	stripped, changed, err := translate.StripCollaborationEncryptionMarkers(body)

	require.NoError(t, err)
	assert.False(t, changed, "an unreachable marker must not be reported as plaintext")
	assert.Equal(t, body, stripped)
}
