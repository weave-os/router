package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoticePreludeDoesNotCommitProviderAttempt(t *testing.T) {
	for _, format := range []translate.Format{translate.FormatAnthropic, translate.FormatOpenAI, translate.FormatOpenAIResponses, translate.FormatGemini} {
		t.Run(fmt.Sprint(format), func(t *testing.T) {
			rec := httptest.NewRecorder()
			buffer := newPreludeBuffer(rec)
			caps := translate.NoticeCapabilities{Format: format, Presentation: translate.NoticeText, Streaming: true, Eager: true}
			delivery := translate.NewNoticeDelivery(context.Background(), translate.NewProtocolNoticeSink(buffer, caps), caps)
			notice := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → model\n\n", "model", "attempt-one")
			_, err := delivery.Deliver(notice)
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), "Weave Router")
			assert.True(t, buffer.PreludeSent())
			assert.False(t, buffer.Committed())
			buffer.Seal()
			_, err = delivery.Write([]byte(": abandoned partial"))
			require.NoError(t, err)
			assert.False(t, buffer.Committed())
			buffer.Discard()
			delivery.ResetAttempt(true)
			outcome, err := delivery.Deliver(notice)
			require.NoError(t, err)
			assert.Equal(t, translate.NoticeDuplicate, outcome)
			assert.NotContains(t, rec.Body.String(), "abandoned")
			assert.False(t, buffer.Committed())
			buffer.Seal()
			_, err = delivery.Write([]byte(": real provider record\n\n"))
			require.NoError(t, err)
			assert.True(t, buffer.Committed())
			assert.Contains(t, rec.Body.String(), "real provider record")
		})
	}
}

func TestAddRoutingFundingSource(t *testing.T) {
	tests := []struct {
		name      string
		ctx       context.Context
		provider  string
		model     string
		want      string
		absent    bool
		oldSource string
	}{
		{
			name: "Claude subscription",
			ctx: requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{
				Source: requestcontext.SourceSubscription,
			}),
			provider: providers.ProviderAnthropic,
			model:    "claude-opus-5",
			want:     "funded by Claude subscription",
		},
		{
			name: "Codex subscription",
			ctx: requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{
				Source: requestcontext.SourceCodexSubscription,
			}),
			provider: providers.ProviderOpenAI,
			model:    "gpt-6.1-sol",
			want:     "funded by Codex subscription",
		},
		{
			name:     "Weave credits",
			ctx:      billing.WithOrganizationPrepaid(context.Background()),
			provider: providers.ProviderOpenAI,
			model:    "gpt-6-luna",
			want:     "funded by Weave credits",
		},
		{
			name: "managed Claude subscription",
			ctx: context.WithValue(credentials.WithManagedSubscriptionUsage(context.Background()), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{
				auth.SubscriptionProviderClaude: {},
			}),
			provider: providers.ProviderAnthropic,
			model:    "claude-opus-5",
			absent:   true,
		},
		{
			name: "managed Codex subscription withholds its label over BYOK",
			ctx: context.WithValue(requestcontext.WithCredentials(credentials.WithManagedSubscriptionUsage(context.Background()), &requestcontext.Credentials{
				Source: requestcontext.SourceBYOK,
			}), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{
				auth.SubscriptionProviderCodex: {},
			}),
			provider: providers.ProviderOpenAI,
			model:    "gpt-6.1-sol",
			absent:   true,
		},
		{
			name: "customer API key",
			ctx: requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{
				Source: requestcontext.SourceBYOK,
			}),
			provider: providers.ProviderAnthropic,
			model:    "claude-opus-5",
			want:     "funded by your provider API key",
		},
		{
			name:     "organization prepaid credits",
			ctx:      billing.WithOrganizationPrepaid(context.Background()),
			provider: providers.ProviderOpenAI,
			model:    "gpt-6-luna",
			want:     "funded by Weave credits",
		},
		{
			name:     "unknown source shows no funding",
			ctx:      context.Background(),
			provider: providers.ProviderOpenAI,
			model:    "gpt-6-luna",
			absent:   true,
		},
		{
			name:      "unknown source drops a stale funding label",
			ctx:       context.Background(),
			provider:  providers.ProviderOpenAI,
			model:     "gpt-6-luna",
			absent:    true,
			oldSource: "Claude subscription",
		},
		{
			name:      "paid retry replaces subscription source",
			ctx:       billing.WithOrganizationPrepaid(context.Background()),
			provider:  providers.ProviderOpenAI,
			model:     "gpt-6-luna",
			want:      "funded by Weave credits",
			oldSource: "Claude subscription",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			text := "✦ **Weave Router** → gpt-6-luna · best pick for this turn"
			if test.oldSource != "" {
				text += " · funded by " + test.oldSource
			}
			text += "\n\n"
			notice := translate.NewRouterNotice(translate.NoticeModelSelection, text, "gpt-6-luna", "")
			got := addRoutingFundingSource(test.ctx, seatAdmission{now: time.Now()}, test.provider, test.model, notice)
			if test.absent {
				assert.Equal(t, "✦ **Weave Router** → gpt-6-luna · best pick for this turn\n\n", got.Text)
				return
			}
			assert.Contains(t, got.Text, test.want)
			if test.oldSource != "" {
				assert.NotContains(t, got.Text, "funded by "+test.oldSource)
			}
		})
	}
}

