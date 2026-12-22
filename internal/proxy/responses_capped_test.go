package proxy_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func TestResponsesReasoningCapSettlesOnce(t *testing.T) {
	const message = `{"role":"assistant","content":null,"reasoning_content":"thinking"}`
	const usage = `{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}`
	for _, stream := range []bool{false, true} {
		t.Run(streamName(stream), func(t *testing.T) {
			step := goldenOK("application/json", []string{
				`{"choices":[{"index":0,"message":` + message + `,"finish_reason":"length"}],"usage":` + usage + `}`,
			})
			if stream {
				step = goldenOK("text/event-stream", []string{
					goldenSSE("", `{"choices":[{"index":0,"delta":`+message+`}]}`),
					goldenSSE("", `{"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`),
					goldenSSE("", `{"choices":[],"usage":`+usage+`}`),
					goldenSSE("", "[DONE]"),
				})
			}
			h := newGoldenHarness(t, goldenScenario{
				decisions: []router.Decision{goldenCompatDecision},
				upstreams: map[string][]goldenStep{providers.ProviderFireworks: {step}},
			})
			trace := h.serve(t, ingressResponses, goldenRequest{body: goldenResponsesBody(stream)})
			require.Nil(t, trace.DispatchError)
			require.Len(t, trace.Attempts, 1)
			require.Len(t, trace.Billing, 1)
			require.Equal(t, http.StatusOK, trace.Response.Status)
			terminal := trace.Response.Body
			if stream {
				events := trace.Response.Events
				require.NotEmpty(t, events)
				last := events[len(events)-1]
				require.Equal(t, "response.incomplete", last.Event)
				terminal = last.Data
			}
			body, err := json.Marshal(terminal)
			require.NoError(t, err)
			resp := gjson.ParseBytes(body)
			if stream {
				resp = resp.Get("response")
			}
			require.Equal(t, "incomplete", resp.Get("status").Str)
			require.Equal(t, "max_output_tokens", resp.Get("incomplete_details.reason").Str)
			require.Equal(t, int64(7), resp.Get("usage.output_tokens").Int())
			require.Contains(t, resp.Get("output").Raw, "thinking")
		})
	}
}
