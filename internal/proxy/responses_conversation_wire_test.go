package proxy_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type conversationWireFixture struct {
	t        *testing.T
	mode     string
	stateful bool
	mu       sync.Mutex
	calls    int
	appends  int
	created  <-chan struct{}
}

func (f *conversationWireFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	body, err := io.ReadAll(r.Body)
	assert.NoError(f.t, err)
	assert.Equal(f.t, http.MethodPost, r.Method)
	assert.Equal(f.t, "/v1/responses", r.URL.Path)
	assert.Equal(f.t, "count this turn once", gjson.GetBytes(body, "input").Str)
	if f.stateful {
		assert.Equal(f.t, "conv_wire_fixture", gjson.GetBytes(body, "conversation.id").Str)
		f.appends++
	} else {
		assert.False(f.t, gjson.GetBytes(body, "conversation").Exists())
	}
	output := "[]"
	outputTokens := 0
	if f.calls > 1 {
		output = `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"replayed answer"}]}]`
		outputTokens = 9
	}
	statusField := `,"status":"completed"`
	if f.mode == "sse_event_only" && f.calls == 1 {
		statusField = ""
	}
	payload := fmt.Sprintf(`{"id":"resp_wire_%d","object":"response"%s,"output":%s,"usage":{"input_tokens":%d,"output_tokens":%d}}`, f.calls, statusField, output, 128*f.calls, outputTokens)
	if f.mode == "json" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
		return
	}
	f.writeStream(w, payload)
}

func (f *conversationWireFixture) writeStream(w http.ResponseWriter, payload string) {
	w.Header().Set("Content-Type", "text/event-stream")
	record := "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + payload + "}\n\n"
	if f.mode == "sse_flush" {
		flusher, ok := w.(http.Flusher)
		if !ok {
			f.t.Error("loopback server cannot flush")
			return
		}
		_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_wire_%d\",\"status\":\"in_progress\"}}\n\n", f.calls)
		flusher.Flush()
		select {
		case <-f.created:
		case <-time.After(2 * time.Second):
			f.t.Error("router did not deliver the flushed response.created before the terminal")
		}
		split := len(record) / 2
		_, _ = io.WriteString(w, record[:split])
		flusher.Flush()
		record = record[split:]
	}
	_, _ = io.WriteString(w, record)
}

func (f *conversationWireFixture) counts() (calls, appends int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.appends
}

func TestResponsesConversationWireAccounting(t *testing.T) {
	for _, mode := range []string{"json", "sse", "sse_flush", "sse_event_only"} {
		for _, stateful := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/stateful_%t", mode, stateful), func(t *testing.T) {
				verifyConversationWireCase(t, mode, stateful)
			})
		}
	}
}

func verifyConversationWireCase(t *testing.T, mode string, stateful bool) {
	t.Helper()
	created := make(chan struct{})
	upstream := &conversationWireFixture{t: t, mode: mode, stateful: stateful, created: created}
	server := httptest.NewServer(http.HandlerFunc(upstream.serve))
	defer server.Close()
	client := openai.NewClient("fixture-only", server.URL)
	repo := &capturingBillingRepo{}
	svc := proxy.WithDeps(openAIChatService(client), proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)}})
	fields := ""
	wantAttempt, wantAppends, wantOutput := 2, 0, 9
	if stateful {
		fields = `,"conversation":{"id":"conv_wire_fixture"}`
		wantAttempt, wantAppends, wantOutput = 1, 1, 0
	}
	body := fmt.Sprintf(`{"model":"gpt-5.6-luna","stream":%t,"input":"count this turn once"%s}`, mode != "json", fields)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))
	rec := &conversationWireRecorder{ResponseRecorder: httptest.NewRecorder(), created: created}
	err := svc.ProxyOpenAIResponses(proxyContextWithExternalID(t, "conversation-wire-fixture"), []byte(body), rec, req)
	calls, appends := upstream.counts()
	debits := repo.recordedDebits()
	terminal := wireConversationTerminal(rec.Body.String(), mode != "json")
	var notional int64
	for _, debit := range debits {
		notional += debit.NotionalCostMicros
	}
	t.Logf("calls=%d appends=%d http=%d debits=%d notional_micros=%d completed=%t failed=%t client_input=%d client_output=%d",
		calls, appends, rec.Code, len(debits), notional, terminal.Exists(), strings.Contains(rec.Body.String(), `"type":"response.failed"`),
		terminal.Get("usage.input_tokens").Int(), terminal.Get("usage.output_tokens").Int())
	if mode == "sse_flush" && !stateful {
		require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
		assert.Equal(t, 1, calls)
		assert.Zero(t, appends)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, 1, strings.Count(rec.Body.String(), `"type":"response.failed"`))
		assert.False(t, terminal.Exists())
		assert.Empty(t, debits)
		return
	}
	require.NoError(t, err)
	assert.Equal(t, wantAttempt, calls)
	assert.Equal(t, wantAppends, appends)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, fmt.Sprintf("resp_wire_%d", wantAttempt), terminal.Get("id").Str)
	if mode == "sse_event_only" && stateful {
		assert.False(t, terminal.Get("status").Exists())
	} else {
		assert.Equal(t, "completed", terminal.Get("status").Str)
	}
	assert.EqualValues(t, 128*wantAttempt, terminal.Get("usage.input_tokens").Int())
	assert.EqualValues(t, wantOutput, terminal.Get("usage.output_tokens").Int())
	if mode != "json" {
		assert.Equal(t, 1, strings.Count(rec.Body.String(), `"type":"response.completed"`))
	}
	require.Len(t, debits, 1)
	price, ok := catalog.PriceFor(providers.ProviderOpenAI, "gpt-5.6-luna")
	require.True(t, ok)
	input := 128 * wantAttempt
	wantCost := catalog.USDToMicros(catalog.EffectiveInputCost(input, 0, 0, price, providers.ProviderOpenAI, catalog.UsageModifiers{}) +
		catalog.EffectiveOutputCost(input, wantOutput, price, catalog.UsageModifiers{}))
	assert.Positive(t, wantCost)
	assert.Equal(t, wantCost, debits[0].NotionalCostMicros)
}

func wireConversationTerminal(body string, stream bool) gjson.Result {
	if !stream {
		return gjson.Parse(body)
	}
	for _, line := range strings.Split(body, "\n") {
		if payload, ok := strings.CutPrefix(line, "data: "); ok && gjson.Get(payload, "type").Str == "response.completed" {
			return gjson.Get(payload, "response")
		}
	}
	return gjson.Result{}
}

type conversationWireRecorder struct {
	*httptest.ResponseRecorder
	once    sync.Once
	created chan struct{}
}

func (r *conversationWireRecorder) Write(p []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(p)
	if err == nil && bytes.Contains(p, []byte(`"type":"response.created"`)) {
		r.once.Do(func() { close(r.created) })
	}
	return n, err
}