func TestRoutingFundingSourceSkipsSpentManagedSeats(t *testing.T) {
	resetAt := time.Now().Add(48 * time.Hour)
	ctx := credentials.WithManagedSubscriptionCandidates(billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(context.Background())), []*auth.SubscriptionAccount{
		{ID: "synthetic-spent-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &resetAt},
		{ID: "synthetic-reconnect-codex", Provider: auth.SubscriptionProviderCodex, State: auth.SubscriptionAccountStateReconnectRequired},
	})
	notice := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → gpt-6-luna · model selected for this turn\n\n", "gpt-6-luna", "")

	got := addRoutingFundingSource(ctx, seatAdmission{now: time.Now()}, providers.ProviderOpenAI, "gpt-6-luna", notice)

	assert.Contains(t, got.Text, "funded by Weave credits")
	assert.NotContains(t, got.Text, "Codex subscription")
}

func TestRoutingFundingSourceSkipsObservedSpentManagedSeats(t *testing.T) {
	observer := usage.NewObserver([]byte("synthetic-salt"), time.Hour, time.Now)
	observer.Record(observer.Key([]byte("subscription-account:synthetic-active-codex")), usage.Snapshot{Primary: usage.Window{UsedPercent: 1.0, WindowMinutes: 300}})
	ctx := credentials.WithManagedSubscriptionCandidates(billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(context.Background())), []*auth.SubscriptionAccount{
		{ID: "synthetic-active-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	notice := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → gpt-6-luna · model selected for this turn\n\n", "gpt-6-luna", "")

	spent := addRoutingFundingSource(ctx, seatAdmission{now: time.Now(), observer: observer}, providers.ProviderOpenAI, "gpt-6-luna", notice)
	credited := addRoutingFundingSource(ctx, seatAdmission{now: time.Now(), observer: observer, codexExtraCredits: true}, providers.ProviderOpenAI, "gpt-6-luna", notice)

	assert.Contains(t, spent.Text, "funded by Weave credits")
	assert.NotContains(t, credited.Text, "funded by", "extra credits keep an observed-spent seat fundable, so its label waits for the lease")
}

func TestAttemptNoticeLabelsServingCredential(t *testing.T) {
	seatCandidates := credentials.WithManagedSubscriptionCandidates(billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(context.Background())), []*auth.SubscriptionAccount{
		{ID: "synthetic-active-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	notice := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → gpt-6-luna · best pick for this turn\n\n", "gpt-6-luna", "")

	planned := addRoutingFundingSource(seatCandidates, seatAdmission{now: time.Now()}, providers.ProviderOpenAI, "gpt-6-luna", notice)
	leased := attemptNotice(requestcontext.WithCredentials(seatCandidates, &requestcontext.Credentials{OAuth: true, Source: requestcontext.SourceCodexSubscription}), http.Header{}, planned)
	paid := attemptNotice(seatCandidates, http.Header{}, planned)

	assert.NotContains(t, planned.Text, "funded by", "a seat that may fund the turn is not claimed before it is leased")
	assert.Contains(t, leased.Text, "funded by Codex subscription")
	assert.Contains(t, paid.Text, "funded by Weave credits", "a paid attempt is not labeled with the seat it fell back from")

	rec := httptest.NewRecorder()
	stream := &requestNoticeStream{now: time.Now}
	sink, err := stream.prepare(context.Background(), rec, nil, translate.FormatOpenAI, true, leased)
	require.NoError(t, err)
	_, err = stream.prepare(context.Background(), rec, nil, translate.FormatOpenAI, true, paid)
	require.NoError(t, err)
	_, err = sink.Write([]byte(syntheticOpenAIContentChunk))
	require.NoError(t, err)
	assert.Contains(t, rec.Body.String(), "funded by Weave credits", "a same-attempt paid retry still corrects the seat label")
}

const syntheticOpenAIContentChunk = "data: {\"id\":\"chatcmpl-synthetic\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-6-luna\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"synthetic answer\"}}]}\n\n"

func TestWithheldSelectionClearsFailedAlternativeNotice(t *testing.T) {
	rec := httptest.NewRecorder()
	stream := &requestNoticeStream{now: time.Now}
	planned := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → gpt-6-luna · best pick for this turn\n\n", "gpt-6-luna", "")
	shown := setFundingSource(planned, "Codex subscription")
	alternative := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → gpt-6-terra · switched after gpt-6-luna failed\n\n", "gpt-6-terra", "")
	_, err := stream.prepare(context.Background(), rec, nil, translate.FormatOpenAI, true, shown)
	require.NoError(t, err)
	_, err = stream.prepare(context.Background(), rec, nil, translate.FormatOpenAI, true, alternative)
	require.NoError(t, err)

	original := translate.NewRouterNotice(translate.NoticeModelSelection, planned.Text, "gpt-6-luna", "")
	sink, err := stream.prepare(context.Background(), rec, nil, translate.FormatOpenAI, true, stream.withheldSelection(original, nil))
	require.NoError(t, err)
	_, err = sink.Write([]byte(syntheticOpenAIContentChunk))
	require.NoError(t, err)

	assert.Contains(t, rec.Body.String(), "synthetic answer")
	assert.NotContains(t, rec.Body.String(), "gpt-6-terra", "the failed alternative is not announced over the original model's answer")
	assert.Equal(t, 1, strings.Count(rec.Body.String(), "gpt-6-luna · best pick"), "the pending selection does not repeat the one already shown")
}

func TestAddRoutingFundingSourceSkipsSpentManagedPool(t *testing.T) {
	now := time.Now()
	spentSeatReset := now.Add(time.Hour)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{{
		ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true,
		State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &spentSeatReset,
	}})
	notice := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → claude-opus-5 · best pick for this turn\n\n", "claude-opus-5", "")
	got := addRoutingFundingSource(ctx, seatAdmission{now: now}, providers.ProviderAnthropic, "claude-opus-5", notice)
	assert.NotContains(t, got.Text, "funded by Claude subscription")
}

func TestShownRoutingMarkerWaitsForBufferedPrelude(t *testing.T) {
	rec := httptest.NewRecorder()
	prelude := newPreludeBuffer(rec)
	stream := &requestNoticeStream{now: time.Now}
	notice := setFundingSource(translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → claude-opus · best pick for this turn\n\n", "claude-opus", ""), "Claude subscription")
	sink, err := stream.prepare(context.Background(), prelude, prelude, translate.FormatAnthropic, true, notice)
	require.NoError(t, err)
	_, err = sink.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"synthetic answer\"}}\n\n"))
	require.NoError(t, err)
	assert.Equal(t, "planned", shownRoutingMarker("planned", stream), "a marker still in an uncommitted prelude was not shown")

	require.NoError(t, prelude.CommitPrelude())
	assert.Equal(t, notice.Text, shownRoutingMarker("planned", stream))
}

