package billing

import (
	"testing"
	"time"

	"weave-os/router/internal/usage"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestServiceTokenFormats(t *testing.T) {
	for _, test := range []struct {
		name   string
		usage  usage.Facts
		format string
	}{
		{"fresh", usage.ParseAnthropic(gjson.Parse(`{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":90,"output_tokens":15}`)), "fresh_input_v1"},
		{"inclusive", usage.ParseOpenAI(gjson.Parse(`{"prompt_tokens":105,"prompt_tokens_details":{"cached_tokens":90,"cache_write_tokens":5},"completion_tokens":15,"completion_tokens_details":{"reasoning_tokens":4}}`)), "fresh_input_v1"},
		{"separate reasoning", usage.ParseGemini(gjson.Parse(`{"promptTokenCount":100,"cachedContentTokenCount":90,"candidatesTokenCount":11,"thoughtsTokenCount":4}`)), "fresh_input_v1"},
		{"missing output", usage.ParseOpenAI(gjson.Parse(`{"input_tokens":100}`)), "unknown"},
		{"conflicting cache", usage.ParseOpenAI(gjson.Parse(`{"input_tokens":1,"input_tokens_details":{"cached_tokens":3},"output_tokens":1}`)), "unknown"},
		{"missing basis", usage.Facts{Present: true, Input: usage.Reported(10), Output: usage.Reported(15)}, "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var facts ServiceFacts
			facts.recordUsage(test.usage)
			require.Equal(t, test.format, facts.TokenFormat)
			if test.format == "fresh_input_v1" {
				require.Equal(t, 10, facts.InputTokens)
				require.Equal(t, 90, facts.CacheReadTokens)
				require.Equal(t, 15, facts.OutputTokens)
				require.Equal(t, test.usage.CacheWrite.Value, facts.CacheCreationTokens)
			}
		})
	}
}

func TestSharedKeyBundledUsageRequiresExplicitAttribution(t *testing.T) {
	selection := &ServiceSelection{
		Automatic: true, Delivered: true, Provider: "provider", FundingSource: "subscription", Reason: "selected",
		RequestStart: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Usage:        usage.ParseAnthropic(gjson.Parse(`{"input_tokens":10,"output_tokens":5}`)),
	}
	p := DebitInferenceParams{Selection: selection, IdempotencyKey: "turn", APIKeyID: "team", Model: "model", RouterUserID: "synthetic-user", SubscriptionServed: true}
	svc := NewService(nil).WithRouterServiceCapture(true)
	unresolved := svc.serviceSettlement(t.Context(), p, 0, 0, false)
	require.Equal(t, "identity_unverified", unresolved.Facts.ExclusionReason)
	p.RequestedModel = "alias\x00name"
	selection.SharedKey = true
	shared := svc.serviceSettlement(t.Context(), p, 0, 0, false)
	require.Empty(t, shared.Facts.ExclusionReason)
	require.True(t, shared.Facts.SharedKey)
	require.Equal(t, "alias�name", shared.Facts.RequestedModel)
	require.Empty(t, shared.Facts.RouterUserID)
	require.Equal(t, "team", shared.Facts.APIKeyID)
	require.Equal(t, "subscription", shared.Facts.FundingSource)
	require.Equal(t, "funding_unverified", svc.serviceSettlement(t.Context(), p, -10, 0, false).Facts.ExclusionReason)
}
