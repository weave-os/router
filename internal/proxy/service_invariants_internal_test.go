package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"weave-os/router/internal/router/handover"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/respobserve"

	"github.com/google/uuid"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/telemetry/turnrecord"
)

func TestPinNeverExpires_OutlivesAnyIdleGapWithinPostgresRange(t *testing.T) {
	if !routingpolicy.PinNeverExpires.After(time.Now().AddDate(1000, 0, 0)) {
		t.Fatalf("routingpolicy.PinNeverExpires = %v, want at least 1000 years out", routingpolicy.PinNeverExpires)
	}
	if routingpolicy.PinNeverExpires.Year() > 9999 {
		t.Fatalf("routingpolicy.PinNeverExpires = %v, want a four-digit year inside the Postgres timestamp range", routingpolicy.PinNeverExpires)
	}
}

type cancellationCheckingBillingRepo struct {
	*auxBillingRepo
	ctxErrs []error
}

func (r *cancellationCheckingBillingRepo) DebitInference(ctx context.Context, p billing.DebitParams) (int64, error) {
	r.ctxErrs = append(r.ctxErrs, ctx.Err())
	return r.auxBillingRepo.DebitInference(ctx, p)
}

func TestFireBilling_DebitsAfterClientCancellation(t *testing.T) {
	repo := &cancellationCheckingBillingRepo{auxBillingRepo: &auxBillingRepo{}}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(repo)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s.fireBilling(ctx, billing.DebitInferenceParams{
		OrganizationID:  auxTestOrgID,
		RouterRequestID: auxTestRequestID,
		Model:           auxTestModel,
		Provider:        "anthropic",
		InputTokens:     4000,
		OutputTokens:    700,
	})

	if len(repo.ctxErrs) != 1 {
		t.Fatalf("debits = %d, want 1", len(repo.ctxErrs))
	}
	if repo.ctxErrs[0] != nil {
		t.Fatalf("debit ran on a canceled context: %v", repo.ctxErrs[0])
	}
}

type flakyBillingRepo struct {
	*auxBillingRepo
	remainingFailures int
	debitCalls        int
	failureErr        error
}

func (r *flakyBillingRepo) DebitInference(ctx context.Context, p billing.DebitParams) (int64, error) {
	r.debitCalls++
	if r.remainingFailures > 0 {
		r.remainingFailures--
		if r.failureErr != nil {
			return 0, r.failureErr
		}
		return 0, errors.New("transient database error")
	}
	return r.auxBillingRepo.DebitInference(ctx, p)
}

func TestFireBilling_RetriesTransientDebitFailure(t *testing.T) {
	repo := &flakyBillingRepo{auxBillingRepo: &auxBillingRepo{}, remainingFailures: 1}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(repo)}

	result := s.fireBilling(context.Background(), billing.DebitInferenceParams{
		OrganizationID:  auxTestOrgID,
		RouterRequestID: auxTestRequestID,
		Model:           auxTestModel,
		Provider:        "anthropic",
		InputTokens:     4000,
		OutputTokens:    700,
	})

	if repo.debitCalls != 2 {
		t.Fatalf("debit attempts = %d, want 2 (one transient failure then a retry)", repo.debitCalls)
	}
	debits := repo.snapshot()
	if len(debits) != 1 {
		t.Fatalf("recorded debits = %d, want 1", len(debits))
	}
	if !result.attempted || !result.billed {
		t.Fatalf("result = %+v, want an attempted, billed debit", result)
	}
}

func TestFireBilling_MarksExhaustedTransientDebitUnbilled(t *testing.T) {
	repo := &flakyBillingRepo{auxBillingRepo: &auxBillingRepo{}, remainingFailures: billingDebitAttempts}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(repo)}

	result := s.fireBilling(context.Background(), billing.DebitInferenceParams{
		OrganizationID:  auxTestOrgID,
		RouterRequestID: auxTestRequestID,
		Model:           auxTestModel,
		Provider:        "anthropic",
		InputTokens:     4000,
		OutputTokens:    700,
	})

	if repo.debitCalls != billingDebitAttempts {
		t.Fatalf("debit attempts = %d, want %d", repo.debitCalls, billingDebitAttempts)
	}
	if !result.attempted || result.billed {
		t.Fatalf("result = %+v, want an attempted, unbilled debit", result)
	}
}

