package proxy

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/handover"
	"weave-os/router/internal/router/llmescalation"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// auxTelemetryRepo captures the telemetry rows billAuxiliaryInference writes.
// fireTelemetry is async, so writes are mutex-guarded and read via waitForRows.
type auxTelemetryRepo struct {
	mu   sync.Mutex
	rows []turnrecord.InsertTelemetryParams
}

func (r *auxTelemetryRepo) InsertRequestTelemetry(_ context.Context, p turnrecord.InsertTelemetryParams) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, p)
	return nil
}

func (r *auxTelemetryRepo) snapshot() []turnrecord.InsertTelemetryParams {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]turnrecord.InsertTelemetryParams, len(r.rows))
	copy(out, r.rows)
	return out
}

// waitForRows polls until n rows have landed or the deadline passes, returning
// whatever arrived. Callers assert on the result so a missing row fails with a
// content diff rather than a timeout.
func (r *auxTelemetryRepo) waitForRows(n int) []turnrecord.InsertTelemetryParams {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rows := r.snapshot(); len(rows) >= n {
			return rows
		}
		time.Sleep(5 * time.Millisecond)
	}
	return r.snapshot()
}

func (r *auxTelemetryRepo) GetTelemetrySummary(context.Context, string, time.Time, time.Time) (turnrecord.TelemetrySummary, error) {
	return turnrecord.TelemetrySummary{}, nil
}

func (r *auxTelemetryRepo) GetTelemetryTimeseries(context.Context, string, time.Time, time.Time, string) ([]turnrecord.TelemetryBucket, error) {
	return nil, nil
}

func (r *auxTelemetryRepo) GetTelemetrySummaryAll(context.Context, time.Time, time.Time) (turnrecord.TelemetrySummary, error) {
	return turnrecord.TelemetrySummary{}, nil
}

func (r *auxTelemetryRepo) GetTelemetryTimeseriesAll(context.Context, time.Time, time.Time, string) ([]turnrecord.TelemetryBucket, error) {
	return nil, nil
}

func (r *auxTelemetryRepo) GetTelemetryRows(context.Context, string, time.Time, time.Time, int32) ([]turnrecord.TelemetryRow, error) {
	return nil, nil
}

func (r *auxTelemetryRepo) GetTelemetryRowsAll(context.Context, time.Time, time.Time, int32) ([]turnrecord.TelemetryRow, error) {
	return nil, nil
}

func (r *auxTelemetryRepo) GetTelemetryModelBreakdown(context.Context, string, time.Time, time.Time, string) ([]turnrecord.TelemetryModelBucket, error) {
	return nil, nil
}

func (r *auxTelemetryRepo) GetTelemetryModelBreakdownAll(context.Context, time.Time, time.Time, string) ([]turnrecord.TelemetryModelBucket, error) {
	return nil, nil
}

func (r *auxTelemetryRepo) GetSessionCost(context.Context, string, string) (turnrecord.SessionCost, error) {
	return turnrecord.SessionCost{}, turnrecord.ErrSessionCostNotFound
}

func (r *auxTelemetryRepo) GetTelemetryBySessionSequence(context.Context, uuid.UUID, []byte, string, int) (turnrecord.TelemetryTurnResult, error) {
	return turnrecord.TelemetryTurnResult{}, nil
}

// auxBillingRepo captures debit params so a test can assert the ledger row and
// the telemetry row describe the same call.
type auxBillingRepo struct {
	mu     sync.Mutex
	debits []billing.DebitParams
}

func (r *auxBillingRepo) GetBalance(context.Context, string) (int64, error) { return 0, nil }
func (r *auxBillingRepo) HasActiveOverride(context.Context, string) (bool, error) {
	return false, nil
}

func (r *auxBillingRepo) DebitInference(_ context.Context, p billing.DebitParams) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.debits = append(r.debits, p)
	return 0, nil
}

func (r *auxBillingRepo) snapshot() []billing.DebitParams {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]billing.DebitParams, len(r.debits))
	copy(out, r.debits)
	return out
}

