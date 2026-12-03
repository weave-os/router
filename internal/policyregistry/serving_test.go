package policyregistry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/rosterdata"
	"weave-os/router/internal/subscriptions/entitlement"
)

const profileKeyOne = "10000000-0000-4000-8000-000000000001"
const profileKeyTwo = "10000000-0000-4000-8000-000000000002"

var servingEpoch = time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)

func artifactRef(label string) policyregistry.ObjectRef {
	return policyregistry.ObjectRef{URI: testRegistryRoot + "/fixtures/" + label, SHA256: policyregistry.Digest([]byte(label)), Generation: 1}
}

func servingPayload(t *testing.T, manifest policyregistry.ServingManifest) []byte {
	t.Helper()
	payload, err := policyregistry.CanonicalBytes(manifest)
	require.NoError(t, err)
	return payload
}

// driftedPayload re-encodes canonical manifest bytes the way the drifted registry objects
// were written: a non-Go producer emitted semantically identical JSON with sorted object
// keys instead of Go struct order, plus a trailing newline.
func driftedPayload(t *testing.T, canonical []byte) []byte {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(canonical, &decoded))
	payload, err := json.Marshal(decoded)
	require.NoError(t, err)
	return append(payload, '\n')
}

// fixtureProposal proposes the fixture set; the proposed set is not stored, since transition
// tests never read it.
func fixtureProposal(t *testing.T, snapshot policyregistry.ServingStateSnapshot, set policyregistry.SelectionSetV4, now time.Time) policyregistry.DeploymentProposalV2 {
	t.Helper()
	proposal := policyregistry.DeploymentProposalV2{SchemaVersion: policyregistry.ServingProposalV2, Target: set.Target, SelectionSet: selectionSetRef(t, set), SourceCandidate: set.Code.Candidate, Scope: policyregistry.ChangeFull, Actor: "test-operator", Reason: "release validation", RequestID: uuid.NewString(), CreatedAt: now, Evidence: []policyregistry.ObjectRef{artifactRef("evidence")}, WithdrawActivations: []string{}}
	if snapshot.Generation > 0 {
		previous := snapshot.State.Activations[snapshot.State.CurrentActivationID].SelectionSet
		proposal.PreviousSelectionSet = &previous
	}
	return proposal
}

// proposalRef addresses a proposal where every new one is published.
func proposalRef(t *testing.T, proposal policyregistry.DeploymentProposalV2) policyregistry.ObjectRef {
	t.Helper()
	return artifactStoredRef(servingPayload(t, proposal))
}

func activateFixture(t *testing.T, snapshot policyregistry.ServingStateSnapshot, set policyregistry.SelectionSetV4, now time.Time, withdraw ...string) (policyregistry.ServingStateSnapshot, policyregistry.DeploymentProposalV2) {
	t.Helper()
	proposal := fixtureProposal(t, snapshot, set, now)
	proposal.WithdrawActivations = withdraw
	activated, err := policyregistry.NextServingActivation(snapshot, servingPayload(t, proposal), proposalRef(t, proposal), testRegistryRoot, "test-workflow", now)
	require.NoError(t, err)
	activated.Snapshot.Generation++
	return activated.Snapshot, proposal
}

// storedProposal publishes the set into artifacts/, which the activation layout floor requires.
func storedProposal(t *testing.T, store *servingMemoryStore, snapshot policyregistry.ServingStateSnapshot, set policyregistry.SelectionSetV4, now time.Time) policyregistry.DeploymentProposalV2 {
	t.Helper()
	proposal := fixtureProposal(t, snapshot, set, now)
	proposal.SelectionSet = store.publishArtifact(t, policyregistry.ServingSelectionSet, set)
	return proposal
}

// variantSet is a successor set that differs from its predecessor only in the shared Router
// revision, so consecutive activations bind distinct selection sets.
func variantSet(t *testing.T, store *servingMemoryStore, set policyregistry.SelectionSetV4, name string) policyregistry.SelectionSetV4 {
	t.Helper()
	next := set
	next.Code.Router.Name = name
	next.Code.Router.URL = "https://" + name + ".example"
	store.publishArtifact(t, policyregistry.ServingSelectionSet, next)
	return next
}

// storedActivateFixture records an activation whose objects the controller can read back, which
// history validation and admission both need.
func storedActivateFixture(t *testing.T, store *servingMemoryStore, snapshot policyregistry.ServingStateSnapshot, set policyregistry.SelectionSetV4, now time.Time) policyregistry.ServingStateSnapshot {
	t.Helper()
	proposal := storedProposal(t, store, snapshot, set, now)
	activated, err := policyregistry.NextServingActivation(snapshot, servingPayload(t, proposal), store.publishArtifact(t, policyregistry.ServingProposal, proposal), testRegistryRoot, "test-workflow", now)
	require.NoError(t, err)
	activated.Snapshot.Generation++
	return activated.Snapshot
}

// storedViews projects stored selection sets for admission, keyed as activations declare them.
func storedViews(t *testing.T, store *servingMemoryStore, refs ...policyregistry.ObjectRef) map[string]policyregistry.SelectionSetView {
	t.Helper()
	views := make(map[string]policyregistry.SelectionSetView, len(refs))
	for _, ref := range refs {
		set := mustAs[*policyregistry.SelectionSetV4](t, store.object(t, policyregistry.ServingSelectionSet, ref))
		views[ref.SHA256] = set.View(ref)
	}
	return views
}

func TestServingContractsRejectMutableTargetsAndReferences(t *testing.T) {
	for _, target := range []policyregistry.ServingTarget{"beta", "stable", "prod/stable/beta", "staging/weave-internal", "../stable"} {
		_, err := target.Environment()
		require.Error(t, err)
	}
	for target, environment := range map[policyregistry.ServingTarget]policyregistry.Environment{policyregistry.TargetStaging: policyregistry.EnvironmentStaging, policyregistry.TargetStable: policyregistry.EnvironmentProd, policyregistry.TargetInternal: policyregistry.EnvironmentProd, policyregistry.TargetBeta: policyregistry.EnvironmentProd} {
		actual, err := target.Environment()
		require.NoError(t, err)
		assert.Equal(t, environment, actual)
	}
	ref := artifactStoredRef([]byte("candidate"))
	require.NoError(t, policyregistry.ValidateServingRef(ref, testRegistryRoot, policyregistry.ServingCandidate))
	retired := ref
	retired.URI = testRegistryRoot + "/router_serving/v1/releases/sha256/" + ref.SHA256 + ".json"
	require.Error(t, policyregistry.ValidateServingRef(retired, testRegistryRoot, policyregistry.ServingCandidate))
	ref.Generation = 0
	assert.Error(t, policyregistry.ValidateServingRef(ref, testRegistryRoot, policyregistry.ServingCandidate))
}

