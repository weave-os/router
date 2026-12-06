package policyregistry

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions/entitlement"
)

// routingAdmissionStore serializes callbacks just like the primary conversation
// lock; caches are independent workers sharing this durable binding.
type routingAdmissionStore struct {
	mu         sync.Mutex
	projection AdmissionProjection
	bindings   map[string]SessionReleaseBinding
	calls      int
}

func (s *routingAdmissionStore) Admit(ctx context.Context, installation, key, session string, decide AdmissionDecision) (AdmissionScope, SessionReleaseBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	scope := AdmissionScope{InstallationID: installation, CredentialIdentity: key, Persistent: session != ""}
	var previous *SessionReleaseBinding
	if stored, found := s.bindings[session]; found && scope.Persistent {
		previous = &stored
	}
	binding, err := decide(ctx, SerializedAdmission{Projection: s.projection, Previous: previous})
	if err == nil && scope.Persistent {
		if s.bindings == nil {
			s.bindings = make(map[string]SessionReleaseBinding)
		}
		s.bindings[session] = binding
	}
	return scope, binding, err
}

func routingReleaseDecision(_ context.Context, admission SerializedAdmission) (SessionReleaseBinding, error) {
	binding := SessionReleaseBinding{Target: admission.Projection.Target, Plan: admission.Projection.Plan, BindingGeneration: 1}
	if admission.Previous != nil {
		binding = *admission.Previous
	}
	return binding, nil
}

func routingAdmissionCache(t *testing.T, store ServingAdmissionStore) *AdmissionDecisionCache {
	t.Helper()
	cache, err := NewAdmissionDecisionCache(store, 10, time.Minute, time.Now)
	require.NoError(t, err)
	return cache
}

func TestRoutingModelAdmissionRejectsConversationChangesAcrossWorkers(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetInternal}}
	first, second := routingAdmissionCache(t, store), routingAdmissionCache(t, store)
	_, binding, err := first.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", router.ModelAutomatic, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, router.ModelAutomatic, binding.RoutingModel)
	for _, cache := range []*AdmissionDecisionCache{first, second} {
		for _, model := range []router.RoutingModel{router.ModelHMM, router.ModelQwen} {
			_, _, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", model, routingReleaseDecision)
			require.ErrorIs(t, err, ErrRoutingModelChanged)
		}
		_, retained, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", router.ModelAutomatic, routingReleaseDecision)
		require.NoError(t, err)
		assert.Equal(t, router.ModelAutomatic, retained.RoutingModel)
	}
	_, independent, err := second.AdmitRoutingModel(context.Background(), "installation", "credential", "new-conversation", router.ModelQwen, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, router.ModelQwen, independent.RoutingModel)
}

func TestRoutingModelAdmissionConcurrentSelectorsHaveOneDurableWinner(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetInternal}}
	first, second := routingAdmissionCache(t, store), routingAdmissionCache(t, store)
	type outcome struct {
		binding SessionReleaseBinding
		err     error
	}
	outcomes := make(chan outcome, 3)
	start := make(chan struct{})
	for index, model := range []router.RoutingModel{router.ModelAutomatic, router.ModelHMM, router.ModelQwen} {
		cache := []*AdmissionDecisionCache{first, second}[index%2]
		go func() {
			<-start
			_, binding, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", model, routingReleaseDecision)
			outcomes <- outcome{binding: binding, err: err}
		}()
	}
	close(start)
	var winner router.RoutingModel
	successes := 0
	for range 3 {
		completed := <-outcomes
		if completed.err != nil {
			require.ErrorIs(t, completed.err, ErrRoutingModelChanged)
			continue
		}
		successes++
		winner = completed.binding.RoutingModel
	}
	require.Equal(t, 1, successes)
	// A cold worker must read the committed winner rather than choose again.
	cold := routingAdmissionCache(t, store)
	_, binding, err := cold.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", winner, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, winner, binding.RoutingModel)
}

func TestRoutingModelAdmissionUpgradesLegacyCachedBinding(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetInternal}}
	cache := routingAdmissionCache(t, store)
	_, legacy, err := cache.Admit(context.Background(), "installation", "credential", "conversation", routingReleaseDecision)
	require.NoError(t, err)
	require.Empty(t, legacy.RoutingModel)
	_, bound, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", router.ModelHMM, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, router.ModelHMM, bound.RoutingModel)
	assert.Equal(t, 2, store.calls, "legacy cache cannot bypass the durable first selection")
	_, _, err = cache.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", router.ModelQwen, routingReleaseDecision)
	require.ErrorIs(t, err, ErrRoutingModelChanged)
}

