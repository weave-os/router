package policyregistry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
)

// slowServingStore delays every authoritative read so a recorded duration is
// distinguishable from an unrecorded zero.
type slowServingStore struct {
	*servingMemoryStore
	delay time.Duration
}

func (s slowServingStore) ReadServingState(ctx context.Context, target policyregistry.ServingTarget) (policyregistry.ServingStateSnapshot, error) {
	time.Sleep(s.delay)
	return s.servingMemoryStore.ReadServingState(ctx, target)
}

func (s slowServingStore) ReadServingObject(ctx context.Context, kind policyregistry.ServingKind, ref policyregistry.ObjectRef) (policyregistry.ServingManifest, []byte, error) {
	time.Sleep(s.delay)
	return s.servingMemoryStore.ReadServingObject(ctx, kind, ref)
}

func TestAdmissionTimingsCountEveryAuthoritativeRead(t *testing.T) {
	const delay = 5 * time.Millisecond
	memory, _, first := controllerFixture(t)
	initial := storedActivateFixture(t, memory, policyregistry.ServingStateSnapshot{}, first, servingEpoch)
	memory.states[policyregistry.TargetStable] = initial
	store := slowServingStore{servingMemoryStore: memory, delay: delay}
	admission := policyregistry.ServingAdmission{Store: store}
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
	now := servingEpoch
	clock := func(context.Context) (time.Time, error) { return now, nil }

	fresh := &policyregistry.AdmissionTimings{}
	binding, err := admission.Decide(context.Background(), policyregistry.SerializedAdmission{Projection: projection, Clock: clock, Timings: fresh})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, fresh.StateRead, delay)
	assert.GreaterOrEqual(t, fresh.SelectionSetRead, delay)
	assert.Equal(t, 1, fresh.SelectionSetReads)

	second := variantSet(t, memory, first, "worker-0002")
	replacement := storedActivateFixture(t, memory, initial, second, servingEpoch.Add(time.Minute))
	memory.states[policyregistry.TargetStable] = replacement
	now = servingEpoch.Add(2 * time.Minute)
	retained := &policyregistry.AdmissionTimings{}
	_, err = admission.Decide(context.Background(), policyregistry.SerializedAdmission{Projection: projection, Previous: &binding, Clock: clock, Timings: retained})
	require.NoError(t, err)
	assert.Equal(t, 2, retained.SelectionSetReads)
	assert.GreaterOrEqual(t, retained.SelectionSetRead, 2*delay)
	assert.GreaterOrEqual(t, retained.StateRead, delay)

	// A nil pointer is the documented opt-out and must not change the decision.
	unmeasured, err := admission.Decide(context.Background(), policyregistry.SerializedAdmission{Projection: projection, Previous: &binding, Clock: clock})
	require.NoError(t, err)
	assert.Equal(t, binding.ActivationID, unmeasured.ActivationID)
}

type orderedServingStore struct {
	*servingMemoryStore
	events *[]string
}

func (s orderedServingStore) ReadServingState(ctx context.Context, target policyregistry.ServingTarget) (policyregistry.ServingStateSnapshot, error) {
	*s.events = append(*s.events, "state")
	return s.servingMemoryStore.ReadServingState(ctx, target)
}

func (s orderedServingStore) ReadServingObject(ctx context.Context, kind policyregistry.ServingKind, ref policyregistry.ObjectRef) (policyregistry.ServingManifest, []byte, error) {
	*s.events = append(*s.events, "object")
	return s.servingMemoryStore.ReadServingObject(ctx, kind, ref)
}

func TestAdmissionSamplesDatabaseClockAfterAuthoritativeReads(t *testing.T) {
	memory, _, first := controllerFixture(t)
	memory.states[policyregistry.TargetStable] = storedActivateFixture(t, memory, policyregistry.ServingStateSnapshot{}, first, servingEpoch)
	var events []string
	admission := policyregistry.ServingAdmission{Store: orderedServingStore{servingMemoryStore: memory, events: &events}}
	clock := func(context.Context) (time.Time, error) {
		events = append(events, "clock")
		return servingEpoch, nil
	}
	_, err := admission.Decide(context.Background(), policyregistry.SerializedAdmission{Projection: policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}, Clock: clock})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(events), 3)
	assert.Equal(t, []string{"state", "object", "clock"}, events, "an activation committed during GCS I/O must not look like it came from the future")
}

func TestAdmissionRefusesAnAssignedProfileTheTargetDoesNotServe(t *testing.T) {
	memory, _, first := controllerFixture(t)
	first.Profiles[profileKeyOne] = registerProfileFixture(t, memory, first.Default, profileKeyOne, mustAs[*policyregistry.ServingRelease](t, memory.object(t, policyregistry.ServingReleases, first.Default.Release)).Policy)
	memory.states[policyregistry.TargetStable] = storedActivateFixture(t, memory, policyregistry.ServingStateSnapshot{}, first, servingEpoch)
	admission := policyregistry.ServingAdmission{Store: memory}
	clock := func(context.Context) (time.Time, error) { return servingEpoch, nil }

	served, err := admission.Decide(context.Background(), policyregistry.SerializedAdmission{Projection: policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: profileKeyOne, AssignmentGeneration: 1}, Clock: clock})
	require.NoError(t, err)
	assert.Equal(t, profileKeyOne, served.ProfileKey)
	require.NotNil(t, served.Selection.Profile, "a served profile is admitted with its exact profile revision")

	_, err = admission.Decide(context.Background(), policyregistry.SerializedAdmission{Projection: policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: profileKeyTwo, AssignmentGeneration: 1}, Clock: clock})
	require.ErrorIs(t, err, policyregistry.ErrAssignedProfileUnserved, "an unserved profile is a typed refusal, never the default lane")
}