func TestBillAuxiliaryInferenceMarksUnbilledWhenDebitFails(t *testing.T) {
	s, _, telemetryRepo := auxTestService(t)
	s.billing = billing.NewService(&failingAuxBillingRepo{auxBillingRepo: &auxBillingRepo{}})

	s.billAuxiliaryInference(auxTestContext(uuid.New()), auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, auxTestUsage())

	rows := telemetryRepo.waitForRows(1)
	require.Len(t, rows, 1)
	assert.Equal(t, inference.AccountingOutcomeUnbilled, rows[0].AccountingOutcome,
		"an auxiliary debit that never lands must be queryable on its own row")
}

type failingAuxBillingRepo struct {
	*auxBillingRepo
}

func (r *failingAuxBillingRepo) DebitInference(context.Context, billing.DebitParams) (int64, error) {
	return 0, fmt.Errorf("%w: %w", billing.ErrPrepaidDebitFailed, billing.ErrBalanceRowMissing)
}

func (r *auxBillingRepo) GetAPIKeySpend(context.Context, string) (int64, *int64, bool, error) {
	return 0, nil, false, nil
}

func (r *auxBillingRepo) GetUserMonthlySpendAndLimit(context.Context, string, string) (int64, *int64, int64, error) {
	return 0, nil, 0, nil
}

func (r *auxBillingRepo) GetOrgMonthlySpendAndLimit(context.Context, string) (int64, *int64, error) {
	return 0, nil, nil
}

func (r *auxBillingRepo) ReserveOrgMonthlySpend(context.Context, string, int64) (billing.OrgMonthlySpendReservationRow, error) {
	return billing.OrgMonthlySpendReservationRow{HasCap: false}, nil
}

func (r *auxBillingRepo) ReleaseOrgMonthlySpend(context.Context, string, int64, time.Time) error {
	return nil
}

func (r *auxBillingRepo) GetAutopayConfig(context.Context, billing.Owner) (bool, int64, error) {
	return false, 0, nil
}

func (r *auxBillingRepo) BillingTablesExist(context.Context) (bool, error) { return true, nil }

const (
	auxTestSessionID = "1a3f5b7c-9d02-4e68-b1c4-7f0e2a6d9c53"
	auxTestOrgID     = "org_aux_test"
	auxTestRequestID = "req-aux-1"
	// auxTestModel must exist in the router catalog: the point of the
	// telemetry row is real cost, and an unpriced model would make the
	// assertions pass on zeros.
	auxTestModel = policy.HandoverSummaryDefaultModel
)

// auxTestUsage is a summarizer usage with tokens in every bucket, so a
// dropped cache field shows up as a cost mismatch rather than a silent zero.
func auxTestUsage() handover.Usage {
	return handover.Usage{
		InputTokens:   4000,
		OutputTokens:  700,
		CacheCreation: 1200,
		CacheRead:     9000,
		Model:         auxTestModel,
		Provider:      "anthropic",
	}
}

// auxTestService wires a Service with capturing billing + telemetry repos.
func auxTestService(t *testing.T) (*Service, *auxBillingRepo, *auxTelemetryRepo) {
	t.Helper()
	billingRepo := &auxBillingRepo{}
	telemetryRepo := &auxTelemetryRepo{}
	return &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(),
		billing:       billing.NewService(billingRepo).WithByokFeeRate(0.05),
		turnTelemetry: turnTelemetry{repo: telemetryRepo},
	}, billingRepo, telemetryRepo
}

// auxTestContext carries the installation + client identity the router's auth
// middleware would have stashed on a real request.
func auxTestContext(installationID uuid.UUID) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, installationID.String())
	ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, auxTestOrgID)
	return context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{
		SessionID: auxTestSessionID,
		DeviceID:  "device-aux-1",
		ClientApp: "claude_code",
	})
}

