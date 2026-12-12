package telemetry

import (
	"testing"

	"weave-os/router/internal/providers"
)

func TestUsageExtractorOpenAIAccountingAcrossResponseFraming(t *testing.T) {
	const usage = `{"usage":{"prompt_tokens":100,"completion_tokens":30,"prompt_tokens_details":{"cached_tokens":80}}}`
	for _, tc := range []struct{ name, body string }{
		{"non-stream control", usage},
		{"single-line stream control", "data: " + usage + "\n\n"},
		{"multi-line stream", "data: {\ndata: \"usage\":{\"prompt_tokens\":100,\"completion_tokens\":30,\"prompt_tokens_details\":{\"cached_tokens\":80}}}\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extractor := NewUsageExtractor(providers.ProviderOpenAI)
			extractor.Consume([]byte(tc.body))
			in, out := extractor.Tokens()
			_, cached := extractor.CacheTokens()
			if in != 100 || out != 30 || cached != 80 {
				t.Fatalf("got (input=%d output=%d cached=%d), want (100 30 80)", in, out, cached)
			}
		})
	}
}
