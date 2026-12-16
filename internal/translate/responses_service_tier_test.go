package translate_test

import (
	"fmt"
	"net/http"
	"testing"

	"weave-os/router/internal/translate"
	providerusage "weave-os/router/internal/usage"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesTranslationRetainsReportedTier(t *testing.T) {
	for _, name := range []string{"anthropic", "openai_chat"} {
		for _, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/streaming=%t", name, streaming), func(t *testing.T) {
				checkResponsesTierCases(t, name, streaming)
			})
		}
	}
}

func checkResponsesTierCases(t *testing.T, name string, streaming bool) {
	t.Helper()
	for _, tc := range []struct {
		name, terminalField string
		want                providerusage.Speed
	}{
		{"omitted", "", providerusage.SpeedStandard},
		{"unknown", `"service_tier":"auto",`, providerusage.SpeedStandard},
		{"recognized", `"service_tier":"priority",`, providerusage.SpeedFast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &fakeUsageSink{}
			makeWriter := func(w http.ResponseWriter) responsesTranslatorUnderTest {
				if name == "anthropic" {
					return translate.NewResponsesToAnthropicWriter(w, "gpt-5-mini", sink)
				}
				return translate.NewResponsesToOpenAIChatWriter(w, "gpt-5-mini", sink)
			}
			stream := "data: " + `{"type":"response.created","response":{"service_tier":"priority","status":"in_progress"}}` + "\n\n" +
				"data: " + `{"type":"response.in_progress",` + "\n" +
				"data: " + `"response":{"service_tier":"default","status":"in_progress"}}` + "\n\n" +
				"data: " + `{"type":"response.completed","response":{` + tc.terminalField +
				`"id":"resp_tier","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":10000,"input_tokens_details":{"cached_tokens":8000},"output_tokens":1000}}}` + "\n\n"
			rec, err := translateStream(t, makeWriter, streaming, stream)
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), "answer")
			assert.Equal(t, tc.want, sink.facts.Speed)
			assert.Equal(t, 10000, sink.input)
			assert.Equal(t, 8000, sink.cacheRead)
			assert.Equal(t, 1000, sink.output)
		})
	}
}
