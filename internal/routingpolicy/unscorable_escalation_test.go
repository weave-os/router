package routingpolicy_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/escalation/floor"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/hmm/selection"
	"weave-os/router/internal/router/llmescalation"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

type unscorableRejectingDecider struct{}

func (unscorableRejectingDecider) Decide(context.Context, policy.Query) (policy.Result, error) {
	return policy.Result{}, errors.New("sidecar must not be called for unscorable turn")
}

func newUnscorableHMMRouter() *policy.SidecarRouter {
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV6,
		ClassOrder:    []string{"low", "medium", "high", "maximum"},
		Clusters: map[string]rosterdata.Cluster{
			string(escalation.Low):     {Arms: []string{"anthropic/claude-haiku-4.5"}},
			string(escalation.Medium):  {Arms: []string{"anthropic/claude-sonnet-4.6"}},
			string(escalation.Maximum): {Arms: []string{"anthropic/claude-opus-5.5"}},
		},
	}
	r := hmm.NewForStrategy(router.StrategyHMMEmbedding, unscorableRejectingDecider{}, map[string]struct{}{
		providers.ProviderAnthropic: {},
	})
	return r.WithArmSelector(selection.Selector(roster))
}

type stubLLMEscalationStore struct {
	session       llmescalation.Session
	applyCalls    int
	noTargetCalls int
}

func (s *stubLLMEscalationStore) Start(context.Context, llmescalation.StartRequest) (llmescalation.Session, error) {
	return s.session, nil
}
func (s *stubLLMEscalationStore) Complete(context.Context, llmescalation.CompleteRequest) (llmescalation.Completion, error) {
	return llmescalation.Completion{}, nil
}
func (s *stubLLMEscalationStore) FinishJob(context.Context, llmescalation.Job, llmescalation.Judgment, llmescalation.FailureCode) error {
	return nil
}
func (s *stubLLMEscalationStore) Apply(context.Context, llmescalation.ApplyRequest) (bool, error) {
	s.applyCalls++
	return true, nil
}
func (s *stubLLMEscalationStore) RecordNoTarget(context.Context, llmescalation.ApplyRequest) error {
	s.noTargetCalls++
	return nil
}
func (s *stubLLMEscalationStore) SaveContinuation(context.Context, llmescalation.ContinuationRequest) error {
	return nil
}
func (s *stubLLMEscalationStore) Continuation(context.Context, [32]byte, string) (llmescalation.Continuation, bool, error) {
	return llmescalation.Continuation{}, false, nil
}
func (s *stubLLMEscalationStore) ListJobs(context.Context, string, int) ([]llmescalation.Job, error) {
	return nil, nil
}
func (s *stubLLMEscalationStore) GetJob(context.Context, string, string) (llmescalation.Job, bool, error) {
	return llmescalation.Job{}, false, nil
}
func (s *stubLLMEscalationStore) ListSessions(context.Context, string, int32, int32) ([]llmescalation.Session, error) {
	return nil, nil
}
func (s *stubLLMEscalationStore) Summary(context.Context, string) (llmescalation.Summary, error) {
	return llmescalation.Summary{}, nil
}
func (s *stubLLMEscalationStore) GetSession(context.Context, string, [32]byte) (llmescalation.Session, []llmescalation.Job, bool, error) {
	return llmescalation.Session{}, nil, false, nil
}
func (s *stubLLMEscalationStore) SweepExpired(context.Context) error { return nil }

type stubEscalationJudge struct{}

func (stubEscalationJudge) Judge(context.Context, llmescalation.JudgeRequest) (llmescalation.Judgment, error) {
	return llmescalation.Judgment{}, nil
}

type stubXGBEscalationStore struct {
	committedSession    escalation.Session
	committedCheckpoint escalation.Checkpoint
	committed           bool
}

