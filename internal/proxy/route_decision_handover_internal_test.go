package proxy

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestTurnServingHandover_DecisionOnlyNeverSummarizes(t *testing.T) {
	summarizer := &authoritativeHandoverSummarizer{}
	svc := NewService(nil, dispatch.NewClients(map[string]providers.Client{}), nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil).WithSummarizer(summarizer)
	env, err := translate.ParseAnthropic([]byte(`{"model":"weave-auto","messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)

	outcome, _, rewritten := turnServing{s: svc, env: env}.Handover(context.Background(), router.Request{DecisionOnly: true}, "claude-opus-5-5", "claude-sonnet-5-5")

	assert.Zero(t, summarizer.calls)
	assert.False(t, rewritten)
	assert.False(t, outcome.Invoked)
}