func TestServingDecoderRejectsUnknownFieldsSchemaAndTrailingValues(t *testing.T) {
	set := fixtureSet("one")
	payload, err := policyregistry.CanonicalBytes(set)
	require.NoError(t, err)
	for _, invalid := range [][]byte{[]byte(strings.Replace(string(payload), `"schema_version":`, `"unknown":true,"schema_version":`, 1)), []byte(strings.Replace(string(payload), string(policyregistry.ServingSelectionSetV4), "future_v2", 1)), append(append([]byte(nil), payload...), []byte(`{}`)...)} {
		_, err := policyregistry.DecodeServingManifest(invalid, testRegistryRoot, policyregistry.ServingSelectionSet)
		require.Error(t, err)
	}
	set.Profiles = nil
	assert.Error(t, set.Validate(testRegistryRoot))
}

func TestServingDecoderAcceptsAnyValidEncodingButNotSemanticDrift(t *testing.T) {
	set := fixtureSet("drifted")
	canonical := servingPayload(t, set)
	drifted := driftedPayload(t, canonical)
	require.NotEqual(t, canonical, drifted)

	for _, payload := range [][]byte{canonical, drifted, append([]byte("  \n"), canonical...)} {
		manifest, err := policyregistry.DecodeServingManifest(payload, testRegistryRoot, policyregistry.ServingSelectionSet)
		require.NoError(t, err)
		require.Equal(t, &set, manifest)
	}

	invalid := bytes.Replace(drifted, []byte(string(policyregistry.ServingSelectionSetV4)), []byte("future_v2"), 1)
	_, err := policyregistry.DecodeServingManifest(invalid, testRegistryRoot, policyregistry.ServingSelectionSet)
	require.Error(t, err, "encoding freedom does not extend to schema")

	invalid = bytes.Replace(drifted, []byte(`"schema_version":`), []byte(`"unknown":true,"schema_version":`), 1)
	_, err = policyregistry.DecodeServingManifest(invalid, testRegistryRoot, policyregistry.ServingSelectionSet)
	require.Error(t, err)
}