func (s *stubXGBEscalationStore) Claim(context.Context, [32]byte, string, string, [32]byte) (escalation.Session, bool, error) {
	return escalation.Session{FeatureTurns: 4}, true, nil
}
func (s *stubXGBEscalationStore) Checkpoint(context.Context, [32]byte, [32]byte) (escalation.Checkpoint, bool, error) {
	return escalation.Checkpoint{}, false, nil
}
func (s *stubXGBEscalationStore) Commit(_ context.Context, _, _ [32]byte, _ string, session escalation.Session, checkpoint escalation.Checkpoint) error {
	s.committed = true
	s.committedSession = session
	s.committedCheckpoint = checkpoint
	return nil
}
func (s *stubXGBEscalationStore) Release(context.Context, [32]byte, string) error { return nil }
func (s *stubXGBEscalationStore) Invalidate(context.Context, [32]byte, [32]byte, string) error {
	return nil
}
func (s *stubXGBEscalationStore) SaveOutcome(context.Context, [32]byte, int64, escalation.PreviousOutcome) error {
	return nil
}
func (s *stubXGBEscalationStore) SaveContinuation(context.Context, [32]byte, string, [32]byte, int64, json.RawMessage) error {
	return nil
}
func (s *stubXGBEscalationStore) Continuation(context.Context, [32]byte, string) ([32]byte, json.RawMessage, bool, error) {
	return [32]byte{}, nil, false, nil
}
func (s *stubXGBEscalationStore) SweepExpired(context.Context) error { return nil }

type stubXGBObserver struct{}

func (stubXGBObserver) ObserveEscalation(context.Context, escalation.ObserveRequest) (escalation.ObserveResponse, error) {
	return escalation.ObserveResponse{
		SchemaVersion: escalation.SchemaVersionV1,
		ModelID:       "synthetic-xgb-model",
		PackageSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		State:         json.RawMessage(`{"observed_turns":5}`),
		Prediction:    &escalation.Prediction{Score: 0.95, Threshold: 0.5, Escalate: true},
	}, nil
}

func TestUnscorableEscalationServesEscalatedModelPastCostGate(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	available := map[string]struct{}{
		"claude-haiku-4-5":  {},
		"claude-sonnet-4-6": {},
		"claude-opus-5-5":   {},
	}
	pin := sessionpin.Pin{
		SessionKey:      sessionKey,
		Role:            sessionpin.DefaultRole,
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-haiku-4-5",
		Reason:          "hmm_policy",
		Strategy:        router.StrategyHMMEmbedding,
		PolicyGroup:     string(escalation.Low),
		PinnedUntil:     now.Add(time.Hour),
		LastTurnEndedAt: now.Add(-10 * time.Second),
	}
	turn := routingpolicy.SessionTurn{
		Strategy: router.StrategyHMMEmbedding,
		Request: router.Request{
			RequestedModel:       "claude-haiku-4-5",
			Unscorable:           true,
			ConversationMessages: []router.ConversationMessage{},
			Session:              router.SessionView{PreviousPolicyGroup: escalation.Low},
			Escalation:           &escalation.Constraint{Escalate: true},
		},
		Pin:            pin,
		PinFound:       true,
		SwitchHistory:  pin,
		Pins:           routingpolicy.NewSessionPins(newMemPinStore(), func() time.Time { return now }, router.StrategyHMMEmbedding),
		InstallationID: uuid.New(),
		Ports:          hmm.ServingPorts(),
		Scorer:         newUnscorableHMMRouter(),
		Settings: routingpolicy.SessionSettings{
			AvailableModels: available,
			CostGate: continuity.CostGateConfig{
				AvailableModels:            available,
				RegisteredProviders:        func() map[string]struct{} { return map[string]struct{}{providers.ProviderAnthropic: {}} },
				UpgradeConfidenceThreshold: 0.5,
			},
		},
		Now: func() time.Time { return now },
	}
	res := routingpolicy.TurnRoute{
		Strategy:         router.StrategyHMMEmbedding,
		SessionKey:       sessionKey,
		PriorServedModel: "claude-haiku-4-5",
	}

	routed, err := turn.Route(context.Background(), &res)
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", routed.Decision.Model, "escalated unscorable turn must bypass CostGate low-confidence hold")
	assert.False(t, routed.StickyHit)
	assert.True(t, floor.RoutingApplied(routed.Fresh))
}

