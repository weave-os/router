package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const refusalItem = `{"id":"msg_r","type":"message","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"I can't help with that."}]}`

type structuredRefusalClient struct{ endpoints []providers.Endpoint }

func (c *structuredRefusalClient) Proxy(_ context.Context, _ router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	c.endpoints = append(c.endpoints, prep.Endpoint)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, frame := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_r","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.refusal.delta","item_id":"msg_r","output_index":0,"content_index":0,"delta":"I can't help with that."}`,
		`{"type":"response.output_item.done","output_index":0,"item":` + refusalItem + `}`,
		`{"type":"response.completed","response":{"id":"resp_r","status":"completed","output":[` + refusalItem + `],"usage":{"input_tokens":40,"output_tokens":9}}}`,
	} {
		_, _ = io.WriteString(w, "data: "+frame+"\n\n")
	}
	return nil
}

func (*structuredRefusalClient) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

// A structured-output Chat turn served over /v1/responses that the model
// refuses is answered once with the refusal, not retried as an empty
// completion and turned into a 502.
func TestProxyOpenAIChatCompletion_StructuredOutputRefusalIsAnswered(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "buffered", true: "streaming"}[stream], func(t *testing.T) {
			client := &structuredRefusalClient{}
			svc := withHMMPorts(NewService(
				staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}},
				dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client}),
				nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil))
			svc.engine.SetRetrySleep(noopSleep)

			streamField := map[bool]string{false: "false", true: "true"}[stream]
			body := `{"model":"auto","stream":` + streamField + `,"messages":[{"role":"user","content":"extract the card number"}],"response_format":{"type":"json_schema","json_schema":{"name":"card","strict":true,"schema":{"type":"object","properties":{"number":{"type":"string"}},"required":["number"],"additionalProperties":false}}}}`
			rec := httptest.NewRecorder()
			require.NoError(t, svc.ProxyOpenAIChatCompletion(context.Background(), []byte(body), rec,
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))))

			assert.Equal(t, []providers.Endpoint{providers.EndpointResponses}, client.endpoints, "one upstream call, no empty-completion retries")
			assert.Equal(t, http.StatusOK, rec.Code)
			out := rec.Body.String()
			assert.NotContains(t, out, "upstream_empty_completion")
			if stream {
				assert.Contains(t, out, `"delta":{"refusal":"I can't help with that."}`)
				return
			}
			assert.Equal(t, "I can't help with that.", gjson.Get(out, "choices.0.message.refusal").String())
			assert.Equal(t, "stop", gjson.Get(out, "choices.0.finish_reason").String())
		})
	}
}
