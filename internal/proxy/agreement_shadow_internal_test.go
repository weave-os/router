package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"
	"weave-os/router/internal/routingpolicy"

	"github.com/google/uuid"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/switchpolicy"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

const agreementSol = "gpt-6.1-sol"

func agreementFixture() (turnrecord.InsertTelemetryParams, routingpolicy.TurnRoute) {
	luna := catalog.ModelGPT6Luna
	solArm := "openai/" + agreementSol
	return turnrecord.InsertTelemetryParams{InstallationID: uuid.NewString(), RequestID: "synthetic-request", Timestamp: time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC),
			SessionKey: []byte("synthetic-thread"), Role: sessionpin.DefaultRole, TurnType: string(turntype.ToolResult), UpstreamStatusCode: http.StatusOK,
			DecisionModel: luna, DecisionProvider: providers.ProviderOpenAI}, routingpolicy.TurnRoute{
			AuthoritativePerTurn: true, PinModel: luna, PinProvider: providers.ProviderOpenAI, PinPolicyGroup: string(escalation.Low),
			Decision: router.Decision{Model: luna, Provider: providers.ProviderOpenAI},
			Fresh: router.Decision{Model: agreementSol, Provider: providers.ProviderOpenAI, Metadata: &router.RoutingMetadata{
				Strategy: string(router.StrategyHMM), ClassifierArtifactSHA256: "synthetic-classifier", SelectionPolicySHA256: "synthetic-policy", RosterVersion: "synthetic-roster",
				ClassifierPredictedLabel: string(escalation.High), ClassifierProbabilities: map[string]float64{string(escalation.High): .9},
				CandidateProviders: map[string]string{agreementSol: providers.ProviderOpenAI, luna: providers.ProviderOpenAI},
				SelectionTrace: &router.SelectionTrace{SelectedGroup: string(escalation.High), SelectedArm: solArm + ":high", CandidateRosterIDs: []string{solArm, "openai/" + luna},
					EffectiveOrders: map[string][]string{string(escalation.High): {solArm + ":high"}}},
			}},
		}
}

func agreementContext(target policyregistry.ServingTarget, enabled bool) context.Context {
	ctx := requestcontext.WithServingIdentity(context.Background(), requestcontext.ServingIdentity{Target: string(target), StateNamespace: "synthetic-binding", ReleaseID: "synthetic-release", BindingID: "synthetic-binding"})
	epoch := 0
	if enabled {
		epoch = 1
	}
	return flags.WithOverrides(ctx, flags.Overrides{Ints: map[flags.Key]int{flags.KeyAgreementShadowEpoch: epoch}})
}

func TestAgreementShadowOptInAndInternalAdmission(t *testing.T) {
	for _, test := range []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"no admission", flags.WithOverrides(context.Background(), flags.Overrides{Ints: map[flags.Key]int{flags.KeyAgreementShadowEpoch: 1}}), false},
		{"default disabled", requestcontext.WithServingIdentity(context.Background(), requestcontext.ServingIdentity{Target: string(policyregistry.TargetInternal)}), false},
		{"disabled override", agreementContext(policyregistry.TargetInternal, false), false},
		{"stable even if opted in", agreementContext(policyregistry.TargetStable, true), false},
		{"internal opted in", agreementContext(policyregistry.TargetInternal, true), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, res := agreementFixture()
			before := res
			applyAgreementShadowTelemetry(hmm.ServingPorts(), test.ctx, &p, res)
			if (p.AgreementShadow != nil) != test.want {
				t.Fatalf("unexpected admission: %+v", p.AgreementShadow)
			}
			if !reflect.DeepEqual(before, res) {
				t.Fatal("observation changed the live routing result")
			}
		})
	}
}

