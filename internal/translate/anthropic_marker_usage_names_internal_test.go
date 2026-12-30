package translate

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergedUsageKeepsFieldNames(t *testing.T) {
	const delta = `{"type":"message_delta","delta":{}}`
	for _, usage := range []string{
		`{"input_tokens":1}`,
		`{":x":1,"a|b":4,"#":5}`,
		`{"cache_creation":{"ephemeral_5m_input_tokens":1}}`,
	} {
		t.Run(usage, func(t *testing.T) {
			w := &AnthropicRoutingMarkerWriter{}
			w.captureUpstreamUsage([]byte(`{"message":{"usage":` + usage + `}}`))
			got := w.mergeUpstreamUsage([]byte("unused"), []byte(delta))
			assert.Equal(t, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{},\"usage\":"+usage+"}\n\n", string(got))
		})
	}
}