func TestActivationBindsStoredProposalPayloadDigest(t *testing.T) {
	set := fixtureSet("one")
	proposal := fixtureProposal(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	drifted := driftedPayload(t, servingPayload(t, proposal))
	ref := artifactStoredRef(drifted)
	transition, err := policyregistry.NextServingActivation(policyregistry.ServingStateSnapshot{}, drifted, ref, testRegistryRoot, "workflow", servingEpoch)
	require.NoError(t, err)
	require.Equal(t, proposal.RequestID, transition.Activation.RequestID)
	require.Equal(t, ref, transition.Activation.Proposal)

	mismatched := artifactStoredRef(servingPayload(t, proposal))
	_, err = policyregistry.NextServingActivation(policyregistry.ServingStateSnapshot{}, drifted, mismatched, testRegistryRoot, "workflow", servingEpoch)
	require.ErrorContains(t, err, "digest", "replay is keyed on the recorded proposal ref, so its digest must match the activated bytes")
}

// The layout floor is decided by the proposed selection set's layout alone: identical proposals
// differing only in where the set is stored are rejected and accepted respectively.
func TestNextServingActivationFloorsSelectionSetsOutsideTheArtifactsLayout(t *testing.T) {
	set := fixtureSet("one")
	proposal := fixtureProposal(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	proposal.SelectionSet = policyregistry.ObjectRef{URI: testRegistryRoot + "/router_serving/v1/selection_sets/sha256/" + proposal.SelectionSet.SHA256 + ".json", SHA256: proposal.SelectionSet.SHA256, Generation: 1}
	_, err := policyregistry.NextServingActivation(policyregistry.ServingStateSnapshot{}, servingPayload(t, proposal), proposalRef(t, proposal), testRegistryRoot, "workflow", servingEpoch)
	require.ErrorIs(t, err, policyregistry.ErrSelectionSetLayoutFloor)
	require.ErrorContains(t, err, proposal.SelectionSet.SHA256)

	proposal.SelectionSet = artifactStoredRef(servingPayload(t, set))
	transition, err := policyregistry.NextServingActivation(policyregistry.ServingStateSnapshot{}, servingPayload(t, proposal), proposalRef(t, proposal), testRegistryRoot, "workflow", servingEpoch)
	require.NoError(t, err)
	require.Equal(t, proposal.SelectionSet, transition.Activation.SelectionSet)
}

func TestServingStoreReadsDriftedObjectsThroughControllerPaths(t *testing.T) {
	ctx := context.Background()
	store, _, initialSet := controllerFixture(t)
	driftedSet := driftedPayload(t, servingPayload(t, initialSet))
	setRef := artifactStoredRef(driftedSet)
	store.putRaw(setRef, driftedSet)

	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, initialSet, servingEpoch)
	proposal.SelectionSet = setRef
	driftedProposal := driftedPayload(t, servingPayload(t, proposal))
	driftedRef := artifactStoredRef(driftedProposal)
	store.putRaw(driftedRef, driftedProposal)

	controller := permissiveController(t, store)
	preparation, err := controller.Prepare(ctx, driftedRef)
	require.NoError(t, err)
	require.True(t, preparation.Prepared)
}

func TestControllerVerifiesOnlyTheProposalDigestOnRead(t *testing.T) {
	ctx := context.Background()
	store, _, set := controllerFixture(t)
	controller := permissiveController(t, store)

	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	payload := servingPayload(t, proposal)
	mislabeled := artifactStoredRef(append(append([]byte(nil), payload...), '\n'))
	store.putRaw(mislabeled, payload)
	_, err := controller.Prepare(ctx, mislabeled)
	require.ErrorContains(t, err, "digest")
	_, err = controller.Activate(ctx, mislabeled, "workflow")
	require.ErrorContains(t, err, "digest")
	require.Empty(t, store.states)

	relabeledSet := artifactStoredRef([]byte("relabeled"))
	store.putRaw(relabeledSet, servingPayload(t, set))
	proposal.SelectionSet = relabeledSet
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	preparation, err := controller.Prepare(ctx, ref)
	require.NoError(t, err, "traversal reads trust the generation-pinned reference")
	require.True(t, preparation.Prepared)
}

func TestActivationIncarnationsNeverResetEarlierRetirement(t *testing.T) {
	firstSet, secondSet := fixtureSet("one"), fixtureSet("two")
	first, firstProposal := activateFixture(t, policyregistry.ServingStateSnapshot{}, firstSet, servingEpoch)
	second, _ := activateFixture(t, first, secondSet, servingEpoch.Add(time.Hour))
	third, _ := activateFixture(t, second, firstSet, servingEpoch.Add(2*time.Hour))
	firstID, thirdID := first.State.CurrentActivationID, third.State.CurrentActivationID
	assert.NotEqual(t, firstID, thirdID)
	assert.Equal(t, third.State.Activations[firstID].SelectionSet, third.State.Activations[thirdID].SelectionSet)
	assert.Equal(t, servingEpoch.Add(time.Hour), *third.State.Activations[firstID].SupersededAt)
	assert.Nil(t, first.State.Activations[firstID].SupersededAt, "pure transition must not mutate the input snapshot")
	assert.Equal(t, int64(3), third.State.Sequence)
	retry, err := policyregistry.NextServingActivation(third, servingPayload(t, firstProposal), proposalRef(t, firstProposal), testRegistryRoot, "retry-workflow", servingEpoch.Add(3*time.Hour))
	require.NoError(t, err)
	assert.True(t, retry.Replayed)
	assert.Equal(t, policyregistry.ActivationSuperseded, retry.Outcome)
	assert.Equal(t, firstID, retry.Activation.ID)
	assert.Equal(t, thirdID, retry.Snapshot.State.CurrentActivationID)
}

func TestActivationRejectsStalePreview(t *testing.T) {
	set := fixtureSet("one")
	first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	stale := fixtureProposal(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	_, err := policyregistry.NextServingActivation(first, servingPayload(t, stale), proposalRef(t, stale), testRegistryRoot, "workflow", servingEpoch)
	require.ErrorIs(t, err, policyregistry.ErrConflict)
}

func TestActivationReplayIsKeyedOnProposalRefNotRequestID(t *testing.T) {
	set := fixtureSet("one")
	first, firstProposal := activateFixture(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	firstID := first.State.CurrentActivationID

	secondProposal := fixtureProposal(t, first, fixtureSet("two"), servingEpoch.Add(time.Hour))
	secondProposal.RequestID = firstProposal.RequestID
	secondRef := proposalRef(t, secondProposal)
	second, err := policyregistry.NextServingActivation(first, servingPayload(t, secondProposal), secondRef, testRegistryRoot, "workflow", servingEpoch.Add(time.Hour))
	require.NoError(t, err, "a different proposal sharing a request ID is a second activation, not a conflict")
	require.False(t, second.Replayed)
	require.NotEqual(t, firstID, second.Activation.ID)
	require.Equal(t, int64(2), second.Activation.Sequence)
	require.Equal(t, firstProposal.RequestID, second.Activation.RequestID)
	require.Equal(t, firstProposal.RequestID, second.Snapshot.State.Activations[firstID].RequestID)
	require.NoError(t, second.Snapshot.State.Validate(testRegistryRoot, set.Target), "shared request IDs are audit metadata, not a state invariant")

	second.Snapshot.Generation++
	replay, err := policyregistry.NextServingActivation(second.Snapshot, servingPayload(t, secondProposal), secondRef, testRegistryRoot, "retry-workflow", servingEpoch.Add(2*time.Hour))
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	require.Equal(t, second.Activation.ID, replay.Activation.ID)
	require.Equal(t, policyregistry.ActivationCurrent, replay.Outcome)
	require.Equal(t, second.Snapshot, replay.Snapshot, "replay must not build a new transition")
}

func TestServingRequestIDIsAnyNonEmptyBoundedString(t *testing.T) {
	set := fixtureSet("one")
	for _, requestID := range []string{"run-123456789:lane-0", "a", strings.Repeat("x", policyregistry.MaxServingRequestIDLength)} {
		proposal := fixtureProposal(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
		proposal.RequestID = requestID
		require.NoError(t, proposal.Validate(testRegistryRoot))
		activated, err := policyregistry.NextServingActivation(policyregistry.ServingStateSnapshot{}, servingPayload(t, proposal), proposalRef(t, proposal), testRegistryRoot, "workflow", servingEpoch)
		require.NoError(t, err)
		require.Equal(t, requestID, activated.Activation.RequestID)
		require.NoError(t, activated.Snapshot.State.Validate(testRegistryRoot, set.Target))
	}
	for _, requestID := range []string{"", "   ", strings.Repeat("x", policyregistry.MaxServingRequestIDLength+1)} {
		proposal := fixtureProposal(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
		proposal.RequestID = requestID
		require.ErrorContains(t, proposal.Validate(testRegistryRoot), "request ID")
		activated, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
		current := activated.State.Activations[activated.State.CurrentActivationID]
		current.RequestID = requestID
		activated.State.Activations[current.ID] = current
		require.ErrorContains(t, activated.State.Validate(testRegistryRoot, set.Target), "request identity")
	}
}

func TestSessionReleaseIdleBoundary(t *testing.T) {
	firstSet, secondSet := fixtureSet("one"), fixtureSet("two")
	first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, firstSet, servingEpoch)
	second, _ := activateFixture(t, first, secondSet, servingEpoch.Add(time.Minute))
	sets := map[string]policyregistry.SelectionSetView{selectionSetRef(t, firstSet).SHA256: selectionSetView(t, firstSet), selectionSetRef(t, secondSet).SHA256: selectionSetView(t, secondSet)}
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
	initial, err := policyregistry.SelectSessionRelease(nil, projection, first, sets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)
	initial.RoutingModel = router.ModelQwen
	for _, tc := range []struct {
		name          string
		now           time.Time
		lastAdmission time.Time
		retained      bool
	}{
		{"before_idle", servingEpoch.Add(time.Hour - time.Nanosecond), servingEpoch, true},
		{"at_idle", servingEpoch.Add(time.Hour), servingEpoch, false},
		{"active_long_after_supersession", servingEpoch.Add(30 * 24 * time.Hour), servingEpoch.Add(30*24*time.Hour - 59*time.Minute), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := initial
			previous.LastAdmittedAt = tc.lastAdmission
			admitted, err := policyregistry.SelectSessionRelease(&previous, projection, second, sets, testRegistryRoot, tc.now)
			require.NoError(t, err)
			if tc.retained {
				assert.Equal(t, first.State.CurrentActivationID, admitted.ActivationID)
				assert.Equal(t, int64(1), admitted.BindingGeneration)
			} else {
				assert.Equal(t, second.State.CurrentActivationID, admitted.ActivationID)
				assert.Equal(t, int64(2), admitted.BindingGeneration)
			}
			assert.Equal(t, tc.now, admitted.LastAdmittedAt)
			assert.Equal(t, servingEpoch, admitted.CreatedAt)
			assert.Equal(t, router.ModelQwen, admitted.RoutingModel, "same-target release replacement preserves the classifier selection")
		})
	}
}

func TestEmergencyWithdrawalRebindsNextAdmissionButDoesNotMutateInFlight(t *testing.T) {
	set := fixtureSet("one")
	first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	sets := map[string]policyregistry.SelectionSetView{selectionSetRef(t, set).SHA256: selectionSetView(t, set)}
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
	inFlight, err := policyregistry.SelectSessionRelease(nil, projection, first, sets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)
	rollback, _ := activateFixture(t, first, set, servingEpoch.Add(time.Minute), first.State.CurrentActivationID)
	next, err := policyregistry.SelectSessionRelease(&inFlight, projection, rollback, sets, testRegistryRoot, servingEpoch.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, first.State.CurrentActivationID, inFlight.ActivationID)
	assert.Equal(t, rollback.State.CurrentActivationID, next.ActivationID)
	assert.Equal(t, inFlight.Selection, next.Selection)
	assert.Equal(t, int64(2), next.BindingGeneration)
	assert.Equal(t, rollback.State.CurrentActivationID, rollback.State.Activations[inFlight.ActivationID].ReplacementID)
}

func TestEmergencyWithdrawalPreservesSubscriberPlanAndProfile(t *testing.T) {
	for _, tc := range []struct {
		plan        entitlement.Plan
		profileKey  string
		profileName string
	}{
		{plan: entitlement.PlanMax, profileKey: "75018458-5306-5d29-9911-ec06c5376a9f", profileName: "max-default"},
		{plan: entitlement.PlanBoost},
	} {
		t.Run(string(tc.plan), func(t *testing.T) {
			previousSet, replacementSet := fixtureSet("old-worker"), fixtureSet("ready-worker")
			if tc.profileKey != "" {
				previousSet.Profiles[tc.profileKey] = fixturePolicy("old-profile-worker")
				replacementSet.Profiles[tc.profileKey] = fixturePolicy("ready-profile-worker")
			}
			first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, previousSet, servingEpoch)
			sets := map[string]policyregistry.SelectionSetView{
				selectionSetRef(t, previousSet).SHA256:    selectionSetView(t, previousSet),
				selectionSetRef(t, replacementSet).SHA256: selectionSetView(t, replacementSet),
			}
			projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: tc.profileKey, ProfileName: tc.profileName, Plan: tc.plan, EntitlementVersion: 3, EnrollmentGeneration: 2, AssignmentGeneration: 4}
			inFlight, err := policyregistry.SelectSessionRelease(nil, projection, first, sets, testRegistryRoot, servingEpoch)
			require.NoError(t, err)
			replacement, _ := activateFixture(t, first, replacementSet, servingEpoch.Add(time.Minute), first.State.CurrentActivationID)
			next, err := policyregistry.SelectSessionRelease(&inFlight, projection, replacement, sets, testRegistryRoot, servingEpoch.Add(2*time.Minute))
			require.NoError(t, err)
			assert.Equal(t, first.State.CurrentActivationID, inFlight.ActivationID)
			previousSelection := selectionSetView(t, previousSet).Default
			replacementSelection := selectionSetView(t, replacementSet).Default
			if tc.profileKey != "" {
				previousSelection = selectionSetView(t, previousSet).Profiles[tc.profileKey]
				replacementSelection = selectionSetView(t, replacementSet).Profiles[tc.profileKey]
			}
			assert.Equal(t, previousSelection, inFlight.Selection)
			assert.Equal(t, replacement.State.CurrentActivationID, next.ActivationID)
			assert.Equal(t, replacementSelection, next.Selection)
			assert.Equal(t, tc.profileKey, next.ProfileKey)
			assert.Equal(t, tc.profileName, next.ProfileName)
			assert.Equal(t, tc.plan, next.Plan)
			assert.Equal(t, int64(3), next.EntitlementVersion)
			assert.Equal(t, int64(2), next.EnrollmentGeneration)
			assert.Equal(t, int64(4), next.AssignmentGeneration)
			assert.Equal(t, int64(2), next.BindingGeneration)
			assert.Equal(t, servingEpoch, next.CreatedAt)
		})
	}
}

func TestProfileAssignmentsDoNotFallBackAndGenerationChangesRebind(t *testing.T) {
	set := fixtureSet("one")
	set.Profiles[profileKeyOne] = fixturePolicy("custom")
	first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	sets := map[string]policyregistry.SelectionSetView{selectionSetRef(t, set).SHA256: selectionSetView(t, set)}
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: profileKeyOne, AssignmentGeneration: 1}
	initial, err := policyregistry.SelectSessionRelease(nil, projection, first, sets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)
	assert.Equal(t, selectionSetView(t, set).Profiles[profileKeyOne], initial.Selection)
	projection.AssignmentGeneration++
	next, err := policyregistry.SelectSessionRelease(&initial, projection, first, sets, testRegistryRoot, servingEpoch.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(2), next.BindingGeneration)
	assert.Equal(t, profileKeyOne, next.ProfileKey)
	projection.ProfileKey = profileKeyTwo
	_, err = policyregistry.SelectSessionRelease(&initial, projection, first, sets, testRegistryRoot, servingEpoch.Add(time.Minute))
	require.ErrorIs(t, err, policyregistry.ErrAssignedProfileUnserved)
	initial.ActivationID = uuid.NewString()
	_, err = policyregistry.SelectSessionRelease(&initial, projection, first, sets, testRegistryRoot, servingEpoch.Add(time.Minute))
	require.ErrorContains(t, err, "unknown activation")
}

