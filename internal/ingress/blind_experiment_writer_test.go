package ingress

import (
	"testing"

	"weave-os/router/internal/sse"

	"github.com/stretchr/testify/require"
)

func TestBlindStreamRewritesJoinedFields(t *testing.T) {
	const raw = "data: {\"model\":\"served\",\r\ndata: \"usage\":{\"output_tokens\":7,\"weave_cost\":{}}}\r\n\r\ndata: [DONE]\n\n"
	rewritten := rewriteSSEModel([]byte(raw), "requested")
	event, n := sse.SplitNext(rewritten)
	_, payload := sse.ParseJSONEvent(event)
	require.JSONEq(t, `{"model":"requested","usage":{"output_tokens":7}}`, string(payload))
	require.Equal(t, "data: [DONE]\n\n", string(rewritten[n:]))
}

func TestBlindStreamMixedBlankLine(t *testing.T) {
	const raw = "data: {\"model\":\"served\"}\n\r\ndata: [DONE]\n\n"
	require.Equal(t, "data: {\"model\":\"requested\"}\n\r\ndata: [DONE]\n\n", string(rewriteSSEModel([]byte(raw), "requested")))
}
