package telemetry

import (
	"fmt"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
)

func TestUsageExtractorIgnoresSSEMetadataAcrossWrites(t *testing.T) {
	const record = "data: " + `{"usage":{"prompt_tokens":12,"completion_tokens":7}}` + "\n\n"
	const metadata = `{"usage":{"prompt_tokens":3,"completion_tokens":2}}`
	for _, field := range []string{": ", "id: ", "event: "} {
		t.Run(field, func(t *testing.T) {
			frame := []byte(field + metadata + "\r\ndata: [DONE]\r\n\r\n")
			for split := 0; split <= len(frame); split++ {
				u := NewUsageExtractor(providers.ProviderOpenAI)
				u.Consume([]byte(record))
				for _, chunk := range [][]byte{frame[:split], frame[split:]} {
					u.Consume(chunk)
					if in, out := u.Tokens(); in != 12 || out != 7 {
						t.Fatalf("split %d: got %d input and %d output tokens", split, in, out)
					}
				}
			}
		})
	}
}

func TestUsageExtractorReadsPendingSSEData(t *testing.T) {
	const tail = "event: response.completed\ndata: " + `{"response":{"usage":{"input_tokens":42,` + "\ndata: " + `"output_tokens":17}}}`
	u := NewUsageExtractor(providers.ProviderOpenAI)
	for i := 0; i < len(tail); i++ {
		u.Consume([]byte(tail[i : i+1]))
	}
	for _, suffix := range []string{"", "\n", "\n"} {
		u.Consume([]byte(suffix))
		if in, out := u.Tokens(); in != 42 || out != 17 {
			t.Fatalf("got %d input and %d output tokens", in, out)
		}
	}
}

func TestUsageExtractorPendingSSESignalsAreReadOnly(t *testing.T) {
	u := NewUsageExtractor(providers.ProviderOpenAI)
	u.Consume([]byte("data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}` + "\n\n"))
	u.Consume([]byte("data: " + `{"choices":[{"delta":{"tool_calls":[{"index":1}]},"finish_reason":"length"}]}`))
	for range 2 {
		if reason, calls, ok := u.OpenAIChatResponse(); !ok || reason != "length" || calls != 2 || !u.OutputLimitReached() {
			t.Fatalf("pending response: %q, %d calls, observed=%t", reason, calls, ok)
		}
		if len(u.toolCallIdxs) != 1 || u.outputLimitReached {
			t.Fatal("reading pending data changed committed state")
		}
	}
	u.Consume([]byte("\n\n"))
	if len(u.toolCallIdxs) != 2 || !u.OutputLimitReached() {
		t.Fatal("framed event was not committed")
	}
}

func TestUsageExtractorJSONAfterKeepalive(t *testing.T) {
	body := []byte(": keepalive\n\n" + `{"usage":{"prompt_tokens":12,"completion_tokens":7}}`)
	for split := 0; split <= len(body); split++ {
		u := NewUsageExtractor(providers.ProviderOpenAI)
		u.Consume(body[:split])
		u.Consume(body[split:])
		if in, out := u.Tokens(); in != 12 || out != 7 {
			t.Fatalf("split %d: got %d input and %d output tokens", split, in, out)
		}
	}
}

func BenchmarkUsageExtractorFragmentedSSE(b *testing.B) {
	for _, size := range []int{64, 256, 1024} {
		b.Run(fmt.Sprintf("%dKiB", size), func(b *testing.B) {
			body := []byte("data: " + `{"choices":[{"delta":{"content":"` + strings.Repeat("x", size*1024) + `"}}]}` + "\n\ndata: " + `{"usage":{"prompt_tokens":12,"completion_tokens":7}}` + "\n\n")
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				u := NewUsageExtractor(providers.ProviderOpenAI)
				for i := 0; i < len(body); i += 4096 {
					u.Consume(body[i:min(i+4096, len(body))])
				}
				if in, out := u.Tokens(); in != 12 || out != 7 {
					b.Fatal(in, out)
				}
			}
		})
	}
}

func TestUsageExtractorPendingSSEWaitsForCompleteJSON(t *testing.T) {
	u := NewUsageExtractor(providers.ProviderOpenAI)
	u.Consume([]byte("data: " + `{"usage":{"completion_tokens":7}}` + "\n\n"))
	u.Consume([]byte("data: " + `{"usage":{"completion_tokens":1`))
	if _, out := u.Tokens(); out != 7 {
		t.Fatalf("incomplete count replaced previous usage: got %d, want 7", out)
	}
	u.Consume([]byte("7}}"))
	if _, out := u.Tokens(); out != 17 {
		t.Fatalf("complete payload before delimiter: got %d, want 17", out)
	}
}