func TestLegacyBoostSessionRebindsToDefaultPolicy(t *testing.T) {
	oldSet := fixtureSet("old-boost-policy")
	oldSet.Profiles[entitlement.LegacyBoostProfileKey] = fixturePolicy("historical-boost-policy")
	oldActivation, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, oldSet, servingEpoch)
	defaultSet := fixtureSet("default-policy-after-boost-retirement")
	current, _ := activateFixture(t, oldActivation, defaultSet, servingEpoch.Add(time.Minute))
	sets := map[string]policyregistry.SelectionSetView{
		selectionSetRef(t, oldSet).SHA256:     selectionSetView(t, oldSet),
		selectionSetRef(t, defaultSet).SHA256: selectionSetView(t, defaultSet),
	}
	previous := policyregistry.SessionReleaseBinding{
		Target: policyregistry.TargetStable, ActivationID: oldActivation.State.CurrentActivationID,
		Selection:  selectionSetView(t, oldSet).Profiles[entitlement.LegacyBoostProfileKey],
		ProfileKey: entitlement.LegacyBoostProfileKey, ProfileName: "boost-default",
		Plan: entitlement.PlanBoost, EntitlementVersion: 8, BindingGeneration: 1,
		CreatedAt: servingEpoch, LastAdmittedAt: servingEpoch,
		RoutingModel: router.ModelQwen,
	}
	projection := policyregistry.AdmissionProjection{
		Target: policyregistry.TargetStable, Plan: entitlement.PlanBoost,
		EntitlementVersion: 8, AssignmentGeneration: 8,
	}
	admitted, err := policyregistry.SelectSessionRelease(&previous, projection, current, sets, testRegistryRoot, servingEpoch.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, current.State.CurrentActivationID, admitted.ActivationID)
	assert.Equal(t, selectionSetView(t, defaultSet).Default, admitted.Selection)
	assert.Empty(t, admitted.ProfileKey)
	assert.Empty(t, admitted.ProfileName)
	assert.Equal(t, entitlement.PlanBoost, admitted.Plan)
	assert.Equal(t, int64(8), admitted.EntitlementVersion)
	assert.Equal(t, int64(2), admitted.BindingGeneration)
	assert.Equal(t, router.ModelQwen, admitted.RoutingModel)

	stateNamespace := func(binding policyregistry.SessionReleaseBinding) string {
		identity, _ := requestcontext.ServingIdentityFromContext(policyregistry.WithServingAssertion(context.Background(), policyregistry.ServingAssertion{
			APIKeyID: "api-key",
			Scope: policyregistry.AdmissionScope{
				InstallationID: "installation", CredentialIdentity: "subject",
				ConversationDigest: [policyregistry.ConversationDigestLen]byte{1}, Persistent: true,
			},
			Admission: binding,
		}))
		return identity.StateNamespace
	}
	assert.NotEqual(t, stateNamespace(previous), stateNamespace(admitted))
}