func TestFireBilling_KeysRetriesToTheBilledTurn(t *testing.T) {
	repo := &auxBillingRepo{}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(repo)}

	result := s.fireBilling(context.Background(), billing.DebitInferenceParams{
		OrganizationID:  auxTestOrgID,
		RouterRequestID: auxTestRequestID,
		Model:           auxTestModel,
		Provider:        "anthropic",
		InputTokens:     4000,
		OutputTokens:    700,
	})

	if !result.attempted || !result.billed {
		t.Fatalf("result = %+v, want an attempted, billed debit", result)
	}
	debits := repo.snapshot()
	if len(debits) != 1 {
		t.Fatalf("recorded debits = %d, want 1", len(debits))
	}
	if debits[0].IdempotencyKey != auxTestRequestID {
		t.Fatalf("idempotency key = %q, want the billed turn's request id %q", debits[0].IdempotencyKey, auxTestRequestID)
	}
}

func TestFireBilling_DoesNotRetryWithoutATurnIdentity(t *testing.T) {
	repo := &flakyBillingRepo{auxBillingRepo: &auxBillingRepo{}, remainingFailures: 1}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(repo)}

	result := s.fireBilling(context.Background(), billing.DebitInferenceParams{
		OrganizationID: auxTestOrgID,
		Model:          auxTestModel,
		Provider:       "anthropic",
		InputTokens:    4000,
		OutputTokens:   700,
	})

	if repo.debitCalls != 1 {
		t.Fatalf("debit attempts = %d, want 1 (no idempotency key means no safe retry)", repo.debitCalls)
	}
	if !result.attempted || result.billed {
		t.Fatalf("result = %+v, want an attempted, unbilled debit", result)
	}
}

type failingPrepaidBook struct {
	calls int
}

func (b *failingPrepaidBook) Balance(context.Context, billing.Owner) (int64, error) { return 0, nil }

func (b *failingPrepaidBook) Debit(context.Context, billing.PrepaidDebit) (int64, error) {
	b.calls++
	return 0, fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, errors.New("transient database error"))
}

func TestFireBilling_DoesNotRetryInternalTestBudgetDebits(t *testing.T) {
	book := &failingPrepaidBook{}
	s := &Service{
		engine:          dispatch.NewEngine(nil),
		strategyServing: hmmPorts(),
		billing:         billing.NewService(&auxBillingRepo{}).WithInternalTestPrepaid(book),
	}
	ctx := requestcontext.WithInternalTestIdentity(context.Background(), requestcontext.InternalTestIdentity{SubjectID: "subject", SessionID: "session"})

	result := s.fireBilling(ctx, billing.DebitInferenceParams{
		OrganizationID:  auxTestOrgID,
		RouterRequestID: auxTestRequestID,
		Model:           auxTestModel,
		Provider:        "anthropic",
		InputTokens:     4000,
		OutputTokens:    700,
	})

	if book.calls != 1 {
		t.Fatalf("internal-test debit attempts = %d, want 1 (the test book does not honour the key)", book.calls)
	}
	if !result.attempted || result.billed {
		t.Fatalf("result = %+v, want an attempted, unbilled debit", result)
	}
}

func TestFireBilling_ReportsAllowanceSettledFailure(t *testing.T) {
	failure := fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrAllowanceSettledBeforeDebit)
	repo := &flakyBillingRepo{auxBillingRepo: &auxBillingRepo{}, remainingFailures: 1, failureErr: failure}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(repo)}

	result := s.fireBilling(context.Background(), billing.DebitInferenceParams{
		OrganizationID:  auxTestOrgID,
		RouterRequestID: auxTestRequestID,
		Model:           auxTestModel,
		Provider:        "anthropic",
		InputTokens:     4000,
		OutputTokens:    700,
	})

	if repo.debitCalls != 1 {
		t.Fatalf("debit attempts = %d, want 1 (allowance-settled failures are not retried)", repo.debitCalls)
	}
	if !result.attempted || result.billed || !result.allowanceSettled {
		t.Fatalf("result = %+v, want an attempted, allowance-settled failure", result)
	}
}