func TestAgreementShadowUsesRawEligibleProposalAndResolvedBinding(t *testing.T) {
	p, res := agreementFixture()
	md := res.Fresh.Metadata
	md.SelectionTrace.OverrideReason = router.SelectionOverrideSlidingThreshold
	md.SelectionTrace.SelectedGroup = string(escalation.Medium)
	res.Fresh.Model = catalog.ModelGPT6Luna
	md.SelectionTrace.SelectedArm = "openai/" + catalog.ModelGPT6Luna
	md.SelectionTrace.EffectiveOrders[string(escalation.High)] = []string{"openai/gpt-6-astra:high", "openai/" + agreementSol + ":high"}
	applyAgreementShadowTelemetry(hmm.ServingPorts(), agreementContext(policyregistry.TargetInternal, true), &p, res)
	if p.AgreementShadow == nil || p.AgreementShadow.Observation.Gap != switchpolicy.ShadowGapNone || p.AgreementShadow.Observation.Proposal.Target.Model != agreementSol {
		t.Fatalf("serving sliding decision contaminated the raw proposal: %+v", p.AgreementShadow)
	}
	if string(p.AgreementShadow.Key.SessionKey) == string(p.SessionKey) {
		t.Fatal("shadow must use the admission-scoped state namespace")
	}
	md.CandidateProviders[agreementSol] = providers.ProviderOpenAIGateway
	p, _ = agreementFixture()
	applyAgreementShadowTelemetry(hmm.ServingPorts(), agreementContext(policyregistry.TargetInternal, true), &p, res)
	if p.AgreementShadow.Observation.Proposal.Target.Provider != providers.ProviderOpenAIGateway {
		t.Fatal("shadow guessed the native provider instead of using the resolved gateway binding")
	}
}

func TestAgreementShadowResumptionUsesNewEpochNamespace(t *testing.T) {
	first, res := agreementFixture()
	ctx := agreementContext(policyregistry.TargetInternal, true)
	applyAgreementShadowTelemetry(hmm.ServingPorts(), ctx, &first, res)
	disabled := first
	disabled.AgreementShadow = nil
	applyAgreementShadowTelemetry(hmm.ServingPorts(), flags.WithOverrides(ctx, flags.Overrides{Ints: map[flags.Key]int{flags.KeyAgreementShadowEpoch: 0}}), &disabled, res)
	if disabled.AgreementShadow != nil {
		t.Fatal("disabled interval still created an observation")
	}
	resumed := first
	resumed.AgreementShadow = nil
	applyAgreementShadowTelemetry(hmm.ServingPorts(), flags.WithOverrides(ctx, flags.Overrides{Ints: map[flags.Key]int{flags.KeyAgreementShadowEpoch: 2}}), &resumed, res)
	if resumed.AgreementShadow == nil || resumed.AgreementShadow.Epoch != 2 || reflect.DeepEqual(first.AgreementShadow.Key.SessionKey, resumed.AgreementShadow.Key.SessionKey) {
		t.Fatal("new activation reused old votes or a late callback namespace")
	}
}

func TestAgreementShadowUnsupportedAndMissingInputsBreakSegments(t *testing.T) {
	for _, test := range []struct {
		name  string
		alter func(*routingpolicy.TurnRoute)
		gap   switchpolicy.ShadowGap
	}{
		{"manual pin", func(r *routingpolicy.TurnRoute) { r.HardPinned = true }, switchpolicy.ShadowGapUnsupported},
		{"unavailable manual pin", func(r *routingpolicy.TurnRoute) { r.ForcedPinDropped = true }, switchpolicy.ShadowGapUnsupported},
		{"deadline fallback", func(r *routingpolicy.TurnRoute) { r.PolicyFallback = true }, switchpolicy.ShadowGapUnsupported},
		{"no fresh classifier", func(r *routingpolicy.TurnRoute) { r.Fresh = router.Decision{} }, switchpolicy.ShadowGapUnsupported},
		{"missing trace", func(r *routingpolicy.TurnRoute) { r.Fresh.Metadata.SelectionTrace = nil }, switchpolicy.ShadowGapMissing},
		{"missing artifact", func(r *routingpolicy.TurnRoute) { r.Fresh.Metadata.ClassifierArtifactSHA256 = "" }, switchpolicy.ShadowGapMissing},
		{"explicit floor", func(r *routingpolicy.TurnRoute) {
			r.Fresh.Metadata.SelectionTrace.ForcedGroup = string(escalation.Maximum)
		}, switchpolicy.ShadowGapUnsupported},
		{"unchanged cluster allowlist", func(r *routingpolicy.TurnRoute) { r.Fresh.Metadata.SelectionTrace.ClusterOverridesPresent = true }, switchpolicy.ShadowGapUnsupported},
		{"unreconstructable selection", func(r *routingpolicy.TurnRoute) { r.Fresh.Model = catalog.ModelGPT6Luna }, switchpolicy.ShadowGapMissing},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, res := agreementFixture()
			test.alter(&res)
			applyAgreementShadowTelemetry(hmm.ServingPorts(), agreementContext(policyregistry.TargetInternal, true), &p, res)
			if p.AgreementShadow == nil || p.AgreementShadow.Observation.Gap != test.gap {
				t.Fatalf("boundary was silently scored: %+v", p.AgreementShadow)
			}
		})
	}
}

