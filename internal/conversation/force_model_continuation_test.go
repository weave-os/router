package conversation_test

import (
	"context"
	"testing"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/translate"
)

// A typed force-model command carrying a next-line prompt continues the turn on
// the pinned model; a bare one still ends it with the synthetic acknowledgment.
func TestForceModelContinuesTurnOnNextLinePrompt(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  translate.ForceModelResult
		want bool
	}{
		{name: "bare typed command ends the turn", cmd: translate.ForceModelResult{Model: "gpt-5"}},
		{name: "next-line prompt continues the turn", cmd: translate.ForceModelResult{Model: "gpt-5", HasPrompt: true}, want: true},
		{name: "tool result continues the turn", cmd: translate.ForceModelResult{Model: "gpt-5", FromToolResult: true}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := conversation.AgentForceModelContinuesTurn(context.Background(), tc.cmd); got != tc.want {
				t.Fatalf("AgentForceModelContinuesTurn(%+v) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

// The Codex fm skill prints its directive from exec output and expects the
// router to answer that turn. A next-line prompt in that output is still a
// skill artifact, so the turn must stay short-circuited.
func TestAgentForceModelCodexSkillKeepsShortCircuit(t *testing.T) {
	ctx := conversation.WithCodexSkillTurn(context.Background(), translate.CodexSkillTurnForceModel)
	for _, tc := range []struct {
		name string
		cmd  translate.ForceModelResult
		want bool
	}{
		{name: "skill directive ends the turn", cmd: translate.ForceModelResult{Model: "gpt-5", FromToolResult: true}},
		{name: "skill directive with stray text still ends the turn", cmd: translate.ForceModelResult{Model: "gpt-5", FromToolResult: true, HasPrompt: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := conversation.AgentForceModelContinuesTurn(ctx, tc.cmd); got != tc.want {
				t.Fatalf("AgentForceModelContinuesTurn(%+v) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}