func TestRoutingControlsChangeRebindsPinnedConversation(t *testing.T) {
	firstSet, secondSet := fixtureSet("one"), fixtureSet("two")
	firstSet.Profiles[profileKeyOne] = fixturePolicy("custom-one")
	secondSet.Profiles[profileKeyOne] = fixturePolicy("custom-two")
	first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, firstSet, servingEpoch)
	second, _ := activateFixture(t, first, secondSet, servingEpoch.Add(time.Minute))
	sets := map[string]policyregistry.SelectionSetView{selectionSetRef(t, firstSet).SHA256: selectionSetView(t, firstSet), selectionSetRef(t, secondSet).SHA256: selectionSetView(t, secondSet)}
	before := policyregistry.RoutingControlsDigest([]string{"claude-opus-5-5", "gpt-6-luna"}, nil, []string{"openai"}, nil)
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: profileKeyOne, AssignmentGeneration: 1, RoutingControlsDigest: before}
	initial, err := policyregistry.SelectSessionRelease(nil, projection, first, sets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)
	require.Equal(t, first.State.CurrentActivationID, initial.ActivationID)
	assert.Equal(t, before, initial.RoutingControlsDigest)
	now := servingEpoch.Add(2 * time.Minute)

	projection.RoutingControlsDigest = policyregistry.RoutingControlsDigest([]string{"gpt-6-luna", "claude-opus-5-5", "gpt-6-luna"}, nil, []string{"openai"}, nil)
	retained, err := policyregistry.SelectSessionRelease(&initial, projection, second, sets, testRegistryRoot, now)
	require.NoError(t, err)
	assert.Equal(t, initial.ActivationID, retained.ActivationID, "reordering the same controls must keep the pin")
	assert.Equal(t, initial.BindingGeneration, retained.BindingGeneration)

	after := policyregistry.RoutingControlsDigest([]string{"claude-opus-5-5", "gpt-6-luna", "claude-sonnet-5-5", "claude-haiku-5-5"}, nil, []string{"openai"}, nil)
	require.NotEqual(t, before, after)
	projection.RoutingControlsDigest = after
	rebound, err := policyregistry.SelectSessionRelease(&initial, projection, second, sets, testRegistryRoot, now)
	require.NoError(t, err)
	assert.Equal(t, second.State.CurrentActivationID, rebound.ActivationID)
	assert.Equal(t, selectionSetView(t, secondSet).Profiles[profileKeyOne], rebound.Selection)
	assert.Equal(t, initial.BindingGeneration+1, rebound.BindingGeneration)
	assert.Equal(t, after, rebound.RoutingControlsDigest)
	assert.Equal(t, initial.CreatedAt, rebound.CreatedAt)

	legacy := initial
	legacy.RoutingControlsDigest = ""
	kept, err := policyregistry.SelectSessionRelease(&legacy, projection, second, sets, testRegistryRoot, now)
	require.NoError(t, err)
	assert.Equal(t, initial.ActivationID, kept.ActivationID, "bindings persisted before the digest existed must not mass-rebind on deploy")
}