func TestApplyBillingAccountingOutcome_MarksAllowanceSettled(t *testing.T) {
	tel := turnrecord.InsertTelemetryParams{}
	applyBillingAccountingOutcome(&tel, billingDebitResult{attempted: true, allowanceSettled: true})

	if tel.AccountingOutcome != inference.AccountingOutcomeAllowanceSettled {
		t.Fatalf("accounting outcome = %q, want %q", tel.AccountingOutcome, inference.AccountingOutcomeAllowanceSettled)
	}
}

func TestApplyBillingAccountingOutcome_MarksUnbilled(t *testing.T) {
	tel := turnrecord.InsertTelemetryParams{}
	applyBillingAccountingOutcome(&tel, billingDebitResult{attempted: true})

	if tel.AccountingOutcome != inference.AccountingOutcomeUnbilled {
		t.Fatalf("accounting outcome = %q, want %q", tel.AccountingOutcome, inference.AccountingOutcomeUnbilled)
	}
	if tel.Inference != nil {
		t.Fatal("accounting outcome must not manufacture an operation summary")
	}
}

func TestApplyBillingAccountingOutcome_MarksBilledTurnsUnmarked(t *testing.T) {
	tel := turnrecord.InsertTelemetryParams{}
	applyBillingAccountingOutcome(&tel, billingDebitResult{attempted: true, billed: true})

	if tel.AccountingOutcome != "" {
		t.Fatalf("accounting outcome = %q, want no marker on a billed turn", tel.AccountingOutcome)
	}
}

func TestBillingDebitRetryable(t *testing.T) {
	transient := fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, errors.New("connection refused"))
	if !billingDebitRetryable(transient) {
		t.Fatal("a transient prepaid debit failure must be retried")
	}
	for _, permanent := range []error{
		fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrBalanceRowMissing),
		fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrInvalidOwner),
		fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrOwnerKindUnsupported),
		fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrAllowanceSettledBeforeDebit),
		fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrAllowanceHoldStands),
		errors.New("subscriber allowance settlement failed"),
	} {
		if billingDebitRetryable(permanent) {
			t.Fatalf("%v must not be retried", permanent)
		}
	}
}

type cancellationCheckingPinStore struct {
	*repinFakeStore
	ctxErrs []error
}

func (f *cancellationCheckingPinStore) Upsert(ctx context.Context, p sessionpin.Pin) error {
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	return f.repinFakeStore.Upsert(ctx, p)
}

func TestMaybeRepinOnRefusal_WritesAfterRequestCancellation(t *testing.T) {
	store := &cancellationCheckingPinStore{repinFakeStore: &repinFakeStore{}}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), pinStore: store, rescueConfig: dispatch.RescueConfig{CyberRefusalRepin: true, CyberRefusalFallbackModel: "claude-sonnet-5"}}
	ctx, cancel := context.WithCancel(repinCtx())
	cancel()

	s.maybeRepinOnRefusal(ctx, router.StrategyFromContext(ctx), &respobserve.RefusalObserver{Refused: true}, [sessionpin.SessionKeyLen]byte{7, 8, 9}, "main_loop",
		router.Decision{Provider: "anthropic", Model: "claude-opus-4-8"})

	if len(store.ctxErrs) != 1 {
		t.Fatalf("upserts = %d, want 1", len(store.ctxErrs))
	}
	if store.ctxErrs[0] != nil {
		t.Fatalf("re-pin ran on a canceled context: %v", store.ctxErrs[0])
	}
}

func TestIsDegenerateResponse_ExcludesDemotedStopReason(t *testing.T) {
	if !isDegenerateResponse(0, 0, "end_turn", false) {
		t.Fatal("short natural end_turn with no tools should be degenerate")
	}
	if isDegenerateResponse(0, 0, "end_turn", true) {
		t.Fatal("a cross-format demoted stop reason must not count as degenerate")
	}
	if isDegenerateResponse(0, 1, "end_turn", false) {
		t.Fatal("a tool-only turn must not count as degenerate")
	}
}

