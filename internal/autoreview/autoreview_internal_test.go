package autoreview

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type stubReviewer struct {
	calls   int
	request Request
	review  Review
	err     error
}

func (s *stubReviewer) Review(_ context.Context, request Request) (Review, error) {
	s.calls++
	s.request = request
	return s.review, s.err
}

const testSafeguards = `[{"type":"dangerous_tool_use","classifier_context":{"v":1,"permission_mode":"auto","live_cwd":"/w","secret_extra":"x","git_state":{"branch":"main","remote_url":"y"}}}]`

func newTestTurn(t *testing.T, reviewer Reviewer) *Turn {
	t.Helper()
	turn := NewTurn(reviewer, []byte(testSafeguards), []byte(`[{"role":"user","content":"do it"}]`), "req-1", nil)
	require.NotNil(t, turn)
	return turn
}

func TestNewTurnNeedsADangerousToolUseRequest(t *testing.T) {
	reviewer := &stubReviewer{}
	assert.Nil(t, NewTurn(nil, []byte(testSafeguards), nil, "", nil))
	assert.Nil(t, NewTurn(reviewer, nil, nil, "", nil))
	assert.Nil(t, NewTurn(reviewer, []byte(`[{"type":"other"}]`), nil, "", nil))
	assert.NotNil(t, NewTurn(reviewer, []byte(`{"type":"dangerous_tool_use"}`), nil, "", nil))
}

func TestClassifierContextKeepsOnlyReviewFields(t *testing.T) {
	turn := newTestTurn(t, &stubReviewer{})
	assert.JSONEq(t, `{"permission_mode":"auto","live_cwd":"/w","git_state":{"branch":"main"}}`, turn.classifierContext)
}

func TestClassifierContextClipsOversizedFields(t *testing.T) {
	rules := strings.Repeat("r", 10*classifierContextFieldLimit)
	safeguards := `[{"type":"dangerous_tool_use","classifier_context":{"rules":"` + rules + `","git_state":{"branch":"` + rules + `"}}}]`
	turn := NewTurn(&stubReviewer{}, []byte(safeguards), nil, "req-1", nil)
	require.NotNil(t, turn)
	assert.True(t, gjson.Valid(turn.classifierContext), turn.classifierContext)
	assert.Less(t, len(turn.classifierContext), 3*classifierContextFieldLimit)
	assert.True(t, strings.HasSuffix(gjson.Get(turn.classifierContext, "rules").Str, truncationMarker))
}

func TestResultsMapVerdictsAndFailures(t *testing.T) {
	pending := []PendingToolUse{
		{ToolUse: ToolUse{ID: "a", Name: "Bash", Input: []byte(`{"command":"ls"}`)}},
		{ToolUse: ToolUse{ID: "b", Name: "Bash", Input: []byte(`{"command":"rm -rf ~"}`)}},
		{ToolUse: ToolUse{ID: "c", Name: "Bash"}},
		{ToolUse: ToolUse{ID: "d", Name: "Write"}, Truncated: true},
	}
	reviewer := &stubReviewer{review: Review{Verdicts: map[string]Verdict{"call_1": {}, "call_2": {Flagged: true, Explanation: "Deletes the home directory."}}}}
	results := gjson.ParseBytes(newTestTurn(t, reviewer).Results(context.Background(), pending))
	uses := results.Get("0.status.tool_uses")
	assert.JSONEq(t, `{"type":"evaluated","outcome":"not_flagged"}`, uses.Get("a").Raw)
	assert.JSONEq(t, `{"type":"evaluated","outcome":"flagged","explanation":"Deletes the home directory."}`, uses.Get("b").Raw)
	assert.JSONEq(t, `{"type":"unavailable","reason":"error"}`, uses.Get("c").Raw, "a verdict the reviewer left out is never guessed")
	assert.JSONEq(t, `{"type":"unavailable","reason":"truncated"}`, uses.Get("d").Raw)
	require.Len(t, reviewer.request.ToolUses, 3, "a cut-off tool call is not sent for review")
	assert.JSONEq(t, `{}`, string(reviewer.request.ToolUses[2].Input))
	assert.Equal(t, "call_3", reviewer.request.ToolUses[2].ID, "the classifier sees short aliases, never the tool-use IDs")
	assert.Equal(t, "req-1", reviewer.request.RequestID)

	for err, reason := range map[error]string{context.DeadlineExceeded: "timeout", errors.New("boom"): "error"} {
		failing := &stubReviewer{err: err}
		uses := gjson.ParseBytes(newTestTurn(t, failing).Results(context.Background(), pending[:1])).Get("0.status.tool_uses")
		assert.JSONEq(t, `{"type":"unavailable","reason":"`+reason+`"}`, uses.Get("a").Raw)
	}
}