// TestBillAuxiliaryInferenceTagsSessionAndCost is the contract the public
// session-cost endpoint depends on: a billed summarizer call produces a
// telemetry row carrying the SAME client session id as the turn that
// triggered it, with actual cost populated.
func TestBillAuxiliaryInferenceTagsSessionAndCost(t *testing.T) {
	s, _, telemetryRepo := auxTestService(t)
	installationID := uuid.New()
	usage := auxTestUsage()

	s.billAuxiliaryInference(auxTestContext(installationID),
		auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, usage)

	rows := telemetryRepo.waitForRows(1)
	require.Len(t, rows, 1, "a billed auxiliary call must write exactly one telemetry row")
	row := rows[0]

	assert.Equal(t, auxTestSessionID, row.SessionID,
		"the auxiliary row must carry the client session id, else session cost undercounts it")
	assert.Equal(t, SpanTypeAuxiliaryInference, row.SpanType,
		"auxiliary calls must not masquerade as router.upstream served turns")
	assert.Equal(t, installationID.String(), row.InstallationID)
	assert.Equal(t, auxTestRequestID+auxSuffixHandoverSummary, row.RequestID,
		"the suffix must match the ledger's request-id convention so the two rows join")
	assert.Equal(t, auxTestRequestID, row.TraceID,
		"the trace id ties the auxiliary call back to the turn that triggered it")

	pricing, ok := catalog.PrimaryPriceFor(auxTestModel)
	require.True(t, ok, "the test model must be priced in the catalog")
	wantInput := catalog.EffectiveInputCost(usage.InputTokens, usage.CacheCreation, usage.CacheRead, pricing, usage.Provider, catalog.UsageModifiers{})
	wantOutput := catalog.EffectiveOutputCost(usage.InputTokens, usage.OutputTokens, pricing, catalog.UsageModifiers{})
	assert.Greater(t, wantInput+wantOutput, 0.0, "the fixture must produce a non-zero cost")
	assert.InDelta(t, wantInput, row.ActualInputCostUSD, 1e-12)
	assert.InDelta(t, wantOutput, row.ActualOutputCostUSD, 1e-12)
	assert.InDelta(t, wantInput, row.RequestedInputCostUSD, 1e-12,
		"requested mirrors actual: the router added this call, so it earns no savings credit")
	assert.InDelta(t, wantOutput, row.RequestedOutputCostUSD, 1e-12)

	assert.Equal(t, int32(usage.InputTokens), row.InputTokens)
	assert.Equal(t, int32(usage.OutputTokens), row.OutputTokens)
	require.NotNil(t, row.CacheCreationTokens)
	assert.Equal(t, int32(usage.CacheCreation), *row.CacheCreationTokens)
	require.NotNil(t, row.CacheReadTokens)
	assert.Equal(t, int32(usage.CacheRead), *row.CacheReadTokens)
}

func TestEscalationJudgeTelemetryIsPlatformFunded(t *testing.T) {
	service, billingRepo, telemetryRepo := auxTestService(t)
	job := llmescalation.Job{ID: "checkpoint-3", Lifetime: "classifier-session", Model: policy.EscalationJudgeModel, Provider: providers.ProviderFireworks, Version: llmescalation.Version}
	judgment := llmescalation.Judgment{
		Escalate: true,
		Usage:    inference.Usage{Known: true, InputTokens: 1200, OutputTokens: 40},
		CostUSD:  0.0042, CostKnown: true, CostSource: llmescalation.CostSourceProviderReported,
	}
	service.recordEscalationJudgeInference(t.Context(), uuid.NewString(), auxTestRequestID, llmescalation.ModeShadow, job, judgment, llmescalation.FailureNone)
	rows := telemetryRepo.waitForRows(1)
	require.Len(t, rows, 1)
	assert.Equal(t, SpanTypePlatformAuxiliaryInference, rows[0].SpanType)
	assert.Equal(t, job.Lifetime, rows[0].SessionID)
	assert.Equal(t, job.Model, rows[0].DecisionModel)
	assert.Equal(t, "shadow/"+llmescalation.Version, rows[0].ClassifierArtifactID)
	assert.Equal(t, "escalate", rows[0].ClassifierPredictedLabel, "the verdict must outlive swept session state")
	assert.InDelta(t, judgment.CostUSD, rows[0].ActualInputCostUSD+rows[0].ActualOutputCostUSD, 1e-12)
	assert.Empty(t, billingRepo.snapshot(), "platform judge calls must never debit customer credit")
}