type cancellationCheckingRecoveryStore struct {
	recoveryLeaseStore
	ctxErrs []error
}

func (s *cancellationCheckingRecoveryStore) ClearDemotionCooldown(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role, model string, observedUntil time.Time) error {
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	return s.recoveryLeaseStore.ClearDemotionCooldown(ctx, key, role, model, observedUntil)
}

func TestClearRecoveredCooldown_LandsAfterRequestCancellation(t *testing.T) {
	store := &cancellationCheckingRecoveryStore{}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), pinStore: store}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	observedUntil := time.Now().Add(-time.Second)

	clearRecoveredCooldown(ctx, s, routingpolicy.TurnRoute{
		SessionKey:     [sessionpin.SessionKeyLen]byte{1},
		CooldownProbes: map[string]time.Time{"recovered-model": observedUntil},
	}, "recovered-model", nil)

	if len(store.ctxErrs) == 0 {
		t.Fatal("recovered cooldown was not cleared")
	}
	for _, err := range store.ctxErrs {
		if err != nil {
			t.Fatalf("cooldown clear ran on a canceled context: %v", err)
		}
	}
}

func TestCacheCreation1hPtr_NullWithoutCacheCreation(t *testing.T) {
	if got := cacheCreation1hPtr(0, 0); got != nil {
		t.Fatalf("cacheCreation1hPtr(0, 0) = %v, want nil", *got)
	}
	got := cacheCreation1hPtr(100, 0)
	if got == nil || *got != 0 {
		t.Fatalf("cacheCreation1hPtr(100, 0) = %v, want a measured zero", got)
	}
}

func TestEmitBilling_HandoverSummaryDebitedOnceAlongsideTurn(t *testing.T) {
	cases := []struct {
		name     string
		handover handover.Outcome
		want     []string
	}{
		{"no handover", handover.Outcome{}, []string{auxTestRequestID}},
		{"summary served", handover.Outcome{Invoked: true, SummaryUsage: auxTestUsage()}, []string{auxTestRequestID, auxTestRequestID + auxSuffixHandoverSummary}},
		{"fell back to full history", handover.Outcome{Invoked: true, FallbackToFullHistory: true, SummaryUsage: auxTestUsage()}, []string{auxTestRequestID}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, repo, _ := auxTestService(t)
			s.emitBilling(auxTestContext(uuid.New()), auxTestRequestID, auxTestOrgID, auxTestModel,
				router.Decision{Provider: "anthropic", Model: auxTestModel}, catalog.Pricing{}, routingpolicy.TurnRoute{Handover: c.handover},
				4000, 700, 0, 0, catalog.UsageModifiers{})
			var got []string
			for _, d := range repo.snapshot() {
				got = append(got, d.RouterRequestID)
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("debited request ids = %v, want %v", got, c.want)
			}
		})
	}
}

func TestUsageBypassEngaged_UnsetThresholdDefaultsToNinetyFivePercent(t *testing.T) {
	const token = "sk-ant-oat01-test-subscription-token"
	for _, c := range []struct {
		used float64
		want bool
	}{{0.90, true}, {0.96, false}} {
		obs := usage.NewObserver([]byte("salt"), 10*time.Minute, time.Now)
		obs.Record(obs.Key([]byte(token)), usage.Snapshot{Primary: usage.Window{UsedPercent: c.used, WindowMinutes: 300}})
		svc := &Service{strategyServing: hmmPorts(), engine: dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &bypassFakeProvider{}, providers.ProviderOpenAI: &bypassFakeProvider{}})), credentials: credentials.Brokerage{UsageObserver: obs}}
		ctx := context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, token)
		ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true})
		_, ok := svc.usageBypassEngaged(ctx, http.Header{}, router.Request{
			RequestedModel:   "claude-sonnet-4-6",
			EnabledProviders: map[string]struct{}{providers.ProviderAnthropic: {}},
		})
		if ok != c.want {
			t.Fatalf("used %.2f with no threshold chosen: engaged = %v, want %v", c.used, ok, c.want)
		}
	}
}
