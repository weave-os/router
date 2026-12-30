package floor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router/llmescalation"
	"weave-os/router/internal/translate"
)

type continuationRecorder struct {
	llmEscalationStoreStub
	saved []llmescalation.ContinuationRequest
}

func (s *continuationRecorder) SaveContinuation(_ context.Context, req llmescalation.ContinuationRequest) error {
	s.saved = append(s.saved, req)
	return nil
}

func TestLLMEscalationSkipsTranslatedFilteredContinuation(t *testing.T) {
	for _, reason := range []string{"content_filter", "length", "stop"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", reason, stream), func(t *testing.T) {
				rec := httptest.NewRecorder()
				writer := translate.NewResponsesWriter(rec, "client-model")
				if stream {
					require.NoError(t, writer.Prelude(true))
					writer.Header().Set("Content-Type", "text/event-stream")
					writer.WriteHeader(http.StatusOK)
					// Report usage after the explicit finish, independently of [DONE].
					for _, chunk := range []string{
						"data: {\"choices\":[{\"delta\":{\"content\":\"fixture answer\"}}]}\n\n",
						fmt.Sprintf("data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\n", reason),
						"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":4}}\n\n",
						"data: [DONE]\n\n",
					} {
						_, err := writer.Write([]byte(chunk))
						require.NoError(t, err)
					}
				} else {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusOK)
					_, err := fmt.Fprintf(writer, `{"choices":[{"message":{"role":"assistant","content":"fixture answer"},"finish_reason":%q}],"usage":{"prompt_tokens":11,"completion_tokens":4}}`, reason)
					require.NoError(t, err)
				}
				require.NoError(t, writer.Finalize())

				store := &continuationRecorder{}
				service := newTestService().WithLLMEscalation(store, &blockingEscalationJudge{})
				turn := &llmTurn{session: llmescalation.Session{Config: llmescalation.Config{Cadence: 3}}}
				service.completeLLM(t.Context(), Completion{Turn: &Turn{llm: turn}, Body: rec.Body.Bytes(), Format: translate.EscalationResponseResponses})

				if reason == "stop" {
					require.Len(t, store.saved, 1)
					require.NotEmpty(t, store.saved[0].ResponseID)
					require.Contains(t, string(store.saved[0].History), "fixture answer")
					require.Equal(t, 1, store.completeCalls)
					return
				}
				require.Empty(t, store.saved, "an incomplete response must not be saved as continuation history")
				require.Zero(t, store.completeCalls, "an incomplete response must not advance the completed-turn counter")
			})
		}
	}
}