func TestSubscriberPlanProfileMustMatchServerOwnedMapping(t *testing.T) {
	profile, ok := entitlement.ServingProfileFor(entitlement.PlanMax)
	require.True(t, ok)
	set := fixtureSet("one")
	set.Profiles[profile.Key] = fixturePolicy("max")
	snapshot, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	sets := map[string]policyregistry.SelectionSetView{selectionSetRef(t, set).SHA256: selectionSetView(t, set)}
	projection := policyregistry.AdmissionProjection{
		Target:               policyregistry.TargetStable,
		ProfileKey:           profile.Key,
		ProfileName:          profile.Name,
		Plan:                 entitlement.PlanMax,
		EntitlementVersion:   3,
		AssignmentGeneration: 3,
	}

	admitted, err := policyregistry.SelectSessionRelease(nil, projection, snapshot, sets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)
	assert.Equal(t, profile.Name, admitted.ProfileName)
	assert.Equal(t, entitlement.PlanMax, admitted.Plan)
	assert.Equal(t, int64(3), admitted.EntitlementVersion)

	projection.ProfileName = "customer-profile"
	_, err = policyregistry.SelectSessionRelease(nil, projection, snapshot, sets, testRegistryRoot, servingEpoch)
	require.ErrorContains(t, err, "subscriber plan profile projection is invalid")
	projection.ProfileName = profile.Name
	projection.ProfileKey = profileKeyOne
	_, err = policyregistry.SelectSessionRelease(nil, projection, snapshot, sets, testRegistryRoot, servingEpoch)
	require.ErrorContains(t, err, "subscriber plan profile projection is invalid")
}

type servingMemoryStore struct {
	mu       sync.Mutex
	objects  map[policyregistry.ObjectRef][]byte
	policies map[policyregistry.ObjectRef]*rosterdata.Roster
	states   map[policyregistry.ServingTarget]policyregistry.ServingStateSnapshot
	// legacyStates models runtime_state/... objects: read only when no state/ object exists, never written.
	legacyStates map[policyregistry.ServingTarget]policyregistry.ServingStateSnapshot
	readErr      error
	casErr       error
	casCalls     int
	artifacts    map[policyregistry.ObjectRef][]byte
	// runtimeBindings models the publisher-owned runtime_bindings/ objects; each put is a new generation.
	runtimeBindings           map[string]storedRuntimeBinding
	runtimeBindingGenerations int64
}

type storedRuntimeBinding struct {
	payload    []byte
	generation int64
}

func (s *servingMemoryStore) putRuntimeBinding(t *testing.T, releaseSHA256 string, binding map[string]any) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtimeBindings == nil {
		s.runtimeBindings = make(map[string]storedRuntimeBinding)
	}
	key := string(policyregistry.EnvironmentProd) + "/" + releaseSHA256
	s.runtimeBindingGenerations++
	s.runtimeBindings[key] = storedRuntimeBinding{payload: encodeRuntimeBinding(t, binding), generation: s.runtimeBindingGenerations}
}

func (s *servingMemoryStore) deleteRuntimeBinding(environment policyregistry.Environment, releaseSHA256 string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runtimeBindings, string(environment)+"/"+releaseSHA256)
}

func (s *servingMemoryStore) ReadClassifierRuntimeBinding(_ context.Context, environment policyregistry.Environment, releaseSHA256 string) (policyregistry.ResolvedClassifierRuntimeBinding, error) {
	s.mu.Lock()
	stored, exists := s.runtimeBindings[string(environment)+"/"+releaseSHA256]
	s.mu.Unlock()
	if !exists {
		return policyregistry.ResolvedClassifierRuntimeBinding{}, policyregistry.ErrNotFound
	}
	binding, err := policyregistry.DecodeClassifierRuntimeBinding(stored.payload, environment, releaseSHA256)
	if err != nil {
		return policyregistry.ResolvedClassifierRuntimeBinding{}, err
	}
	return policyregistry.ResolvedClassifierRuntimeBinding{
		Ref: policyregistry.ObjectRef{
			URI:    policyregistry.ClassifierRuntimeBindingURI(testRegistryRoot, environment, releaseSHA256),
			SHA256: policyregistry.Digest(stored.payload), Generation: stored.generation,
		},
		Binding: binding,
	}, nil
}

func newServingMemoryStore() *servingMemoryStore {
	artifacts := make(map[policyregistry.ObjectRef][]byte)
	for _, label := range []string{"build-attestation", "binding-attestation", "evidence"} {
		artifacts[artifactRef(label)] = []byte(label)
	}
	return &servingMemoryStore{objects: make(map[policyregistry.ObjectRef][]byte), policies: make(map[policyregistry.ObjectRef]*rosterdata.Roster), states: make(map[policyregistry.ServingTarget]policyregistry.ServingStateSnapshot), legacyStates: make(map[policyregistry.ServingTarget]policyregistry.ServingStateSnapshot), artifacts: artifacts}
}

func (s *servingMemoryStore) VerifyServingArtifact(_ context.Context, ref policyregistry.ObjectRef) error {
	payload, exists := s.artifacts[ref]
	if !exists {
		return policyregistry.ErrNotFound
	}
	if policyregistry.Digest(payload) != ref.SHA256 {
		return errors.New("artifact digest mismatch")
	}
	return nil
}

func (s *servingMemoryStore) RootURI() string { return testRegistryRoot }
func (s *servingMemoryStore) ReadServingObject(_ context.Context, kind policyregistry.ServingKind, ref policyregistry.ObjectRef) (policyregistry.ServingManifest, []byte, error) {
	return s.readServingObject(kind, ref)
}