func TestRoutingFundingSourceWaitsOnlyForKnownEnterpriseSeat(t *testing.T) {
	now := time.Now()
	spentSeatReset := now.Add(time.Hour)
	ctx := credentials.WithManagedSubscriptionCandidates(billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(context.Background())), []*auth.SubscriptionAccount{{
		ID: "synthetic-spent-claude", Provider: auth.SubscriptionProviderClaude, Enabled: true,
		State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &spentSeatReset,
	}})
	notice := translate.NewRouterNotice(translate.NoticeModelSelection, "✦ **Weave Router** → claude-opus-5 · best pick for this turn\n\n", "claude-opus-5", "")
	label := func(plan providers.SubscriptionPlan, seatModels *credentials.SubscriptionModelAccess) string {
		plans := subscriptions.NewPlanResolver(subscriptionPlanReaderFunc(func(context.Context, []byte) (providers.SubscriptionPlan, error) {
			return plan, nil
		}), func() time.Time { return now })
		plans.ResolveSeat(ctx, "synthetic-spent-claude", []byte("synthetic-token"))
		return addRoutingFundingSource(ctx, seatAdmission{now: now, claudePlans: plans, seatModels: seatModels}, providers.ProviderAnthropic, "claude-opus-5", notice).Text
	}
	deniedModel := &credentials.SubscriptionModelAccess{}
	deniedModel.DenyManaged("account:synthetic-spent-claude", "synthetic-spent-claude", providers.ProviderAnthropic, "claude-opus-5", now.Add(time.Minute))

	assert.NotContains(t, label(providers.SubscriptionPlanEnterprise, nil), "funded by", "a spent Enterprise seat may still serve overage, so the label waits for the lease")
	assert.Contains(t, label(providers.SubscriptionPlanEnterprise, deniedModel), "funded by Weave credits", "an Enterprise seat denied this model cannot serve it")
	assert.Contains(t, label(providers.SubscriptionPlanMax, nil), "funded by Weave credits")
	assert.Contains(t, label(providers.SubscriptionPlanUnknown, nil), "funded by Weave credits")
}
