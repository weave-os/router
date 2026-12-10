package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/router"
)

type checkpointFixture struct {
	name           string
	frames         []string
	finalItems     string
	wantText       string
	wantError      bool
	limited        bool
	tail           bool
	repeatTerminal bool
}

func checkpointCases() []checkpointFixture {
	const full = "café 🌿 complete."
	const first = "café "
	text := func(index int, event, field, value string) string {
		return fmt.Sprintf(`{"type":"response.output_text.%s","item_id":"msg_a","output_index":0,"content_index":%d,"%s":%q}`, event, index, field, value)
	}
	part := func(value string) string { return fmt.Sprintf(`{"type":"output_text","text":%q}`, value) }
	message := func(parts ...string) string {
		return `{"id":"msg_a","type":"message","role":"assistant","content":[` + strings.Join(parts, ",") + `]}`
	}
	delta := text(0, "delta", "delta", first)
	partDone := `{"type":"response.content_part.done","item_id":"msg_a","output_index":0,"content_index":0,"part":` + part(full) + `}`
	itemDone := func(item string) string {
		return `{"type":"response.output_item.done","output_index":0,"item":` + item + `}`
	}
	done := text(0, "done", "text", full)
	item := message(part(full))
	return []checkpointFixture{
		{name: "terminal-suffix", frames: []string{delta}, finalItems: item, wantText: full},
		{name: "text-done-suffix", frames: []string{delta, done}, wantText: full},
		{name: "part-done-suffix", frames: []string{delta, partDone}, wantText: full},
		{name: "item-done-suffix", frames: []string{delta, itemDone(item)}, wantText: full},
		{name: "second-part-terminal-only", frames: []string{delta}, finalItems: message(part(first), part("🌿 complete.")), wantText: full},
		{name: "different-parts-same-text", frames: []string{delta, text(1, "delta", "delta", first)}, finalItems: message(part(first), part(first)), wantText: first + first},
		{name: "repeat-all-snapshots", frames: []string{delta, done, partDone, itemDone(item), itemDone(item)}, finalItems: item, wantText: full},
		{name: "repeat-terminal-frame", frames: []string{delta}, finalItems: item, wantText: full, repeatTerminal: true},
		{name: "usage-only-terminal", frames: []string{delta}, wantText: first},
		{name: "max-token-suffix", frames: []string{delta}, finalItems: item, wantText: full, limited: true},
		{name: "unterminated-wire-tail", frames: []string{delta}, finalItems: item, wantText: full, tail: true},
		{name: "terminal-prefix-disagrees", frames: []string{delta}, finalItems: message(part("beta 🌿 complete.")), wantText: first, wantError: true},
		{name: "terminal-retypes-part", frames: []string{delta}, finalItems: message(`{"type":"refusal","refusal":"unavailable"}`), wantText: first, wantError: true},
		{name: "terminal-removes-part", frames: []string{delta, text(1, "delta", "delta", "later")}, finalItems: message(part(first)), wantText: first + "later", wantError: true},
		{name: "terminal-prefix-shortens", frames: []string{delta}, finalItems: message(part("caf")), wantText: first, wantError: true},
		{name: "terminal-conflict-wire-tail", frames: []string{delta}, finalItems: message(part("beta 🌿 complete.")), wantText: first, wantError: true, tail: true},
		{name: "gap-before-later-part", frames: []string{delta, text(1, "delta", "delta", "later")}, finalItems: message(part(full), part("later")), wantText: first + "later", wantError: true},
		{name: "gap-before-later-item", frames: []string{delta, itemDone(message(part(first))),
			`{"type":"response.output_text.delta","item_id":"msg_b","output_index":1,"content_index":0,"delta":"Second item."}`},
			finalItems: item + "," + terminalTextSecond, wantText: first + "Second item.", wantError: true},
	}
}

func TestLabResponsesTextCheckpoints(t *testing.T) {
	for _, surface := range []string{"chat", "messages"} {
		for _, fixture := range checkpointCases() {
			t.Run(surface+"/"+fixture.name, func(t *testing.T) { observeCheckpoint(t, surface, fixture) })
		}
	}
}

func (f checkpointFixture) terminal() string {
	status, typ, info := "completed", "response.completed", ""
	if f.limited {
		status, typ, info = "incomplete", "response.incomplete", `,"incomplete_details":{"reason":"max_output_tokens"}`
	}
	return fmt.Sprintf(`{"type":%q,"response":{"id":"resp_fixture","status":%q,"output":[%s],"usage":{"input_tokens":40,"output_tokens":12}%s}}`, typ, status, f.finalItems, info)
}

