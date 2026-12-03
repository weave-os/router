package policyregistry_test

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
)

func TestExactRollbackRestoresProfileInventoryAndRetainsSessions(t *testing.T) {
	ctx := context.Background()
	store, controller, initialSet := controllerFixture(t)
	initialProposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, initialSet, servingEpoch)
	initialRef := store.publishArtifact(t, policyregistry.ServingProposal, initialProposal)
	initial, err := controller.Activate(ctx, initialRef, "workflow")
	require.NoError(t, err)

	profileSet := initialSet
	profileSet.Profiles = maps.Clone(initialSet.Profiles)
	profileSet.Profiles[profileKeyOne] = initialSet.DefaultPolicy
	store.publishArtifact(t, policyregistry.ServingSelectionSet, profileSet)
	profileProposal := storedProposal(t, store, initial.Snapshot, profileSet, servingEpoch)
	profileProposal.Scope = policyregistry.ChangeProfile
	profileProposal.ProfileKey = profileKeyOne
	profileRef := store.publishArtifact(t, policyregistry.ServingProposal, profileProposal)
	forward, err := controller.Activate(ctx, profileRef, "workflow")
	require.NoError(t, err)

	selectionSets := storedViews(t, store, initialProposal.SelectionSet, profileProposal.SelectionSet)
	projection := policyregistry.AdmissionProjection{Target: initialSet.Target, ProfileKey: profileKeyOne, AssignmentGeneration: 1}
	session, err := policyregistry.SelectSessionRelease(nil, projection, forward.Snapshot, selectionSets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)

	rollbackProposal := storedProposal(t, store, forward.Snapshot, initialSet, servingEpoch)
	forwardRemovalRef := store.publishArtifact(t, policyregistry.ServingProposal, rollbackProposal)
	_, err = controller.Prepare(ctx, forwardRemovalRef)
	require.ErrorContains(t, err, "registered profile keys cannot be removed")
	_, err = controller.Activate(ctx, forwardRemovalRef, "workflow")
	require.ErrorContains(t, err, "registered profile keys cannot be removed")

	rollbackProposal.Scope = policyregistry.ChangeRollback
	rollbackRef := store.publishArtifact(t, policyregistry.ServingProposal, rollbackProposal)
	prepared, err := controller.Prepare(ctx, rollbackRef)
	require.NoError(t, err)
	require.True(t, prepared.Prepared)
	require.Equal(t, forward.Snapshot, store.states[initialSet.Target])
	// apply, not a rollback verb, commits the rollback-scoped proposal.
	rollback, err := controller.Activate(ctx, rollbackRef, "workflow")
	require.NoError(t, err)
	require.Equal(t, initialProposal.SelectionSet, rollback.Activation.SelectionSet)
	require.Equal(t, forward.Activation.SelectionSet, *rollbackProposal.PreviousSelectionSet)
	require.NotNil(t, rollback.Snapshot.State.Activations[forward.Activation.ID].SupersededAt)
	require.NotEqual(t, initial.Activation.ID, rollback.Activation.ID)
	require.NotEqual(t, forward.Activation.ID, rollback.Activation.ID)
	require.Greater(t, rollback.Snapshot.Generation, forward.Snapshot.Generation)
	require.Greater(t, forward.Snapshot.Generation, initial.Snapshot.Generation)
	require.Empty(t, rollbackProposal.WithdrawActivations)

	retained, err := policyregistry.SelectSessionRelease(&session, projection, rollback.Snapshot, selectionSets, testRegistryRoot, servingEpoch.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, session.ActivationID, retained.ActivationID)
	require.Equal(t, session.Selection, retained.Selection)
	_, err = policyregistry.SelectSessionRelease(nil, projection, rollback.Snapshot, selectionSets, testRegistryRoot, servingEpoch.Add(time.Minute))
	require.ErrorIs(t, err, policyregistry.ErrAssignedProfileUnserved)
	fresh, err := policyregistry.SelectSessionRelease(nil, policyregistry.AdmissionProjection{Target: initialSet.Target}, rollback.Snapshot, selectionSets, testRegistryRoot, servingEpoch.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, rollback.Activation.ID, fresh.ActivationID)

	retry, err := controller.Activate(ctx, profileRef, "workflow")
	require.NoError(t, err)
	require.True(t, retry.Replayed)
	require.Equal(t, policyregistry.ActivationSuperseded, retry.Outcome)
	require.Equal(t, rollback.Snapshot, store.states[initialSet.Target])
}

