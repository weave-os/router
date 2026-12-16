package proxy

import (
	"strings"
	"testing"

	"weave-os/router/internal/router"
)

func TestBoundRouterFeedbackTrainingDeltaBoundsMessagesToolItemsAndMetadata(t *testing.T) {
	messages := make([]router.ConversationMessage, maxRouterFeedbackTrainingMessages+24)
	for i := range messages {
		calls := make([]router.ConversationToolCall, 5)
		results := make([]router.ConversationToolResult, 5)
		for j := range calls {
			keys := make([]string, maxRouterFeedbackToolInputKeys)
			for k := range keys {
				keys[k] = strings.Repeat("k", maxRouterFeedbackToolFieldBytes+20)
			}
			calls[j] = router.ConversationToolCall{
				Name:      strings.Repeat("n", maxRouterFeedbackToolFieldBytes+20),
				InputKeys: keys,
				InputJSON: strings.Repeat("i", 700),
			}
			results[j] = router.ConversationToolResult{
				ToolUseID: strings.Repeat("r", maxRouterFeedbackToolFieldBytes+20),
				Text:      strings.Repeat("t", 700),
			}
		}
		messages[i] = router.ConversationMessage{
			Role:        "assistant",
			Text:        strings.Repeat("m", 700),
			ToolCalls:   calls,
			ToolResults: results,
		}
	}

	bounded, truncated := boundRouterFeedbackTrainingDelta(messages)
	if !truncated {
		t.Fatal("expected truncation for oversized message history and tool payloads")
	}
	if len(bounded) == 0 || len(bounded) > maxRouterFeedbackTrainingMessages {
		t.Fatalf("retained %d messages, want between 1 and %d", len(bounded), maxRouterFeedbackTrainingMessages)
	}

	toolItems := 0
	stringBytes := 0
	for _, message := range bounded {
		if len(message.Role) > maxRouterFeedbackToolFieldBytes {
			t.Fatalf("message role length %d exceeds %d", len(message.Role), maxRouterFeedbackToolFieldBytes)
		}
		stringBytes += len(message.Role) + len(message.Text)
		for _, call := range message.ToolCalls {
			toolItems++
			stringBytes += len(call.Name) + len(call.InputJSON)
			if len(call.Name) > maxRouterFeedbackToolFieldBytes {
				t.Fatalf("tool name length %d exceeds %d", len(call.Name), maxRouterFeedbackToolFieldBytes)
			}
			if len(call.InputKeys) > maxRouterFeedbackToolInputKeys {
				t.Fatalf("retained %d input keys, want at most %d", len(call.InputKeys), maxRouterFeedbackToolInputKeys)
			}
			for _, key := range call.InputKeys {
				stringBytes += len(key)
				if len(key) > maxRouterFeedbackToolFieldBytes {
					t.Fatalf("input key length %d exceeds %d", len(key), maxRouterFeedbackToolFieldBytes)
				}
			}
		}
		for _, result := range message.ToolResults {
			toolItems++
			stringBytes += len(result.ToolUseID) + len(result.ExitCategory) + len(result.Text)
			if len(result.ToolUseID) > maxRouterFeedbackToolFieldBytes {
				t.Fatalf("tool result ID length %d exceeds %d", len(result.ToolUseID), maxRouterFeedbackToolFieldBytes)
			}
			if len(result.ExitCategory) > maxRouterFeedbackToolFieldBytes {
				t.Fatalf("tool result exit category length %d exceeds %d", len(result.ExitCategory), maxRouterFeedbackToolFieldBytes)
			}
		}
	}
	if toolItems > maxRouterFeedbackTrainingToolItems {
		t.Fatalf("retained %d tool payloads, want at most %d", toolItems, maxRouterFeedbackTrainingToolItems)
	}
	if stringBytes > maxRouterFeedbackTrainingDeltaBytes {
		t.Fatalf("retained %d string bytes, want at most %d", stringBytes, maxRouterFeedbackTrainingDeltaBytes)
	}
}