func observeCheckpoint(t *testing.T, surface string, fixture checkpointFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var attempts, terminals atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path != "/v1/responses" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if !flushResponsesFrame(w, `{"type":"response.created","response":{"id":"resp_fixture","status":"in_progress"}}`) {
			return
		}
		for _, frame := range fixture.frames {
			if !flushResponsesFrame(w, frame) {
				return
			}
		}
		terminals.Add(1)
		if fixture.tail {
			_, _ = fmt.Fprint(w, "data: "+fixture.terminal())
			return
		}
		if flushResponsesFrame(w, fixture.terminal()) && fixture.repeatTerminal {
			terminals.Add(1)
			flushResponsesFrame(w, fixture.terminal())
		}
	}))
	defer upstream.Close()
	adapter := openai.NewClientWithStallTimeouts("fixture", upstream.URL, time.Second, time.Second, time.Second)
	svc := makeProxyService(router.Decision{Provider: providers.ProviderOpenAI, Model: reasoningProgressModel},
		map[string]providers.Client{providers.ProviderOpenAI: adapter}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})
	rec := httptest.NewRecorder()
	var err error
	if surface == "chat" {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(chatToolTurnBody))
		req.Header.Set(routingMarkerHeader, "off")
		err = svc.ProxyOpenAIChatCompletion(ctx, []byte(chatToolTurnBody), rec, req)
	} else {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(gatewayToolTurn))
		req.Header.Set(routingMarkerHeader, "off")
		err = svc.ProxyMessages(ctx, []byte(gatewayToolTurn), rec, req)
	}
	body := rec.Body.String()
	actual, success, usage := labReadText(body, surface)
	failureFrames, reason, integrity := checkpointTermination(body, surface)
	blocksOK := surface != "messages" || labBlocksInOrder(body)
	proof, e := json.Marshal(map[string]any{
		"fixture": fixture.name, "surface": surface, "upstream_attempts": attempts.Load(), "upstream_terminal_events": terminals.Load(),
		"http_status": rec.Code, "success_terminal": success, "reported_output_tokens": usage,
		"blocks_in_order": blocksOK, "text_bytes": len(actual), "expected_text_bytes": len(fixture.wantText),
		"exact_text": actual == fixture.wantText, "error_frames": failureFrames, "proxy_error": err != nil, "stop_reason": reason, "integrity_reason": integrity,
	})
	require.NoError(t, e)
	t.Logf("LAB_STREAM %s", proof)
	assert.EqualValues(t, 1, attempts.Load())
	wantTerminals := 1
	if fixture.repeatTerminal {
		wantTerminals++
	}
	assert.EqualValues(t, wantTerminals, terminals.Load())
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, fixture.wantText, actual)
	if fixture.wantError {
		assert.False(t, success)
		assert.Equal(t, 1, failureFrames)
		require.Error(t, err)
		wantIntegrity := "snapshot_conflict"
		if strings.HasPrefix(fixture.name, "gap-before-") {
			wantIntegrity = "late_text"
		}
		assert.Equal(t, wantIntegrity, integrity)
		return
	}
	require.NoError(t, err)
	assert.True(t, success)
	assert.Equal(t, 0, failureFrames)
	assert.EqualValues(t, 12, usage)
	assert.True(t, blocksOK)
	if fixture.limited && surface == "chat" {
		assert.Equal(t, "length", reason)
	}
	if fixture.limited && surface == "messages" {
		assert.Equal(t, "max_tokens", reason)
	}
}

func checkpointTermination(body, surface string) (int, string, string) {
	errors, stop, integrity := 0, "", ""
	for _, line := range strings.Split(body, "\n") {
		data, found := strings.CutPrefix(line, "data: ")
		if !found {
			continue
		}
		if providerError := gjson.Get(data, "error"); providerError.IsObject() {
			errors++
			switch providerError.Get("message").String() {
			case "upstream Responses text snapshot differs from emitted text":
				integrity = "snapshot_conflict"
			case "upstream Responses text arrived after later output":
				integrity = "late_text"
			}
		}
		path := "choices.0.finish_reason"
		if surface == "messages" {
			path = "delta.stop_reason"
		}
		if reason := gjson.Get(data, path).String(); reason != "" {
			stop = reason
		}
	}
	return errors, stop, integrity
}
