package proxy_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sse"
)

func TestNativeIncompleteResponseDeliveryAndAccounting(t *testing.T) {
	for _, tc := range []struct {
		reason, class string
		bill          int
		withOutput    bool
	}{
		{"content_filter", "refusal", 0, false},
		{"content_filter", "refusal", 0, true},
		{"unknown", "upstream_5xx", 0, true},
		{"max_output_tokens", "max_tokens", 1, true},
	} {
		for _, tail := range []string{"", "\n\n"} {
			name := tc.reason + "/empty_output"
			if tc.withOutput {
				name = tc.reason + "/partial_output"
			}
			if tail == "" {
				name += "/eof_without_delimiter"
			} else {
				name += "/complete_delimiter"
			}
			t.Run(name, func(t *testing.T) {
				frames := responsesOK(true, "partial answer").frames
				if tc.withOutput {
					frames = frames[:len(frames)-1]
				} else {
					frames = frames[:1]
				}
				terminal := goldenSSE("response.incomplete", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"`+tc.reason+`"},"output":[],"usage":{"input_tokens":12,"output_tokens":7}}}`)
				frames = append(frames, strings.TrimSuffix(terminal, "\n\n")+tail)
				h := newGoldenHarness(t, goldenScenario{ingress: ingressResponses, decisions: []router.Decision{goldenOpenAIDecision},
					upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {goldenOK("text/event-stream", frames)}}})
				trace := h.serve(t, ingressResponses, goldenRequest{body: goldenResponsesBody(true)})
				require.Len(t, trace.Attempts, 1)
				require.Len(t, trace.Billing, tc.bill)
				require.Len(t, trace.Telemetry, 1)
				row, err := json.Marshal(trace.Telemetry[0])
				require.NoError(t, err)
				require.Equal(t, tc.class, jsonpath.GetBytes(row, "ErrorClass").Str)
				require.EqualValues(t, 12, jsonpath.GetBytes(row, "InputTokens").Int())
				require.EqualValues(t, 7, jsonpath.GetBytes(row, "OutputTokens").Int())
				var terminals []string
				for body := h.lastResponseBody; len(body) > 0; {
					frame, n := sse.SplitNext(body)
					require.Positive(t, n, "unterminated client event")
					body = body[n:]
					event, data := sse.ParseJSONEvent(frame)
					switch string(event) {
					case "response.incomplete":
						terminals = append(terminals, jsonpath.GetBytes(data, "response.incomplete_details.reason").Str)
					case "response.failed", "response.completed", "error":
						t.Fatalf("unexpected terminal %s", event)
					}
				}
				require.Equal(t, []string{tc.reason}, terminals)
			})
		}
	}
}