func TestBoundRouterFeedbackTrainingDeltaCapsManySmallToolItems(t *testing.T) {
	messages := make([]router.ConversationMessage, maxRouterFeedbackTrainingMessages)
	for i := range messages {
		calls := make([]router.ConversationToolCall, 4)
		results := make([]router.ConversationToolResult, 4)
		for j := range calls {
			calls[j] = router.ConversationToolCall{Name: "exec", InputKeys: []string{"path"}}
			results[j] = router.ConversationToolResult{ToolUseID: "toolu", ExitCategory: "success"}
		}
		messages[i] = router.ConversationMessage{
			Role:        "assistant",
			Text:        "short message",
			ToolCalls:   calls,
			ToolResults: results,
		}
	}

	bounded, truncated := boundRouterFeedbackTrainingDelta(messages)
	if !truncated {
		t.Fatal("expected truncation when the total tool-item limit is exceeded")
	}
	toolItems := 0
	for _, message := range bounded {
		toolItems += len(message.ToolCalls) + len(message.ToolResults)
	}
	if toolItems != maxRouterFeedbackTrainingToolItems {
		t.Fatalf("retained %d tool payloads, want exactly %d", toolItems, maxRouterFeedbackTrainingToolItems)
	}
}

func TestBoundRouterFeedbackTrainingDeltaPreservesMessageCountTruncation(t *testing.T) {
	messages := make([]router.ConversationMessage, maxRouterFeedbackTrainingMessages+1)
	for i := range messages {
		messages[i] = router.ConversationMessage{Role: "assistant", Text: "short"}
	}

	bounded, truncated := boundRouterFeedbackTrainingDelta(messages)
	if !truncated {
		t.Fatal("expected message-count truncation to be reported")
	}
	if len(bounded) != maxRouterFeedbackTrainingMessages {
		t.Fatalf("retained %d messages, want %d", len(bounded), maxRouterFeedbackTrainingMessages)
	}
}

func TestBoundRouterFeedbackTrainingDeltaPreservesToolItemTruncation(t *testing.T) {
	newest := router.ConversationMessage{
		Role: "assistant",
		ToolCalls: make([]router.ConversationToolCall, maxRouterFeedbackTrainingToolItems+1),
	}
	for i := range newest.ToolCalls {
		newest.ToolCalls[i] = router.ConversationToolCall{Name: "exec"}
	}
	older := router.ConversationMessage{Role: "user", Text: "older"}

	bounded, truncated := boundRouterFeedbackTrainingDelta([]router.ConversationMessage{older, newest})
	if !truncated {
		t.Fatal("expected tool-item truncation to be reported")
	}
	if len(bounded) != 2 {
		t.Fatalf("retained %d messages, want 2", len(bounded))
	}
	if len(bounded[1].ToolCalls) != maxRouterFeedbackTrainingToolItems {
		t.Fatalf("retained %d tool calls, want %d", len(bounded[1].ToolCalls), maxRouterFeedbackTrainingToolItems)
	}
}

func TestBoundRouterFeedbackTrainingDeltaDropsRoleThatDoesNotFit(t *testing.T) {
	messages := []router.ConversationMessage{
		{Role: "user", Text: "older prompt"},
		{
			Role: "assistant",
			Text: strings.Repeat("x", maxRouterFeedbackTrainingDeltaBytes-len("assistant")-1),
		},
	}

	bounded, truncated := boundRouterFeedbackTrainingDelta(messages)
	if !truncated {
		t.Fatal("expected role to be dropped when it does not fit the remaining budget")
	}
	if len(bounded) != 1 {
		t.Fatalf("retained %d messages, want only the newest complete-role message", len(bounded))
	}
	if bounded[0].Role != "assistant" {
		t.Fatalf("retained partial or unexpected role %q", bounded[0].Role)
	}
}

func TestBoundRouterFeedbackTrainingDeltaDropsOversizedRole(t *testing.T) {
	messages := []router.ConversationMessage{
		{Role: strings.Repeat("u", maxRouterFeedbackToolFieldBytes+1), Text: "untrusted role"},
		{Role: "assistant", Text: "valid message"},
	}

	bounded, truncated := boundRouterFeedbackTrainingDelta(messages)
	if !truncated {
		t.Fatal("expected oversized role to be dropped")
	}
	if len(bounded) != 1 || bounded[0].Role != "assistant" {
		t.Fatalf("retained messages %#v, want only the valid assistant message", bounded)
	}
}
