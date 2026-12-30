package anthropic_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func BenchmarkClaudeCodeRouteHistory(b *testing.B) {
	benchmarkClaudeCodeRouteHistory(b, false)
}

func BenchmarkClaudeCodeRouteTextParts(b *testing.B) {
	benchmarkClaudeCodeRouteHistory(b, true)
}

func benchmarkClaudeCodeRouteHistory(b *testing.B, textParts bool) {
	b.Helper()
	const model = "claude-sonnet-5-5"
	engine := compactRouteEngine(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: model}}, model)
	var body bytes.Buffer
	body.WriteString(`{"model":"weave-auto","max_tokens":4096,"messages":[{"role":"user","content":"Review test output"}`)
	for i := range 64 {
		fmt.Fprintf(&body, `,{"role":"assistant","content":[{"type":"tool_use","id":"r%d","name":"Read","input":{"file_path":"report.txt"}}]}`, i)
		fmt.Fprintf(&body, `,{"role":"user","content":[{"type":"tool_result","tool_use_id":"r%d","content":`, i)
		if i%8 == 0 {
			fmt.Fprintf(&body, `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}]`, strings.Repeat("QUJD", 128<<10))
		} else if textParts {
			fmt.Fprintf(&body, `[{"type":"text","text":"%s"}]`, strings.Repeat(`test passed\n`, 3000))
		} else {
			fmt.Fprintf(&body, `"%s"`, strings.Repeat(`test passed\n`, 3000))
		}
		body.WriteString(`}]}`)
	}
	body.WriteString(`]}`)
	b.SetBytes(int64(body.Len()))
	b.ReportAllocs()
	ctx := router.WithStrategy(b.Context(), router.StrategyHMMEmbedding)
	for b.Loop() {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route", bytes.NewReader(body.Bytes()))
		req.Header.Set("X-App", "cli")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(b, http.StatusOK, rec.Code)
	}
}