func TestUnscorableEscalationAppliesLLMEscalationVerdict(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-haiku-4-5","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}]}`))
	require.NoError(t, err)

	store := &stubLLMEscalationStore{
		session: llmescalation.Session{
			CompletedTurns: 2,
			Pending:        &llmescalation.Job{ID: "job-1", Judgment: &llmescalation.Judgment{Escalate: true}},
		},
	}
	helper := floor.New(nil, nil)
	helper.WithLLM(store, stubEscalationJudge{})
	helper.WithSwitchyardActive(true)

	ctx := flags.WithOverrides(context.Background(), flags.Overrides{
		Strings: map[flags.Key]string{flags.KeyEscalationActiveClassifier: string(flags.EscalationClassifierSwitchyard)},
	})
	req := router.Request{
		RequestedModel:       "claude-haiku-4-5",
		Unscorable:           true,
		ConversationMessages: []router.ConversationMessage{},
		Session:              router.SessionView{PreviousPolicyGroup: escalation.Low},
	}
	escTurn := helper.Begin(ctx, floor.Facts{
		Strategy:       router.StrategyHMMEmbedding,
		InstallationID: uuid.New(),
		SessionKey:     sessionKey,
		TurnType:       turntype.ToolResult,
		Envelope:       env,
	}, req)
	require.NotNil(t, escTurn)
	escTurn.Apply(&req)
	require.NotNil(t, req.Escalation)

	decision, err := newUnscorableHMMRouter().Route(ctx, req)
	require.NoError(t, err)
	require.NoError(t, helper.ApplyLLM(ctx, escTurn, decision))

	assert.Equal(t, 1, store.applyCalls, "ApplyLLM must apply the pending verdict instead of dropping it")
	assert.Zero(t, store.noTargetCalls, "ApplyLLM must not call RecordNoTarget for an escalated unscorable decision")
	assert.True(t, escTurn.LLMApplied())
}

func TestUnscorableEscalationRaisesXGBSessionFloor(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-haiku-4-5","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}]}`))
	require.NoError(t, err)

	store := &stubXGBEscalationStore{}
	helper := floor.New(nil, nil)
	helper.WithXGB(store, stubXGBObserver{})

	ctx := flags.WithOverrides(context.Background(), flags.Overrides{
		Strings: map[flags.Key]string{flags.KeyEscalationActiveClassifier: string(flags.EscalationClassifierXGB)},
	})
	req := router.Request{
		RequestedModel:       "claude-haiku-4-5",
		Unscorable:           true,
		ConversationMessages: []router.ConversationMessage{},
		Session:              router.SessionView{PreviousPolicyGroup: escalation.Low},
	}
	escTurn := helper.Begin(ctx, floor.Facts{
		Strategy:       router.StrategyHMMEmbedding,
		InstallationID: uuid.New(),
		SessionKey:     sessionKey,
		TurnType:       turntype.ToolResult,
		Envelope:       env,
	}, req)
	require.NotNil(t, escTurn)
	escTurn.Apply(&req)
	require.NotNil(t, req.Escalation)

	decision, err := newUnscorableHMMRouter().Route(ctx, req)
	require.NoError(t, err)
	_, err = helper.Finish(ctx, escTurn, decision, decision.Metadata.PolicyGroup, nil)
	require.NoError(t, err)

	require.True(t, store.committed)
	require.NotNil(t, store.committedCheckpoint.Decision)
	assert.Equal(t, escalation.OutcomePromoted, store.committedCheckpoint.Decision.Outcome)
	assert.True(t, store.committedCheckpoint.Decision.Constrained)
	assert.Equal(t, escalation.Maximum, store.committedSession.Floor, "Finish must raise the XGB session floor on promoted unscorable turns")
}