func (s *servingMemoryStore) readServingObject(kind policyregistry.ServingKind, ref policyregistry.ObjectRef) (policyregistry.ServingManifest, []byte, error) {
	payload, exists := s.objects[ref]
	if !exists {
		return nil, nil, policyregistry.ErrNotFound
	}
	manifest, err := policyregistry.DecodeServingObject(payload, testRegistryRoot, kind, ref)
	if err != nil {
		return nil, nil, err
	}
	return manifest, payload, nil
}
func (s *servingMemoryStore) ReadServingPolicy(_ context.Context, ref policyregistry.ObjectRef) (*rosterdata.Roster, error) {
	policy, exists := s.policies[ref]
	if !exists {
		return nil, policyregistry.ErrNotFound
	}
	return policy, nil
}
func (s *servingMemoryStore) ReadServingState(_ context.Context, target policyregistry.ServingTarget) (policyregistry.ServingStateSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return policyregistry.ServingStateSnapshot{}, s.readErr
	}
	if snapshot, exists := s.states[target]; exists {
		return snapshot, nil
	}
	if snapshot, exists := s.legacyStates[target]; exists {
		snapshot.LegacyPath = true
		return snapshot, nil
	}
	return policyregistry.ServingStateSnapshot{}, policyregistry.ErrNotFound
}
func (s *servingMemoryStore) CompareAndSwapServingState(_ context.Context, next policyregistry.ServingControlState, expected int64) (policyregistry.ServingStateSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.casCalls++
	if s.casErr != nil {
		return policyregistry.ServingStateSnapshot{}, s.casErr
	}
	if s.states[next.Target].Generation != expected {
		return policyregistry.ServingStateSnapshot{}, policyregistry.ErrConflict
	}
	snapshot := policyregistry.ServingStateSnapshot{State: next, Generation: expected + 1}
	s.states[next.Target] = snapshot
	return snapshot, nil
}

// putRaw stores arbitrary bytes under a reference without publish-time validation.
func (s *servingMemoryStore) putRaw(ref policyregistry.ObjectRef, payload []byte) {
	s.objects[ref] = payload
}

// object decodes a stored payload for test assertions without going through ServingStore reads.
func (s *servingMemoryStore) object(t *testing.T, kind policyregistry.ServingKind, ref policyregistry.ObjectRef) policyregistry.ServingManifest {
	t.Helper()
	manifest, _, err := s.readServingObject(kind, ref)
	require.NoError(t, err)
	return manifest
}

type preparedValidator func(context.Context, policyregistry.PreparedSelection) error

func (f preparedValidator) ValidatePreparedSelection(ctx context.Context, selection policyregistry.PreparedSelection) error {
	return f(ctx, selection)
}

func controllerFixture(t *testing.T) (*servingMemoryStore, *policyregistry.ServingController, policyregistry.SelectionSetV4) {
	t.Helper()
	store := newServingMemoryStore()
	set := publishComposition(t, store)
	validator := preparedValidator(func(_ context.Context, selection policyregistry.PreparedSelection) error {
		if selection.Binding.Router.ImageDigest != fixtureRouterImage {
			return errors.New("worker attestation mismatch")
		}
		return nil
	})
	controller, err := policyregistry.NewServingController(store, validator, func() time.Time { return servingEpoch }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	return store, controller, set
}

func TestServingControllerCASAndIdempotency(t *testing.T) {
	store, controller, set := controllerFixture(t)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	activated, err := controller.Activate(context.Background(), ref, "workflow")
	require.NoError(t, err)
	assert.Equal(t, int64(1), activated.Snapshot.Generation)
	retry, err := controller.Activate(context.Background(), ref, "workflow-retry")
	require.NoError(t, err)
	assert.True(t, retry.Replayed)
	assert.Equal(t, activated.Activation.ID, retry.Activation.ID)
	assert.Equal(t, "test-operator", retry.Activation.Actor)
	assert.Equal(t, "workflow", retry.Activation.WorkflowActor)
	proposal.RequestID = uuid.NewString()
	staleRef := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	_, err = controller.Activate(context.Background(), staleRef, "workflow")
	require.ErrorIs(t, err, policyregistry.ErrConflict)
}

func TestServingControllerCommitsTheSingleTransitionBuiltBeforeValidation(t *testing.T) {
	store, _, set := controllerFixture(t)
	clockCalls := 0
	clock := func() time.Time {
		clockCalls++
		return servingEpoch.Add(time.Duration(clockCalls) * time.Minute)
	}
	validations := 0
	var moveGeneration func()
	validator := preparedValidator(func(context.Context, policyregistry.PreparedSelection) error {
		validations++
		if moveGeneration != nil {
			moveGeneration()
		}
		return nil
	})
	controller, err := policyregistry.NewServingController(store, validator, clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)

	activated, err := controller.Activate(context.Background(), ref, "workflow")
	require.NoError(t, err)
	require.Equal(t, 1, clockCalls, "the transition is computed once, before destination validation")
	require.Equal(t, 1, validations)
	require.Equal(t, 1, store.casCalls)
	require.Equal(t, servingEpoch.Add(time.Minute), activated.Activation.ActivatedAt)
	require.Equal(t, activated.Snapshot, store.states[set.Target])

	// A concurrent writer landing during slow destination validation is caught by the CAS write alone.
	moveGeneration = func() {
		store.mu.Lock()
		defer store.mu.Unlock()
		moved := store.states[set.Target]
		moved.Generation++
		store.states[set.Target] = moved
	}
	next := storedProposal(t, store, activated.Snapshot, set, servingEpoch)
	nextRef := store.publishArtifact(t, policyregistry.ServingProposal, next)
	_, err = controller.Activate(context.Background(), nextRef, "workflow")
	require.ErrorIs(t, err, policyregistry.ErrConflict)
	require.Equal(t, 2, clockCalls)
	require.Equal(t, 2, store.casCalls)
	require.Equal(t, activated.Snapshot.State, store.states[set.Target].State, "a lost CAS race must not commit the stale transition")
}

func TestServingControllerFailsClosedOnRegistryAndCASFailure(t *testing.T) {
	for _, failRead := range []bool{true, false} {
		store, controller, set := controllerFixture(t)
		proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
		ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
		failure := errors.New("storage unavailable")
		if failRead {
			store.readErr = failure
		} else {
			store.casErr = failure
		}
		_, err := controller.Activate(context.Background(), ref, "workflow")
		require.ErrorIs(t, err, failure)
		assert.Empty(t, store.states)
	}
}

func TestServingControllerRejectsUnverifiedProposalEvidence(t *testing.T) {
	for _, test := range []struct {
		name    string
		payload []byte
	}{
		{name: "missing evidence"},
		{name: "digest mismatch", payload: []byte("changed evidence")},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, controller, set := controllerFixture(t)
			proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
			ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
			delete(store.artifacts, proposal.Evidence[0])
			if test.payload != nil {
				store.artifacts[proposal.Evidence[0]] = test.payload
			}
			_, err := controller.Prepare(context.Background(), ref)
			require.ErrorContains(t, err, "verify proposal evidence")
			_, err = controller.Activate(context.Background(), ref, "workflow")
			require.ErrorContains(t, err, "verify proposal evidence")
			require.Empty(t, store.states, "invalid evidence must never publish an activation")
		})
	}
}

