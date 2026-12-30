package policyregistry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/policyregistry"
)

func testBenchmarkProfile(t *testing.T, store *servingMemoryStore, rosterProposal policyregistry.DeploymentProposalV2, rosterSet policyregistry.SelectionSetV4, pinnedAt time.Time) {
	t.Helper()
	ctx := t.Context()
	snapshot, err := store.ReadServingState(ctx, rosterSet.Target)
	require.NoError(t, err)
	t.Cleanup(func() { store.states[rosterSet.Target] = snapshot })
	captured, err := policyregistry.ReadBenchmarkPin(ctx, store, "current", pinnedAt)
	require.NoError(t, err)
	require.Equal(t, rosterProposal.SelectionSet, captured.Activation.SelectionSet)
	profilePinProjection := policyregistry.AdmissionProjection{Target: rosterSet.Target, ProfileKey: profileKeyOne, AssignmentGeneration: 1}
	withoutProfile := rosterSet
	withoutProfile.Profiles = map[string]policyregistry.PolicyObject{}
	profileRemoval := rosterProposal
	profileRemoval.RequestID = "synthetic-profile-removal"
	profileRemoval.Scope = policyregistry.ChangeFull
	profileRemoval.SelectionSet = store.publishArtifact(t, policyregistry.ServingSelectionSet, withoutProfile)
	profileRemoval.PreviousSelectionSet = &rosterProposal.SelectionSet
	dropped, err := policyregistry.NextServingActivation(snapshot, servingPayload(t, profileRemoval), store.publishArtifact(t, policyregistry.ServingProposal, profileRemoval), testRegistryRoot, "test-operator", pinnedAt)
	require.NoError(t, err)
	dropped.Snapshot.Generation++
	store.states[profileRemoval.Target] = dropped.Snapshot
	retained, err := policyregistry.ReadBenchmarkPin(ctx, store, captured.Activation.ID, pinnedAt)
	require.NoError(t, err)
	require.Equal(t, rosterSet.Profiles[profileKeyOne], retained.SelectionSet.Profiles[profileKeyOne])
	_, err = policyregistry.ReadBenchmarkPin(ctx, store, captured.Activation.ID, pinnedAt.Add(24*time.Hour))
	require.ErrorContains(t, err, "benchmark activation unavailable")
	live := policyregistry.ServingAdmission{Store: store}
	request := policyregistry.SerializedAdmission{
		Projection: profilePinProjection,
		Clock:      func(context.Context) (time.Time, error) { return pinnedAt, nil },
	}
	_, err = live.Decide(ctx, request)
	require.ErrorIs(t, err, policyregistry.ErrAssignedProfileUnserved)
	benchmark := retained.Admission(live.Decide)
	pinned, err := benchmark(ctx, request)
	require.NoError(t, err)
	require.Equal(t, captured.Activation.ID, pinned.ActivationID)
	require.Equal(t, rosterProposal.SelectionSet, pinned.Selection.Binding)
	require.Equal(t, profileKeyOne, pinned.ProfileKey)
	require.Equal(t, &rosterProposal.SelectionSet, pinned.Selection.Profile)
	request.Projection.ProfileKey = "10000000-0000-4000-8000-000000000009"
	_, err = benchmark(ctx, request)
	require.ErrorIs(t, err, policyregistry.ErrAssignedProfileUnserved)
	request.Projection = profilePinProjection
	request.Projection.Target = policyregistry.TargetStable
	_, err = benchmark(ctx, request)
	require.ErrorContains(t, err, "benchmark requires internal admission")
}