func TestRoutingModelAdmissionSessionRequirementAndSubscriberIsolation(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetInternal}}
	cache := routingAdmissionCache(t, store)
	for _, model := range []router.RoutingModel{router.ModelHMM, router.ModelQwen} {
		_, _, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "", model, routingReleaseDecision)
		require.ErrorIs(t, err, ErrRoutingModelSessionRequired)
	}
	_, automatic, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "", router.ModelAutomatic, routingReleaseDecision)
	require.NoError(t, err)
	assert.Empty(t, automatic.RoutingModel)
	store.projection = AdmissionProjection{Target: TargetStable, Plan: entitlement.PlanMax}
	for _, model := range []router.RoutingModel{router.ModelAutomatic, router.ModelQwen} {
		_, subscriber, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "subscriber-conversation", model, routingReleaseDecision)
		require.NoError(t, err)
		assert.Empty(t, subscriber.RoutingModel, "subscriber routing remains governed by its plan")
	}
}

func TestRoutingModelAdmissionBindsInternalBoostButNotMax(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetInternal, Plan: entitlement.PlanBoost}}
	cache := routingAdmissionCache(t, store)
	_, _, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "", router.ModelQwen, routingReleaseDecision)
	require.ErrorIs(t, err, ErrRoutingModelSessionRequired)
	_, boost, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "boost-conversation", router.ModelQwen, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, router.ModelQwen, boost.RoutingModel)
	_, _, err = cache.AdmitRoutingModel(context.Background(), "installation", "credential", "boost-conversation", router.ModelHMM, routingReleaseDecision)
	require.ErrorIs(t, err, ErrRoutingModelChanged)

	store.projection = AdmissionProjection{Target: TargetInternal, Plan: entitlement.PlanMax}
	_, maxBinding, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "max-conversation", router.ModelQwen, routingReleaseDecision)
	require.NoError(t, err)
	assert.Empty(t, maxBinding.RoutingModel)
}

func TestAutoEfficientAdmissionPinsTheConversationAliasOnStable(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetStable}}
	cache := routingAdmissionCache(t, store)
	_, binding, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "efficient", router.ModelAutoEfficient, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, router.ModelAutoEfficient, binding.RoutingModel)

	_, _, err = routingAdmissionCache(t, store).AdmitRoutingModel(context.Background(), "installation", "credential", "efficient", router.ModelAutomatic, routingReleaseDecision)
	require.ErrorIs(t, err, ErrRoutingModelChanged)

	_, automatic, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "automatic", router.ModelAutomatic, routingReleaseDecision)
	require.NoError(t, err)
	assert.Empty(t, automatic.RoutingModel, "stable weave-auto bindings stay unchanged")
	_, _, err = routingAdmissionCache(t, store).AdmitRoutingModel(context.Background(), "installation", "credential", "automatic", router.ModelAutoEfficient, routingReleaseDecision)
	require.ErrorIs(t, err, ErrRoutingModelChanged)
}

func TestAutoEfficientAdmissionIsStatelessOnInternal(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetInternal}}
	_, binding, err := routingAdmissionCache(t, store).AdmitRoutingModel(context.Background(), "installation", "credential", "", router.ModelAutoEfficient, routingReleaseDecision)
	require.NoError(t, err, "weave-auto-efficient serves stateless requests on every target")
	assert.Empty(t, binding.RoutingModel)
}

func TestAdmitRoutingModelHandsTheRoutingModelToTheStore(t *testing.T) {
	var seen []router.RoutingModel
	store := admissionStoreFunc(func(ctx context.Context, _, _, _ string, decide AdmissionDecision) (AdmissionScope, SessionReleaseBinding, error) {
		seen = append(seen, AdmittedRoutingModel(ctx))
		binding, err := decide(ctx, SerializedAdmission{Projection: AdmissionProjection{Target: TargetStable}})
		return AdmissionScope{}, binding, err
	})
	cache := routingAdmissionCache(t, store)
	_, _, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "efficient", router.ModelAutoEfficient, routingReleaseDecision)
	require.NoError(t, err)
	_, _, err = cache.Admit(context.Background(), "installation", "credential", "automatic", routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, []router.RoutingModel{router.ModelAutoEfficient, router.ModelAutomatic}, seen)
}

type admissionStoreFunc func(context.Context, string, string, string, AdmissionDecision) (AdmissionScope, SessionReleaseBinding, error)

func (f admissionStoreFunc) Admit(ctx context.Context, installation, key, session string, decide AdmissionDecision) (AdmissionScope, SessionReleaseBinding, error) {
	return f(ctx, installation, key, session, decide)
}

