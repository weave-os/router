package requestcontext_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/requestcontext"
)

func TestCanonicalConversationIdentityGolden(t *testing.T) {
	const sessionUUID = "12345678-1234-1234-1234-123456789abc"
	for _, test := range []struct {
		name    string
		surface requestcontext.ConversationSurface
		headers map[string]string
		body    string
		want    string
	}{
		{"claude header precedence", requestcontext.ConversationAnthropic, map[string]string{"X-Claude-Code-Session-Id": "claude", "Session-Id": "codex", "Thread-Id": "thread"}, `{}`, "claude"},
		{"claude body overlay", requestcontext.ConversationAnthropic, map[string]string{"X-Claude-Code-Session-Id": "header"}, `{"metadata":{"user_id":"{\"session_id\":\"body\",\"account_uuid\":\"untrusted\"}"}}`, "body"},
		{"claude bundled uuid", requestcontext.ConversationAnthropic, nil, `{"metadata":{"user_id":"user_account_session_` + sessionUUID + `"}}`, sessionUUID},
		{"claude alternate json key keeps header", requestcontext.ConversationAnthropic, map[string]string{"Session-Id": "header"}, `{"metadata":{"user_id":"{\"conversationId\":\"body\"}"}}`, "header"},
		{"claude alternate json fallback", requestcontext.ConversationAnthropic, nil, `{"metadata":{"user_id":"{\"conversationId\":\"body\"}"}}`, "body"},
		{"chat header before user", requestcontext.ConversationChat, map[string]string{"Session-Id": "header"}, `{"user":"body"}`, "header"},
		{"chat user before metadata", requestcontext.ConversationChat, nil, `{"user":"body","metadata":{"user_id":"other"}}`, "body"},
		{"chat legacy raw bound", requestcontext.ConversationChat, nil, `{"user":"` + strings.Repeat("a", 65) + `"}`, strings.Repeat("a", 64)},
		{"oversized json session id is not a body identity", requestcontext.ConversationChat, nil, `{"user":"{\"session_id\":\"` + strings.Repeat("a", 129) + `\",\"conversationId\":\"body\"}"}`, "body"},
		{"oversized claude metadata session id stays rejected", requestcontext.ConversationAnthropic, nil, `{"metadata":{"user_id":"{\"session_id\":\"` + strings.Repeat("a", 129) + `\",\"conversation_id\":\"body\"}"}}`, "body"},
		{"oversized header falls through", requestcontext.ConversationResponses, map[string]string{"X-Claude-Code-Session-Id": strings.Repeat("a", 129), "Session-Id": "codex"}, `{}`, "codex"},
		{"responses thread fallback", requestcontext.ConversationResponses, map[string]string{"Thread-Id": "thread"}, `{"input":"compacted text"}`, "thread"},
		{"responses does not project user", requestcontext.ConversationResponses, nil, `{"user":"ignored","metadata":{"user_id":"body"}}`, "body"},
		{"gemini header before metadata", requestcontext.ConversationGemini, map[string]string{"Session-Id": "header"}, `{"metadata":{"user_id":"body"}}`, "header"},
		{"gemini metadata", requestcontext.ConversationGemini, nil, `{"metadata":{"user_id":"prefix_` + sessionUUID + `"}}`, sessionUUID},
		{"no first-message fallback", requestcontext.ConversationAnthropic, nil, `{"messages":[{"role":"user","content":"hello"}]}`, ""},
		{"opencode session", requestcontext.ConversationResponses, map[string]string{"X-OpenCode-Session": "ses_opencode"}, `{}`, "ses_opencode"},
		{"opencode v1 session", requestcontext.ConversationResponses, map[string]string{"X-OpenCode-Session-Id": "ses_opencode_v1"}, `{}`, "ses_opencode_v1"},
		{"opencode subagent binds parent", requestcontext.ConversationResponses, map[string]string{"X-OpenCode-Session": "ses_child", "X-Parent-Session-Id": "ses_parent"}, `{}`, "ses_parent"},
		{"standard header before opencode", requestcontext.ConversationResponses, map[string]string{"Session-Id": "plugin", "X-OpenCode-Session": "ses_opencode"}, `{}`, "plugin"},
		{"opencode before metadata", requestcontext.ConversationResponses, map[string]string{"X-OpenCode-Session": "ses_opencode"}, `{"metadata":{"user_id":"body"}}`, "ses_opencode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			headers := make(http.Header)
			for name, value := range test.headers {
				headers.Set(name, value)
			}
			assert.Equal(t, test.want, requestcontext.CanonicalConversationID(headers, []byte(test.body), test.surface))
		})
	}
}