type agreementTelemetry struct {
	*auxTelemetryRepo
	shadowMu sync.Mutex
	state    switchpolicy.ShadowSnapshot
	found    bool
	fail     bool
	notify   chan struct{}
}

func (r *agreementTelemetry) GetAgreementShadow(context.Context, switchpolicy.ShadowKey) (switchpolicy.ShadowSnapshot, bool, error) {
	r.shadowMu.Lock()
	defer r.shadowMu.Unlock()
	if r.fail {
		return switchpolicy.ShadowSnapshot{}, false, errors.New("synthetic store failure")
	}
	return r.state, r.found, nil
}

func (r *agreementTelemetry) CompareAndSwapAgreementShadow(_ context.Context, _ switchpolicy.ShadowKey, expected int64, next switchpolicy.ShadowSnapshot) (bool, error) {
	r.shadowMu.Lock()
	defer r.shadowMu.Unlock()
	if r.state.Revision != expected {
		return false, nil
	}
	r.state = next
	r.found = true
	if r.notify != nil {
		select {
		case r.notify <- struct{}{}:
		default:
		}
	}
	return true, nil
}

func TestAgreementShadowRecordsOnlyAfterBaselineTelemetryAndHandlesFailures(t *testing.T) {
	store := &agreementTelemetry{auxTelemetryRepo: &auxTelemetryRepo{}, notify: make(chan struct{}, 1)}
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), turnTelemetry: turnTelemetry{repo: store}}
	p, res := agreementFixture()
	applyAgreementShadowTelemetry(hmm.ServingPorts(), agreementContext(policyregistry.TargetInternal, true), &p, res)
	svc.fireTelemetry(t.Context(), p)
	select {
	case <-store.notify:
	case <-time.After(3 * time.Second):
		t.Fatal("shadow observation not recorded")
	}
	if len(store.snapshot()) != 1 {
		t.Fatal("shadow advanced before baseline response telemetry")
	}
	store.shadowMu.Lock()
	state := store.state
	store.shadowMu.Unlock()
	if state.OneUp.Current.Target.Model != agreementSol || state.TwoUp.Current.Target.Model != catalog.ModelGPT6Luna {
		t.Fatalf("variants did not receive independent histories: %+v", state)
	}
	p.RequestID = "failed-request"
	p.Timestamp = p.Timestamp.Add(time.Second)
	p.UpstreamStatusCode = http.StatusBadGateway
	p.AgreementShadow.Observation.RequestID = p.RequestID
	p.AgreementShadow.Observation.StartedAt = p.Timestamp
	svc.recordAgreementShadow(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), p)
	store.shadowMu.Lock()
	defer store.shadowMu.Unlock()
	if store.state.OneUp.Current.Target != (switchpolicy.Target{}) || store.state.TwoUp.Current.Target != (switchpolicy.Target{}) {
		t.Fatal("failed inference was counted as agreement evidence")
	}
}

