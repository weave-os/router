package policyregistry

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

type selectionSetStore struct {
	ServingStore
	mu    sync.Mutex
	sets  map[ObjectRef]SelectionSetV4
	reads int
}

func (*selectionSetStore) RootURI() string { return classifierContractRegistryRoot }

func (s *selectionSetStore) ReadServingObject(_ context.Context, _ ServingKind, ref ObjectRef) (ServingManifest, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	set, exists := s.sets[ref]
	if !exists {
		return nil, nil, ErrNotFound
	}
	return &set, nil, nil
}

func selectionSetFixture(t *testing.T, label string) (ObjectRef, SelectionSetV4) {
	t.Helper()
	profileKey := "2b4a4f0e-7d59-4c5b-9d5f-6c1f0f7f7a01"
	set := SelectionSetV4{
		SchemaVersion: ServingSelectionSetV4, Target: TargetStable, DefaultPolicy: classifierContractPolicy(),
		StrategyPolicies: map[router.Strategy]PolicyObject{}, Profiles: map[string]PolicyObject{profileKey: classifierContractPolicy()},
		Classifier: ClassifierServiceBinding{Release: classifierContractArtifactRef("release"), EnabledVariants: []policy.ClassifierVariantID{policy.ClassifierVariantPrimary}},
		Code: CandidateCodeV4{Candidate: classifierContractArtifactRef("candidate"), Project: "project-" + label, Region: "region", Attestation: classifierContractArtifactRef("attestation"),
			Router: RevisionBinding{Name: "router", URL: "https://router-0001.example", Audience: "https://router.example", ImageDigest: "sha256:" + strings.Repeat("1", 64), Configuration: classifierContractArtifactRef("config")}},
	}
	return objectReferenceForTest(t, ServingSelectionSet, set), set
}

func TestSelectionSetReuseIsBoundedAndNeverMutated(t *testing.T) {
	store := &selectionSetStore{sets: map[ObjectRef]SelectionSetV4{}}
	cache, err := NewServingRuntimeCache(store, func(context.Context, Candidate) (map[router.Strategy]router.Router, error) { return nil, nil })
	require.NoError(t, err)
	prepare := func(ref ObjectRef, set SelectionSetV4) {
		view := set.View(ref)
		cache.loaded.Add(servingSnapshotKeyOf(SessionReleaseBinding{Target: set.Target, Selection: view.Default}), &Snapshot{})
		for key, selection := range view.Profiles {
			cache.loaded.Add(servingSnapshotKeyOf(SessionReleaseBinding{Target: set.Target, ProfileKey: key, Selection: selection}), &Snapshot{})
		}
	}
	read := func(ref ObjectRef) error {
		_, err := ServingAdmission{Store: store, Release: cache.ForRequest(t.Context())}.readSelectionSet(t.Context(), nil, ref)
		return err
	}

	first, firstSet := selectionSetFixture(t, "first")
	store.sets[first] = firstSet
	require.NoError(t, read(first))
	require.Zero(t, cache.selectionSets.Len(), "a selection set this worker never prepared is not held")

	prepare(first, firstSet)
	activated := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	state := ServingStateSnapshot{Generation: 1, State: ServingControlState{SchemaVersion: ServingControlStateV1, Target: TargetStable, CurrentActivationID: "2f1f2a34-0000-4000-8000-000000000001", Sequence: 1}}
	state.State.Activations = map[string]Activation{state.State.CurrentActivationID: {
		ID: state.State.CurrentActivationID, Sequence: 1, SelectionSet: first, ActivatedAt: activated, Proposal: classifierContractArtifactRef("proposal"), RequestID: "run", Actor: "operator", WorkflowActor: "workflow",
	}}
	live := &liveStateStore{selectionSetStore: store, state: state}
	var admissions sync.WaitGroup
	for caller := range 16 {
		admissions.Go(func() {
			for range 50 {
				projection := AdmissionProjection{Target: TargetStable}
				if caller%2 == 0 {
					projection.ProfileKey = "2b4a4f0e-7d59-4c5b-9d5f-6c1f0f7f7a01"
				}
				admitted, err := (ServingAdmission{Store: live, Release: cache.ForRequest(t.Context())}).Decide(t.Context(), SerializedAdmission{Projection: projection, Clock: func(context.Context) (time.Time, error) { return activated.Add(time.Hour), nil }})
				if err != nil || admitted.Selection.Binding != first || (admitted.Selection.Profile != nil) != (caller%2 == 0) {
					t.Errorf("caller %d admitted %+v: %v", caller, admitted.Selection, err)
				}
			}
		})
	}
	admissions.Wait()
	held, exists := cache.selectionSets.Get(first)
	require.True(t, exists)
	require.Equal(t, firstSet.View(first), held, "admissions share the held view and must leave it as decoded")
	require.LessOrEqual(t, store.reads, 1+16, "only admissions that raced the first read may read it too")

	for index := range 3 * servingRuntimeCacheSize {
		ref, set := selectionSetFixture(t, strconv.Itoa(index))
		store.sets[ref] = set
		prepare(ref, set)
		require.NoError(t, read(ref))
		require.LessOrEqual(t, cache.selectionSets.Len(), servingRuntimeCacheSize)
	}
	require.Equal(t, servingRuntimeCacheSize, cache.selectionSets.Len())
	_, exists = cache.ForRequest(t.Context()).heldSelectionSet(first)
	require.False(t, exists, "an evicted selection set is read from the registry again")
}

func TestUsingAPreparedReleaseKeepsItsSelectionSet(t *testing.T) {
	cache, err := NewServingRuntimeCache(&selectionSetStore{}, func(context.Context, Candidate) (map[router.Strategy]router.Router, error) { return nil, nil })
	require.NoError(t, err)
	hold := func(label string) SessionReleaseBinding {
		ref, set := selectionSetFixture(t, label)
		admission := SessionReleaseBinding{Target: set.Target, Selection: set.View(ref).Default}
		cache.loaded.Add(servingSnapshotKeyOf(admission), &Snapshot{})
		cache.ForRequest(t.Context()).holdSelectionSet(ref, set.View(ref))
		return admission
	}
	inUse := hold("in use")
	for index := range 2 * servingRuntimeCacheSize {
		hold(strconv.Itoa(index))
		require.True(t, cache.ForRequest(t.Context()).Prepared(inUse))
	}
	_, held := cache.ForRequest(t.Context()).heldSelectionSet(inUse.Selection.Binding)
	require.True(t, held, "a release that is still prepared must not lose its selection set")
}

type liveStateStore struct {
	*selectionSetStore
	state ServingStateSnapshot
}

func (s *liveStateStore) ReadServingState(context.Context, ServingTarget) (ServingStateSnapshot, error) {
	return s.state, nil
}