func TestFreeHandConversationIdentity(t *testing.T) {
	const sessionID = "12345678-1234-1234-1234-123456789abc"
	for _, tc := range []struct {
		name, userAgent, appHeader, clientSession, standardSession, want, wantApp string
	}{
		{"FreeHand tool follow-up", "freehand/0.1.5", "", sessionID, "", sessionID, requestcontext.ClientAppFreeHand},
		{"eval keeps the FreeHand session", "", requestcontext.EvalClientAppPrefix + requestcontext.ClientAppFreeHand, sessionID, "", sessionID, "eval"},
		{"standard header wins", "freehand/0.1.5", "", sessionID, "canonical", "canonical", requestcontext.ClientAppFreeHand},
		{"oversized FreeHand header is ignored", "freehand/0.1.5", "", strings.Repeat("a", 129), "", "", requestcontext.ClientAppFreeHand},
		{"unrecognized client ignores the alias", "other/1.0", "", sessionID, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := make(http.Header)
			headers.Set("User-Agent", tc.userAgent)
			headers.Set("X-App", tc.appHeader)
			headers.Set("session_id", tc.clientSession)
			headers.Set("Session-Id", tc.standardSession)
			assert.Equal(t, tc.want, requestcontext.CanonicalConversationID(headers, []byte(`{"input":"compacted follow-up"}`), requestcontext.ConversationResponses))
			identity := requestcontext.ClientIdentityFromHeaders(headers)
			assert.Equal(t, tc.want, identity.SessionID)
			assert.Equal(t, tc.wantApp, requestcontext.CompletionLogClientApp(identity))
		})
	}
}

func TestOpenCodeSessionIDFromHeaders(t *testing.T) {
	for _, test := range []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"own session", map[string]string{"X-OpenCode-Session": "ses_opencode"}, "ses_opencode"},
		{"v1 own session", map[string]string{"X-OpenCode-Session-Id": "ses_opencode_v1"}, "ses_opencode_v1"},
		{"v2 session wins over v1", map[string]string{"X-OpenCode-Session": "ses_v2", "X-OpenCode-Session-Id": "ses_v1"}, "ses_v2"},
		{"oversized v2 falls back to v1", map[string]string{"X-OpenCode-Session": strings.Repeat("a", 129), "X-OpenCode-Session-Id": "ses_v1"}, "ses_v1"},
		{"subagent uses parent session", map[string]string{"X-OpenCode-Session": "ses_child", "X-Parent-Session-Id": "ses_parent"}, "ses_parent"},
		{"parent session alone is ignored", map[string]string{"X-Parent-Session-Id": "ses_parent"}, ""},
		{"oversized parent falls back to own session", map[string]string{"X-OpenCode-Session": "ses_child", "X-Parent-Session-Id": strings.Repeat("a", 129)}, "ses_child"},
		{"oversized session", map[string]string{"X-OpenCode-Session": strings.Repeat("a", 129)}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			headers := make(http.Header)
			for name, value := range test.headers {
				headers.Set(name, value)
			}
			assert.Equal(t, test.want, requestcontext.OpenCodeSessionIDFromHeaders(headers))
		})
	}
}

func TestConversationIdentitySurvivesCompactionAndSubagents(t *testing.T) {
	headers := make(http.Header)
	headers.Set("Session-Id", "conversation")
	for _, body := range []string{`{"messages":[{"role":"user","content":"first"}]}`, `{"messages":[{"role":"user","content":"compacted"}]}`, `{"messages":[{"role":"user","content":"subagent"}]}`} {
		assert.Equal(t, "conversation", requestcontext.CanonicalConversationID(headers, []byte(body), requestcontext.ConversationChat))
	}
}

func TestCursorAgentSessionIDStorePathWithSpaces(t *testing.T) {
	const agentID = "5fd236bb-2901-4cf0-8fa6-8f6ec342b8d2"
	text := "<user_info>\\nAvailable persistent agent stores:\\n- Current agent's store: /Users/dev/Library/Application Support/Cursor/AgentStores/cursor_agent_stores/" + agentID + "/files\\n- User's personal store: /Users/dev/Library/Application Support/Cursor/AgentStores/cursor_agent_stores/t1-u2/files\\n</user_info>"
	body := `{"messages":[{"role":"user","content":"` + text + `"}]}`
	assert.Equal(t, agentID, requestcontext.CursorAgentSessionID([]byte(body)))

	personalOnly := strings.Replace(body, "Current agent's store: /Users/dev/Library/Application Support/Cursor/AgentStores/cursor_agent_stores/"+agentID+"/files", "Current agent's store: none", 1)
	assert.Empty(t, requestcontext.CursorAgentSessionID([]byte(personalOnly)), "the personal store must never be read as the agent id")
}

func TestAnthropicClientSessionID(t *testing.T) {
	openCode := http.Header{}
	openCode.Set("User-Agent", "opencode/1.0.0")
	openCode.Set(requestcontext.OpenCodeSessionHeader, "ses_opencode")
	assert.Equal(t, "ses_opencode", requestcontext.AnthropicClientSessionID(openCode, requestcontext.ClaudeCodeMetadata{}))

	openCode.Set(requestcontext.ClaudeCodeSessionHeader, "claude-session")
	assert.Equal(t, "claude-session", requestcontext.AnthropicClientSessionID(openCode, requestcontext.ClaudeCodeMetadata{}))
	assert.Equal(t, "metadata-session", requestcontext.AnthropicClientSessionID(openCode, requestcontext.ClaudeCodeMetadata{SessionID: "metadata-session"}))

	other := http.Header{}
	other.Set(requestcontext.OpenCodeSessionHeader, "ses_not_opencode")
	assert.Empty(t, requestcontext.AnthropicClientSessionID(other, requestcontext.ClaudeCodeMetadata{}))
}
