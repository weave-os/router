package telemetry

import (
	"fmt"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
)

func TestUsageJSONRequiresCompleteUsageObject(t *testing.T) {
	for _, tc := range []struct{ provider, body string }{
		{providers.ProviderAnthropic, `{"usage":{"input_tokens":123,"output_tokens":456}}`},
		{providers.ProviderOpenAI, `{"usage":{"prompt_tokens":123,"completion_tokens":456}}`},
		{providers.ProviderGoogle, `{"usageMetadata":{"promptTokenCount":123,"candidatesTokenCount":456}}`},
		{providers.ProviderOpenAI, `{"response":{"usage":{"input_tokens":123,"output_tokens":456}}}`},
	} {
		u := NewUsageExtractor(tc.provider)
		end := strings.Index(tc.body, "456}") + len("456}")
		for i := 0; i < len(tc.body); i++ {
			u.Consume([]byte(tc.body[i : i+1]))
			in, out := u.Tokens()
			if i+1 < end && (in != 0 || out != 0) {
				t.Errorf("%s byte %d before usage closed: %d/%d", tc.provider, i, in, out)
				break
			}
			if i+1 >= end && (in != 123 || out != 456) {
				t.Errorf("%s byte %d complete: %d/%d", tc.provider, i, in, out)
				break
			}
		}
	}
}

func TestUsageExtractorMalformedSSEPreservesPriorSnapshot(t *testing.T) {
	for _, tc := range []struct{ provider, first, partial string }{
		{providers.ProviderAnthropic, "event: message_delta\ndata: " + `{"usage":{"output_tokens":42}}`, "event: message_delta\ndata: " + `{"usage":{"output_tokens":1`},
		{providers.ProviderOpenAI, "data: " + `{"usage":{"completion_tokens":42}}`, "data: " + `{"usage":{"completion_tokens":1`},
		{providers.ProviderGoogle, "data: " + `{"usageMetadata":{"candidatesTokenCount":42}}`, "data: " + `{"usageMetadata":{"candidatesTokenCount":1`},
	} {
		u := NewUsageExtractor(tc.provider)
		u.Consume([]byte(tc.first + "\n\n"))
		u.Consume([]byte(tc.partial + "\n\n"))
		if _, out := u.Tokens(); out != 42 {
			t.Errorf("%s malformed frame replaced 42 with %d", tc.provider, out)
		}
	}
}

func TestUsageJSONNestedCacheAndLateStop(t *testing.T) {
	u := NewUsageExtractor(providers.ProviderAnthropic)
	u.Consume([]byte(`{"usage":{"input_tokens":3,"cache_creation":{"ephemeral_1h_input_tokens":12}`))
	if u.UsageFacts().Present {
		t.Fatal("nested cache object ended before its usage report")
	}
	u.Consume([]byte(`,"output_tokens":4},`))
	if in, out := u.Tokens(); in != 3 || out != 4 || u.OutputLimitReached() {
		t.Fatal("expected usage before the stop reason")
	}
	u.Consume([]byte(`"stop_reason":"max_tokens"`))
	if in, out := u.Tokens(); in != 3 || out != 4 || !u.OutputLimitReached() {
		t.Fatal("expected both usage and output limit")
	}
}

func BenchmarkUsageJSON(b *testing.B) {
	for _, n := range []int{4096, 65536, 1048576} {
		body := []byte(`{"choices":[{"message":{"content":"` + strings.Repeat("x", n) + `"},"finish_reason":"stop"}],"usage":{"prompt_tokens":123,"completion_tokens":456}}`)
		for _, step := range []int{512, 4096, len(body)} {
			b.Run(fmt.Sprintf("%d/%d", n, step), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					u := NewUsageExtractor(providers.ProviderOpenAI)
					for i := 0; i < len(body); i += step {
						u.Consume(body[i:min(i+step, len(body))])
					}
					if in, out := u.Tokens(); in != 123 || out != 456 {
						b.Fatal(in, out)
					}
				}
			})
		}
	}
}