func TestEscalationJudgeTelemetryOmitsVerdictOnFailure(t *testing.T) {
	service, _, telemetryRepo := auxTestService(t)
	job := llmescalation.Job{ID: "checkpoint-4", Lifetime: "classifier-session", Model: policy.EscalationJudgeModel, Provider: providers.ProviderFireworks, Version: llmescalation.Version}
	measured := llmescalation.Judgment{Usage: inference.Usage{Known: true, InputTokens: 1200, OutputTokens: 40}}
	service.recordEscalationJudgeInference(t.Context(), uuid.NewString(), auxTestRequestID, llmescalation.ModeShadow, job, measured, llmescalation.FailureInvalid)
	service.recordEscalationJudgeInference(t.Context(), uuid.NewString(), auxTestRequestID, llmescalation.ModeShadow, job, llmescalation.Judgment{}, llmescalation.FailureNone)
	rows := telemetryRepo.waitForRows(2)
	require.Len(t, rows, 2)
	labels := []string{rows[0].ClassifierPredictedLabel, rows[1].ClassifierPredictedLabel}
	assert.ElementsMatch(t, []string{"", "continue"}, labels, "a failed judgment keeps its cost row but records no verdict; a verdict without usage is still recorded")
}

// TestBillAuxiliaryInferenceMatchesLedgerAmount proves the telemetry row's
// actual cost and the credit-ledger notional cost carry the same economic
// meaning, so summing either representation of a session yields the same total.
func TestBillAuxiliaryInferenceMatchesLedgerAmount(t *testing.T) {
	s, billingRepo, telemetryRepo := auxTestService(t)
	usage := auxTestUsage()

	s.billAuxiliaryInference(auxTestContext(uuid.New()),
		auxTestRequestID, auxSuffixPrecompactionSummary, auxTestOrgID, usage)

	rows := telemetryRepo.waitForRows(1)
	require.Len(t, rows, 1)
	debits := billingRepo.snapshot()
	require.Len(t, debits, 1, "fireBilling is synchronous, so the debit must already be recorded")

	telemetryMicros := catalog.USDToMicros(rows[0].ActualInputCostUSD) +
		catalog.USDToMicros(rows[0].ActualOutputCostUSD)
	assert.Equal(t, debits[0].NotionalCostMicros, telemetryMicros,
		"ledger notional cost and telemetry actual cost must describe the same charge")
	assert.Equal(t, auxTestRequestID+auxSuffixPrecompactionSummary, debits[0].RouterRequestID,
		"the ledger and telemetry rows must share a request id")
}

// TestBillAuxiliaryInferenceSkipsNonCalls proves a skipped or failed
// summarizer writes nothing: a zero-token row would inflate a session's
// request_count with a call that never happened.
func TestBillAuxiliaryInferenceSkipsNonCalls(t *testing.T) {
	cases := []struct {
		name  string
		usage handover.Usage
	}{
		{name: "summarizer never ran", usage: handover.Usage{}},
		{name: "no model reported", usage: handover.Usage{InputTokens: 100, OutputTokens: 10}},
		{name: "no tokens consumed", usage: handover.Usage{Model: auxTestModel, Provider: "anthropic"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, billingRepo, telemetryRepo := auxTestService(t)

			s.billAuxiliaryInference(auxTestContext(uuid.New()),
				auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, tc.usage)

			// Give the async telemetry write a chance to land if it were fired.
			time.Sleep(50 * time.Millisecond)
			assert.Empty(t, telemetryRepo.snapshot(), "no upstream call means no telemetry row")
			assert.Empty(t, billingRepo.snapshot(), "no upstream call means no debit")
		})
	}
}

// TestBillAuxiliaryInferenceBillsWithoutInstallation proves an unauthenticated
// / selfhosted path still debits (billing is keyed on external id) but writes
// no telemetry: the telemetry table's installation_id is NOT NULL.
func TestBillAuxiliaryInferenceBillsWithoutInstallation(t *testing.T) {
	s, billingRepo, telemetryRepo := auxTestService(t)

	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{},
		ClientIdentity{SessionID: auxTestSessionID})
	s.billAuxiliaryInference(ctx, auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, auxTestUsage())

	time.Sleep(50 * time.Millisecond)
	assert.Len(t, billingRepo.snapshot(), 1, "the customer is still charged for the call")
	assert.Empty(t, telemetryRepo.snapshot(), "no installation means no row to attribute")
}