func TestExactRollbackRejectsUnservedSetEvenWithHistoricalSource(t *testing.T) {
	ctx := context.Background()
	store, controller, selectionSet := controllerFixture(t)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, selectionSet, servingEpoch)
	initial, err := controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, proposal), "workflow")
	require.NoError(t, err)
	selectionSet.Profiles[profileKeyOne] = selectionSet.DefaultPolicy
	store.publishArtifact(t, policyregistry.ServingSelectionSet, selectionSet)
	proposal = storedProposal(t, store, initial.Snapshot, selectionSet, servingEpoch)
	proposal.Scope = policyregistry.ChangeRollback
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	_, err = controller.Prepare(ctx, ref)
	require.ErrorContains(t, err, "selection set previously activated on the same target")
	_, err = controller.Activate(ctx, ref, "workflow")
	require.ErrorContains(t, err, "selection set previously activated on the same target")
	require.Equal(t, initial.Snapshot, store.states[selectionSet.Target])
}

func TestExactRollbackCannotBootstrapAndPreservesValidationAndCAS(t *testing.T) {
	ctx := context.Background()
	store, controller, selectionSet := controllerFixture(t)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, selectionSet, servingEpoch)
	proposal.Scope = policyregistry.ChangeRollback
	require.ErrorContains(t, proposal.Validate(testRegistryRoot), "existing target activation")
	proposal.Scope = policyregistry.ChangeFull
	initial, err := controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, proposal), "workflow")
	require.NoError(t, err)
	proposal = storedProposal(t, store, initial.Snapshot, selectionSet, servingEpoch)
	proposal.Scope = policyregistry.ChangeRollback
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	store.casErr = policyregistry.ErrConflict
	_, err = controller.Activate(ctx, ref, "workflow")
	require.ErrorIs(t, err, policyregistry.ErrConflict)
	store.casErr = nil
	delete(store.artifacts, artifactRef("binding-attestation"))
	_, err = controller.Prepare(ctx, ref)
	require.ErrorContains(t, err, "verify physical revision attestation")
	_, err = controller.Activate(ctx, ref, "workflow")
	require.ErrorContains(t, err, "verify physical revision attestation")
	require.Equal(t, initial.Snapshot, store.states[selectionSet.Target])
	store.readErr = errors.New("registry unavailable")
	_, err = controller.Prepare(ctx, ref)
	require.ErrorIs(t, err, store.readErr)
}

func TestExactRollbackBindsHistoricalGenerationAndSource(t *testing.T) {
	for _, mismatch := range []string{"generation", "source", "target"} {
		t.Run(mismatch, func(t *testing.T) {
			ctx := context.Background()
			store, controller, selectionSet := controllerFixture(t)
			initialProposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, selectionSet, servingEpoch)
			initial, err := controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, initialProposal), "workflow")
			require.NoError(t, err)
			proposal := storedProposal(t, store, initial.Snapshot, selectionSet, servingEpoch)
			proposal.Scope = policyregistry.ChangeRollback
			expectedError := "selection set previously activated on the same target"
			switch mismatch {
			case "generation":
				proposal.SelectionSet.Generation++
				store.putRaw(proposal.SelectionSet, servingPayload(t, selectionSet))
			case "source":
				candidate := fixtureCandidate()
				candidate.Provenance.RouterRevision = "4444444444444444444444444444444444444444"
				proposal.SourceCandidate = store.publishArtifact(t, policyregistry.ServingCandidate, candidate)
				expectedError = "exact selected source composition"
			case "target":
				proposal.Target = policyregistry.TargetStaging
				expectedError = "targets differ"
			}
			require.ErrorContains(t, controller.ValidateProposal(ctx, proposal), expectedError)
			require.Equal(t, initial.Snapshot, store.states[selectionSet.Target])
		})
	}
}