func TestAgreementShadowStoreErrorDoesNotLoseBaselineTelemetry(t *testing.T) {
	store := &agreementTelemetry{auxTelemetryRepo: &auxTelemetryRepo{}, fail: true}
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), turnTelemetry: turnTelemetry{repo: store}}
	p, res := agreementFixture()
	applyAgreementShadowTelemetry(hmm.ServingPorts(), agreementContext(policyregistry.TargetInternal, true), &p, res)
	svc.fireTelemetry(t.Context(), p)
	rows := store.waitForRows(1)
	if len(rows) != 1 || rows[0].DecisionModel != p.DecisionModel || rows[0].UpstreamStatusCode != http.StatusOK {
		t.Fatalf("shadow error affected serving telemetry: %+v", rows)
	}
}

type agreementFailureRouter struct{}

func (agreementFailureRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{}, errors.New("synthetic routing refusal")
}

func TestAgreementShadowRoutingRefusalBreaksHistoryWithoutDispatch(t *testing.T) {
	store := &agreementTelemetry{auxTelemetryRepo: &auxTelemetryRepo{}, notify: make(chan struct{}, 1)}
	pins := newStubPinStore()
	svc := withHMMPorts(NewService(agreementFailureRouter{}, dispatch.NewClients(nil), nil, pins, false, providers.ProviderOpenAI, catalog.ModelGPT6Luna, store)).
		WithPolicyStrategy(policy.StrategySpec{Strategy: router.StrategyHMM, Router: agreementFailureRouter{}, Capabilities: policy.Capabilities{AuthoritativePerTurnSelection: true}})
	env, err := translate.ParseAnthropic([]byte(`{"model":"weave-auto","messages":[{"role":"user","content":"synthetic routing test"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := router.WithStrategy(agreementContext(policyregistry.TargetInternal, true), router.StrategyHMM)
	ctx = observability.WithRequestID(ctx, "synthetic-refusal")
	_, err = svc.runTurnLoop(ctx, env, env.RoutingFeatures(), testTurnRequest(ctx, "synthetic-key", uuid.New()), "", http.Header{}, router.Request{RequestedModel: string(router.ModelAutomatic)})
	if err == nil {
		t.Fatal("synthetic refusal unexpectedly succeeded")
	}
	select {
	case <-store.notify:
	case <-time.After(3 * time.Second):
		t.Fatal("routing refusal did not invalidate the shadow history")
	}
	store.shadowMu.Lock()
	defer store.shadowMu.Unlock()
	if store.state.LastRequestID != "synthetic-refusal" || store.state.OneUp.Current.Target != (switchpolicy.Target{}) || store.state.TwoUp.Current.Target != (switchpolicy.Target{}) {
		t.Fatalf("routing refusal advanced a hypothetical choice: %+v", store.state)
	}
	if len(pins.upserts) != 0 {
		t.Fatal("shadow routing refusal wrote a live model pin")
	}
}

func TestAgreementShadowEvaluatesNonAuthoritativeHMMDecision(t *testing.T) {
	p, res := agreementFixture()
	res.AuthoritativePerTurn = false
	res.Fresh.Metadata.Strategy = string(router.StrategyHMMEmbedding)

	applyAgreementShadowTelemetry(hmm.ServingPorts(), agreementContext(policyregistry.TargetInternal, true), &p, res)
	if p.AgreementShadow == nil {
		t.Fatal("expected agreement shadow payload")
	}
	if p.AgreementShadow.Observation.Gap != switchpolicy.ShadowGapNone {
		t.Fatalf("expected non-authoritative HMM turn to produce ShadowGapNone, got %q", p.AgreementShadow.Observation.Gap)
	}
	if p.AgreementShadow.Observation.Proposal.Target.Model != agreementSol {
		t.Fatalf("expected proposal model %q, got %q", agreementSol, p.AgreementShadow.Observation.Proposal.Target.Model)
	}
}