func TestAdmissionRoutingModelKeepsTheConversationsAssignedProfile(t *testing.T) {
	t.Parallel()

	efficient := &SessionReleaseBinding{RoutingModel: router.ModelAutoEfficient}
	automatic := &SessionReleaseBinding{RoutingModel: router.ModelAutomatic}
	for _, tc := range []struct {
		name          string
		ctx           context.Context
		previous      *SessionReleaseBinding
		wantModel     router.RoutingModel
		wantInherited bool
	}{
		{name: "unnamed request in an efficient conversation inherits it", ctx: context.Background(), previous: efficient, wantModel: router.ModelAutoEfficient, wantInherited: true},
		{name: "unnamed request without a binding projects weave-auto", ctx: context.Background(), wantModel: router.ModelAutomatic},
		{name: "unnamed request in a weave-auto conversation projects weave-auto", ctx: context.Background(), previous: automatic, wantModel: router.ModelAutomatic},
		{name: "named weave-auto is not overridden by the binding", ctx: context.WithValue(context.Background(), admittedRoutingModelKey{}, router.ModelAutomatic), previous: efficient, wantModel: router.ModelAutomatic},
		{name: "named efficient request projects efficient", ctx: context.WithValue(context.Background(), admittedRoutingModelKey{}, router.ModelAutoEfficient), wantModel: router.ModelAutoEfficient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model, inherited := AdmissionRoutingModel(tc.ctx, tc.previous)
			assert.Equal(t, tc.wantModel, model)
			assert.Equal(t, tc.wantInherited, inherited)
		})
	}
}

func TestPlanBoundConversationCannotSwitchToAutoEfficient(t *testing.T) {
	maxProfile, ok := entitlement.ServingProfileFor(entitlement.PlanMax)
	require.True(t, ok)
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetStable, ProfileKey: maxProfile.Key, ProfileName: maxProfile.Name, Plan: entitlement.PlanMax, EntitlementVersion: 3, AssignmentGeneration: 3}}
	_, planBound, err := routingAdmissionCache(t, store).AdmitRoutingModel(context.Background(), "installation", "credential", "plan-conversation", router.ModelAutomatic, routingReleaseDecision)
	require.NoError(t, err)
	assert.Equal(t, entitlement.PlanMax, planBound.Plan)

	_, _, err = routingAdmissionCache(t, store).AdmitRoutingModel(context.Background(), "installation", "credential", "plan-conversation", router.ModelAutoEfficient, routingReleaseDecision)
	require.ErrorIs(t, err, ErrRoutingModelChanged, "a conversation bound under the plan must not silently move to the efficient profile")
}

func TestRoutingModelAdmissionTypesAnUnservedAssignedProfile(t *testing.T) {
	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetBeta, ProfileKey: "10000000-0000-4000-8000-000000000001"}}
	cache := routingAdmissionCache(t, store)
	unserved := func(context.Context, SerializedAdmission) (SessionReleaseBinding, error) {
		return SessionReleaseBinding{}, ErrAssignedProfileUnserved
	}

	_, _, err := cache.AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", router.ModelAutoEfficient, unserved)
	require.ErrorIs(t, err, ErrRoutingModelNotAssigned, "a non-default routing model the target cannot serve is not permitted here")
	require.ErrorIs(t, err, ErrAssignedProfileUnserved)

	_, _, err = cache.AdmitRoutingModel(context.Background(), "installation", "credential", "default-conversation", router.ModelAutomatic, unserved)
	require.ErrorIs(t, err, ErrAssignedProfileUnserved)
	require.NotErrorIs(t, err, ErrRoutingModelNotAssigned, "the default lane is always permitted; only this target lacks its profile")
}

func TestDefaultEfficientProfileAbsentFromTargetIsNotPermitted(t *testing.T) {
	t.Parallel()

	store := &routingAdmissionStore{projection: AdmissionProjection{Target: TargetStable, ProfileKey: entitlement.DefaultEfficientProfileKey}}
	unserved := func(context.Context, SerializedAdmission) (SessionReleaseBinding, error) {
		return SessionReleaseBinding{}, ErrAssignedProfileUnserved
	}

	_, _, err := routingAdmissionCache(t, store).AdmitRoutingModel(context.Background(), "installation", "credential", "conversation", router.ModelAutoEfficient, unserved)
	require.ErrorIs(t, err, ErrRoutingModelNotAssigned)
	require.ErrorIs(t, err, ErrAssignedProfileUnserved)
}