// retiredHistorySnapshot seeds a target whose only activation names a selection set in the retired
// router_serving/v1 layout, which this build no longer decodes.
func retiredHistorySnapshot(t *testing.T, store *servingMemoryStore, target policyregistry.ServingTarget) policyregistry.ServingStateSnapshot {
	t.Helper()
	retired := func(kind, label string) policyregistry.ObjectRef {
		digest := policyregistry.Digest([]byte(label))
		return policyregistry.ObjectRef{URI: testRegistryRoot + "/router_serving/v1/" + kind + "/sha256/" + digest + ".json", SHA256: digest, Generation: 1}
	}
	id := uuid.NewString()
	state := policyregistry.ServingControlState{SchemaVersion: policyregistry.ServingControlStateV1, Target: target, CurrentActivationID: id, Sequence: 1, Activations: map[string]policyregistry.Activation{id: {ID: id, Sequence: 1, SelectionSet: retired("selection_sets", "retired-set"), ActivatedAt: servingEpoch, Proposal: retired("proposals", "retired-proposal"), RequestID: "legacy-run:lane-0", Actor: "legacy-operator", WorkflowActor: "legacy-workflow"}}}
	require.NoError(t, state.Validate(testRegistryRoot, target), "retained history keeps validating after its schema retires")
	snapshot := policyregistry.ServingStateSnapshot{State: state, Generation: 1}
	store.states[target] = snapshot
	return snapshot
}

func TestRetiredSelectionSetHistoryCannotServeButCanBeWithdrawn(t *testing.T) {
	ctx := context.Background()
	store, controller, set := controllerFixture(t)
	legacy := retiredHistorySnapshot(t, store, set.Target)
	legacyID := legacy.State.CurrentActivationID
	legacyActivation := legacy.State.Activations[legacyID]
	_, err := policyregistry.ServingAdmission{Store: store}.Decide(ctx, policyregistry.SerializedAdmission{Projection: policyregistry.AdmissionProjection{Target: set.Target}, Clock: func(context.Context) (time.Time, error) { return servingEpoch, nil }})
	require.ErrorIs(t, err, policyregistry.ErrUnsupportedServingSchema)
	_, err = controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, storedProposal(t, store, legacy, set, servingEpoch)), "workflow")
	require.ErrorIs(t, err, policyregistry.ErrUnsupportedServingSchema, "a retired incumbent is never read as a promotion base")

	delete(store.states, set.Target)
	bootstrap, err := controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)), "workflow")
	require.NoError(t, err)
	current := bootstrap.Activation
	current.Sequence = 2
	superseded := current.ActivatedAt
	legacyActivation.ActivatedAt, legacyActivation.SupersededAt = superseded.Add(-time.Hour), &superseded
	state := policyregistry.ServingControlState{SchemaVersion: policyregistry.ServingControlStateV1, Target: set.Target, CurrentActivationID: current.ID, Sequence: 2, Activations: map[string]policyregistry.Activation{legacyID: legacyActivation, current.ID: current}}
	require.NoError(t, state.Validate(testRegistryRoot, set.Target))
	mixed := policyregistry.ServingStateSnapshot{State: state, Generation: bootstrap.Snapshot.Generation + 1}
	store.states[set.Target] = mixed

	rollback := storedProposal(t, store, mixed, set, servingEpoch)
	rollback.Scope = policyregistry.ChangeRollback
	rollback.SelectionSet = legacyActivation.SelectionSet
	_, err = controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, rollback), "workflow")
	require.ErrorIs(t, err, policyregistry.ErrSelectionSetLayoutFloor)

	clock := func(context.Context) (time.Time, error) { return superseded, nil }
	pinned := policyregistry.SessionReleaseBinding{Target: set.Target, ActivationID: legacyID, Selection: policyregistry.ServingSelection{Release: artifactRef("retired-release"), Binding: legacyActivation.SelectionSet}, BindingGeneration: 1, CreatedAt: superseded.Add(-time.Minute), LastAdmittedAt: superseded.Add(-time.Minute)}
	rebound, err := policyregistry.ServingAdmission{Store: store}.Decide(ctx, policyregistry.SerializedAdmission{Projection: policyregistry.AdmissionProjection{Target: set.Target}, Previous: &pinned, Clock: clock})
	require.NoError(t, err, "a conversation pinned to retired history rebinds instead of failing admission")
	require.Equal(t, current.ID, rebound.ActivationID)
	require.Equal(t, int64(2), rebound.BindingGeneration)

	withdrawal := storedProposal(t, store, mixed, variantSet(t, store, set, "worker-0002"), servingEpoch)
	withdrawal.WithdrawActivations = []string{legacyID}
	withdrawn, err := controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, withdrawal), "workflow")
	require.NoError(t, err, "a withdrawal skips retired history when it looks for a known-good source")
	require.NotNil(t, withdrawn.Snapshot.State.Activations[legacyID].WithdrawnAt)
}
