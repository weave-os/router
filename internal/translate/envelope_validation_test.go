package translate_test

import (
	"strings"
	"testing"

	"weave-os/router/internal/translate"
)

func TestParseRequestRequiresJSONObject(t *testing.T) {
	parsers := []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
	}{
		{name: "openai", parse: translate.ParseOpenAI},
		{name: "anthropic", parse: translate.ParseAnthropic},
		{name: "gemini", parse: translate.ParseGemini},
	}

	for _, parser := range parsers {
		t.Run(parser.name, func(t *testing.T) {
			t.Run("accepts whitespace-prefixed object", func(t *testing.T) {
				if _, err := parser.parse([]byte(" \t\r\n {\"model\":\"test\"} \n")); err != nil {
					t.Fatalf("expected JSON object to be accepted, got %v", err)
				}
			})

			for _, body := range []string{`[]`, `"text"`, `42`, `true`, `null`} {
				t.Run("rejects "+body, func(t *testing.T) {
					_, err := parser.parse([]byte(body))
					if err == nil || !strings.Contains(err.Error(), "body is not a JSON object") {
						t.Fatalf("expected non-object JSON error for %s, got %v", body, err)
					}
				})
			}

			for _, body := range []string{`{`, `{"model":}`, `[1,`} {
				t.Run("rejects invalid "+body, func(t *testing.T) {
					_, err := parser.parse([]byte(body))
					if err == nil || !strings.Contains(err.Error(), "invalid JSON") {
						t.Fatalf("expected invalid JSON error for %s, got %v", body, err)
					}
				})
			}
		})
	}
}

func BenchmarkParseAnthropicLargeJSONObject(b *testing.B) {
	body := []byte(`{"model":"benchmark","padding":"` + strings.Repeat("x", 500*1024) + `"}`)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := translate.ParseAnthropic(body); err != nil {
			b.Fatal(err)
		}
	}
}