func TestServingControllerRejectsAttestedCodeMismatch(t *testing.T) {
	store, controller, set := controllerFixture(t)
	candidate := fixtureCandidate()
	candidate.RouterImageDigest = "sha256:" + strings.Repeat("9", 64)
	set.Code.Candidate = store.publishArtifact(t, policyregistry.ServingCandidate, candidate)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	_, err := controller.Activate(context.Background(), ref, "workflow")
	require.ErrorContains(t, err, "binding differs")
	assert.Empty(t, store.states)
}

func TestProfileVersionAdvancePreservesOtherCustomerAndDefault(t *testing.T) {
	store, controller, initialSet := controllerFixture(t)
	initialSet.Profiles = map[string]policyregistry.PolicyObject{profileKeyOne: initialSet.DefaultPolicy, profileKeyTwo: initialSet.DefaultPolicy}
	initialProposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, initialSet, servingEpoch)
	initial, err := controller.Activate(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, initialProposal), "workflow")
	require.NoError(t, err)
	policyRef := policyregistry.ObjectRef{URI: initialSet.DefaultPolicy.URI, SHA256: initialSet.DefaultPolicy.SHA256, Generation: initialSet.DefaultPolicy.Generation}
	policyBytes, err := rosterdata.CanonicalBytes(store.policies[policyRef])
	require.NoError(t, err)
	changedPolicy, err := rosterdata.ParseValidated(policyBytes)
	require.NoError(t, err)
	changedPolicy.Preferences.PreferredModelBonus = 0.6
	changedBytes, err := rosterdata.CanonicalBytes(changedPolicy)
	require.NoError(t, err)
	updatedSet := initialSet
	updatedSet.Profiles = maps.Clone(initialSet.Profiles)
	updatedSet.Profiles[profileKeyOne] = storePolicy(store, changedBytes, changedPolicy)
	proposal := storedProposal(t, store, initial.Snapshot, updatedSet, servingEpoch)
	proposal.Scope = policyregistry.ChangeProfile
	proposal.ProfileKey = profileKeyOne
	updated, err := controller.Activate(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal), "workflow")
	require.NoError(t, err)
	assert.Equal(t, initialSet.DefaultPolicy, updatedSet.DefaultPolicy)
	assert.Equal(t, initialSet.Profiles[profileKeyTwo], updatedSet.Profiles[profileKeyTwo])
	assert.NotEqual(t, initialSet.Profiles[profileKeyOne], updatedSet.Profiles[profileKeyOne])
	sets := storedViews(t, store, initial.Activation.SelectionSet, updated.Activation.SelectionSet)
	initialView, updatedView := sets[initial.Activation.SelectionSet.SHA256], sets[updated.Activation.SelectionSet.SHA256]
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: profileKeyOne, AssignmentGeneration: 1}
	previous, err := policyregistry.SelectSessionRelease(nil, projection, initial.Snapshot, sets, testRegistryRoot, servingEpoch)
	require.NoError(t, err)
	retained, err := policyregistry.SelectSessionRelease(&previous, projection, updated.Snapshot, sets, testRegistryRoot, servingEpoch.Add(59*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, initialView.Profiles[profileKeyOne], retained.Selection)
	newConversation, err := policyregistry.SelectSessionRelease(nil, projection, updated.Snapshot, sets, testRegistryRoot, servingEpoch.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, updatedView.Profiles[profileKeyOne], newConversation.Selection)
	delete(updatedSet.Profiles, profileKeyTwo)
	invalid := storedProposal(t, store, updated.Snapshot, updatedSet, servingEpoch)
	invalid.Scope, invalid.ProfileKey = policyregistry.ChangeProfile, profileKeyOne
	require.ErrorContains(t, controller.ValidateProposal(context.Background(), invalid), "cannot be removed")
}

func TestConcurrentServingActivationsHaveOneCASWinner(t *testing.T) {
	store, _, set := controllerFixture(t)
	first := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	second := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	refs := []policyregistry.ObjectRef{store.publishArtifact(t, policyregistry.ServingProposal, first), store.publishArtifact(t, policyregistry.ServingProposal, second)}
	ready := make(chan struct{}, 2)
	releaseValidation := make(chan struct{})
	validator := preparedValidator(func(ctx context.Context, _ policyregistry.PreparedSelection) error {
		ready <- struct{}{}
		select {
		case <-releaseValidation:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	controller, err := policyregistry.NewServingController(store, validator, func() time.Time { return servingEpoch }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	outcomes := make(chan error, 2)
	for _, ref := range refs {
		go func() {
			_, err := controller.Activate(ctx, ref, "workflow")
			outcomes <- err
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("both proposals did not reach validation")
		}
	}
	close(releaseValidation)
	winners, conflicts := 0, 0
	for range 2 {
		err := <-outcomes
		if err == nil {
			winners++
		} else if errors.Is(err, policyregistry.ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	assert.Equal(t, 1, winners)
	assert.Equal(t, 1, conflicts)
	assert.Equal(t, int64(1), store.states[policyregistry.TargetStable].State.Sequence)
}

func TestRepeatedWithdrawalKeepsOriginalWithdrawalMetadata(t *testing.T) {
	first, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, fixtureSet("one"), servingEpoch)
	firstID := first.State.CurrentActivationID
	second, _ := activateFixture(t, first, fixtureSet("two"), servingEpoch.Add(time.Minute), firstID)
	secondID := second.State.CurrentActivationID
	third, _ := activateFixture(t, second, fixtureSet("three"), servingEpoch.Add(2*time.Minute), firstID)
	withdrawn := third.State.Activations[firstID]
	require.NotNil(t, withdrawn.WithdrawnAt)
	assert.Equal(t, servingEpoch.Add(time.Minute), *withdrawn.WithdrawnAt)
	assert.Equal(t, secondID, withdrawn.ReplacementID)
}

func TestServingDrainGraceOutlastsLongestWorkerRequest(t *testing.T) {
	const longestWorkerRequest = 600 * time.Second
	assert.Greater(t, policyregistry.ServingDrainGrace, longestWorkerRequest)
}