// TestBillAuxiliaryInferenceUsesSummarizerProviderForBYOK proves BYOK is keyed
// off the summarizer's own provider, not the turn's resolved credential — the
// summarizer dispatches on its own credential context.
func TestBillAuxiliaryInferenceUsesSummarizerProviderForBYOK(t *testing.T) {
	s, billingRepo, _ := auxTestService(t)

	ctx := auxTestContext(uuid.New())
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: "anthropic", Plaintext: []byte("sk-ant-byok")},
	})
	s.billAuxiliaryInference(ctx, auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, auxTestUsage())

	debits := billingRepo.snapshot()
	require.Len(t, debits, 1)
	assert.Zero(t, debits[0].DeltaUsdMicros,
		"a BYOK-served summary debits no inference cost — the customer paid their own upstream")
	assert.NotZero(t, debits[0].FeeUsdMicros, "Weave still charges its platform fee")
}

func (*auxTelemetryRepo) GetTelemetryDashboardFacts(context.Context, string, time.Time, time.Time, string) ([]turnrecord.TelemetryDashboardFact, error) {
	return nil, nil
}

func (*auxTelemetryRepo) GetTelemetryDashboardActiveUsers(context.Context, string, time.Time, time.Time, string) ([]turnrecord.TelemetryActiveUsers, error) {
	return nil, nil
}

func (*auxTelemetryRepo) GetTelemetryDashboardPeople(context.Context, string) ([]turnrecord.TelemetryPerson, error) {
	return nil, nil
}

func (*auxTelemetryRepo) GetTelemetrySubscriptionPoolSeats(context.Context, string, time.Time, time.Time) ([]turnrecord.TelemetrySubscriptionSeat, error) {
	return nil, nil
}

func (*auxTelemetryRepo) GetTelemetryDashboardDrillDown(context.Context, string, time.Time, time.Time) ([]turnrecord.TelemetryDrillDownRow, error) {
	return nil, nil
}

func (*auxTelemetryRepo) GetTelemetryDashboardIndividualFacts(context.Context, string, time.Time, time.Time, string) ([]turnrecord.TelemetryIndividualFact, error) {
	return nil, nil
}

func TestBillAuxiliaryInferenceNeverDebitsWhenWeaveCreditsDenied(t *testing.T) {
	s, billingRepo, _ := auxTestService(t)

	ctx := billing.WithWeaveCreditsDenied(auxTestContext(uuid.New()))
	s.billAuxiliaryInference(ctx, auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, auxTestUsage())

	debits := billingRepo.snapshot()
	require.Len(t, debits, 1)
	assert.Zero(t, debits[0].DeltaUsdMicros, "an installation without Weave-credit inference is never debited for a summary")
}

func TestBillAuxiliaryInferenceUsesServedProviderPricing(t *testing.T) {
	const model = "qwen/qwen3-coder-next"
	primary, ok := catalog.PrimaryPriceFor(model)
	require.True(t, ok)
	openrouterPrice, ok := catalog.PriceFor(providers.ProviderOpenRouter, model)
	require.True(t, ok)
	require.NotEqual(t, primary.InputUSDPer1M, openrouterPrice.InputUSDPer1M)

	s, billingRepo, _ := auxTestService(t)
	s.billAuxiliaryInference(auxTestContext(uuid.New()), auxTestRequestID, auxSuffixHandoverSummary, auxTestOrgID, handover.Usage{
		Model:        model,
		Provider:     providers.ProviderOpenRouter,
		InputTokens:  1_000_000,
		OutputTokens: 1_000_000,
	})

	debits := billingRepo.snapshot()
	require.Len(t, debits, 1)
	wantMicros := int64((openrouterPrice.InputUSDPer1M+openrouterPrice.OutputUSDPer1M)*1_000_000 + 0.5)
	assert.Equal(t, -wantMicros, debits[0].DeltaUsdMicros)
}
