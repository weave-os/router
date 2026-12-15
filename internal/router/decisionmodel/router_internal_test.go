package decisionmodel

import (
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router"
)

func TestStaleStoreKeepsEscalationAndTask(t *testing.T) {
	decisionRouter := New(nil)
	decisionRouter.store("session", sessionState{taskComplexity: ChoiceLow, escalated: true})
	decisionRouter.store("session", sessionState{taskComplexity: ChoiceHigh})
	require.Equal(t, sessionState{taskComplexity: ChoiceLow, escalated: true}, decisionRouter.load("session"))
}

func TestResolveEmptyAllowlistReturnsAllowlistEmptiesPool(t *testing.T) {
	req := router.Request{
		Candidates: router.Candidates{
			AllowedModels: map[string]struct{}{},
		},
	}
	_, err := resolve(req, ClaudeCodeLineup.Top, ClaudeCodeLineup)
	require.ErrorIs(t, err, router.ErrAllowlistEmptiesPool)
	require.NotErrorIs(t, err, ErrUnavailable)
}