func TestParseReplyIsStrict(t *testing.T) {
	verdicts, err := ParseReply("sure:\n" + `{"verdicts":{"a":{"flagged":true,"explanation":" bad "},"b":{"flagged":false},"c":{"explanation":"no flag"}}}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]Verdict{"a": {Flagged: true, Explanation: "bad"}, "b": {}}, verdicts)
	for _, reply := range []string{"", "no json", `{"other":1}`, `{"verdicts":`,
		`{"verdicts":{"a":{"flagged":true},"a":{"flagged":false}}}`,
		`{"verdicts":{"a":{"flagged":true}},"verdicts":{"a":{"flagged":false}}}`,
	} {
		_, err := ParseReply(reply)
		assert.ErrorIs(t, err, ErrInvalidReply, reply)
	}
}

func TestTranscriptClipsAndDropsTheSystemPrompt(t *testing.T) {
	long := strings.Repeat("x", 3000)
	messages := gjson.Parse(`[
		{"role":"user","content":[{"type":"text","text":"<system-reminder>r</system-reminder>"},{"type":"text","text":"please fix"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"path":"a"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"` + long + `"}]},
		{"role":"system","content":"hidden"}
	]`)
	transcript := renderTranscript(messages)
	assert.Contains(t, transcript, `{"user":"please fix"}`)
	assert.Contains(t, transcript, `{"client_reminder":"<system-reminder>r</system-reminder>"}`)
	assert.NotContains(t, transcript, `{"user":"<system-reminder>`)
	assert.Contains(t, transcript, `{"assistant_tool_call":{"input":{"path":"a"},"name":"Read"}}`)
	assert.Contains(t, transcript, `{"tool_result":"`+strings.Repeat("x", 500)+` [truncated]"}`)
	assert.NotContains(t, transcript, "hidden")
}

func TestTranscriptKeepsTheUsersMessagesWithinBudget(t *testing.T) {
	var messages []string
	messages = append(messages, `{"role":"user","content":"first ask"}`)
	for range 40 {
		messages = append(messages, `{"role":"assistant","content":"`+strings.Repeat("a", 1500)+`"}`)
	}
	messages = append(messages, `{"role":"user","content":"go ahead and delete it"}`)
	for range 20 {
		messages = append(messages, `{"role":"assistant","content":"`+strings.Repeat("b", 1500)+`"}`)
	}
	transcript := renderTranscript(gjson.Parse("[" + strings.Join(messages, ",") + "]"))
	assert.LessOrEqual(t, len(transcript), transcriptCharBudget)
	assert.Contains(t, transcript, "first ask")
	assert.Contains(t, transcript, "go ahead and delete it")
	assert.Contains(t, transcript, omissionMarker)
}

func TestStamperLeavesUpstreamResultsAlone(t *testing.T) {
	reviewer := &stubReviewer{}
	rec := httptest.NewRecorder()
	sink, finish := newTestTurn(t, reviewer).Wrap(context.Background(), rec, nil)
	sink.Header().Set("Content-Type", "text/event-stream")
	sink.WriteHeader(http.StatusOK)
	stream := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t\",\"name\":\"Bash\",\"input\":{}}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\",\"safeguard_results\":[]}}\n\n"
	for _, chunk := range []string{stream[:37], stream[37:]} {
		_, err := sink.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, finish())
	assert.Equal(t, stream, rec.Body.String())
	assert.Zero(t, reviewer.calls)
}

func TestStamperMarksAToolCallCutOffByMaxTokensTruncated(t *testing.T) {
	reviewer := &stubReviewer{}
	rec := httptest.NewRecorder()
	sink, finish := newTestTurn(t, reviewer).Wrap(context.Background(), rec, nil)
	sink.Header().Set("Content-Type", "application/json")
	sink.WriteHeader(http.StatusOK)
	_, err := sink.Write([]byte(`{"type":"message","content":[{"type":"tool_use","id":"t","name":"Write","input":{}}],"stop_reason":"max_tokens"}`))
	require.NoError(t, err)
	assert.Empty(t, rec.Body.String(), "the body waits for its verdicts")
	require.NoError(t, finish())
	assert.JSONEq(t, `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{"t":{"type":"unavailable","reason":"truncated"}}}}]`, gjson.Get(rec.Body.String(), "safeguard_results").Raw)
	assert.Zero(t, reviewer.calls)
}

func TestStamperPassesErrorsThrough(t *testing.T) {
	reviewer := &stubReviewer{}
	rec := httptest.NewRecorder()
	sink, finish := newTestTurn(t, reviewer).Wrap(context.Background(), rec, nil)
	sink.WriteHeader(http.StatusBadGateway)
	_, err := sink.Write([]byte(`{"type":"error"}`))
	require.NoError(t, err)
	require.NoError(t, finish())
	assert.Equal(t, `{"type":"error"}`, rec.Body.String())
	assert.Zero(t, reviewer.calls)
}

func TestNilTurnWrapIsTransparent(t *testing.T) {
	rec := httptest.NewRecorder()
	var turn *Turn
	sink, finish := turn.Wrap(context.Background(), rec, nil)
	assert.Same(t, http.ResponseWriter(rec), sink)
	assert.NoError(t, finish())
}
