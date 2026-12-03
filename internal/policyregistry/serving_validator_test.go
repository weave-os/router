package policyregistry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/router/policy"
)

type staticDestinationEndpoints struct {
	worker            policyregistry.WorkerAttestation
	classifierWorker  policyregistry.ClassifierWorkerAttestation
	classifierService policyregistry.ClassifierServiceAttestation
	err               error
}

func (e staticDestinationEndpoints) ValidateWorker(context.Context, policyregistry.RevisionBinding, policyregistry.WorkerValidationRequest) (policyregistry.WorkerAttestation, error) {
	return e.worker, e.err
}
func (e staticDestinationEndpoints) AttestClassifier(context.Context, policyregistry.RevisionBinding) (policyregistry.ClassifierAttestation, error) {
	return policyregistry.ClassifierAttestation{}, errors.New("unexpected legacy classifier attestation")
}
func (e staticDestinationEndpoints) AttestClassifierWorker(context.Context, policyregistry.ClassifierRuntimeBinding) (policyregistry.ClassifierWorkerAttestation, error) {
	return e.classifierWorker, e.err
}
func (e staticDestinationEndpoints) AttestClassifierService(context.Context, policyregistry.ClassifierRuntimeBinding, string) (policyregistry.ClassifierServiceAttestation, error) {
	return e.classifierService, e.err
}

func classifierAttestations(prepared policyregistry.PreparedSelection) (policyregistry.ClassifierWorkerAttestation, policyregistry.ClassifierServiceAttestation) {
	release, binding := prepared.ClassifierReleaseV5, prepared.ClassifierRuntimeBinding.Binding
	variants := map[policy.ClassifierVariantID]policyregistry.ClassifierWorkerVariantAttestation{}
	for _, variant := range prepared.ClassifierServiceBinding.EnabledVariants {
		variants[variant] = policyregistry.ClassifierWorkerVariantAttestation{ArtifactID: release.Variants[variant].ArtifactID, ArtifactSHA256: release.Variants[variant].ArtifactSHA256}
	}
	worker := policyregistry.ClassifierWorkerAttestation{
		SchemaVersion: policyregistry.ClassifierWorkerAttestationSchemaV1, Status: policyregistry.ClassifierWorkerReady,
		Environment: binding.Environment, ReleaseID: prepared.ClassifierServiceBinding.Release.SHA256, WorkerRevision: binding.WorkerRevision,
		ImageDigest: binding.ImageDigest, ConfigurationSHA256: binding.ConfigurationSHA256, Variants: variants,
	}
	service := policyregistry.ClassifierServiceAttestation{
		SchemaVersion: policy.SchemaVersionV5, APIMajor: release.APIMajor, WireSchema: release.WireSchema,
		ClassifierSelectionID: prepared.Selection.Binding.SHA256, ClassifierReleaseID: prepared.ClassifierServiceBinding.Release.SHA256,
		ClassOrder: release.Taxonomy.ClassOrder, TaxonomySHA256: release.Taxonomy.SHA256,
		ClassifierVariants: prepared.ClassifierServiceBinding.EnabledVariants, SupportsPreview: true,
	}
	return worker, service
}

func validatedEndpoints(prepared policyregistry.PreparedSelection) staticDestinationEndpoints {
	classifierWorker, classifierService := classifierAttestations(prepared)
	return staticDestinationEndpoints{
		classifierWorker: classifierWorker, classifierService: classifierService,
		worker: policyregistry.WorkerAttestation{Identity: policyregistry.WorkerIdentity{Target: prepared.Target, Project: prepared.Binding.Project, Region: prepared.Binding.Region, Revision: prepared.Binding.Router.Name, ImageDigest: prepared.Binding.Router.ImageDigest, Configuration: prepared.Binding.Router.Configuration}, Requirements: prepared.Candidate.Requirements, SupportedAPIMajors: prepared.Candidate.SupportedAPIMajors, Selection: prepared.Selection, CatalogArms: prepared.Policy.AllArms(), Ready: true},
	}
}

func TestDestinationValidatorRequiresActualCompleteDestinationIdentity(t *testing.T) {
	store, _, set := controllerFixture(t)
	prepared, err := policyregistry.ReadPreparedSelection(context.Background(), store, policyregistry.TargetStable, "", selectionSetView(t, set).Default)
	require.NoError(t, err)
	for _, test := range []struct {
		name     string
		alter    func(*staticDestinationEndpoints)
		expected string
	}{
		{"unknown catalog arm", func(e *staticDestinationEndpoints) { e.worker.CatalogArms = nil }, "absent"},
		{"worker code", func(e *staticDestinationEndpoints) { e.worker.Identity.ImageDigest += "changed" }, "worker readiness"},
		{"worker contract", func(e *staticDestinationEndpoints) { e.worker.Requirements.RuntimeContract = "future" }, "worker readiness"},
		{"worker revision", func(e *staticDestinationEndpoints) { e.worker.Identity.Revision += "changed" }, "worker readiness"},
		{"worker config", func(e *staticDestinationEndpoints) { e.worker.Identity.Configuration = artifactRef("other-config") }, "worker readiness"},
		{"wrong snapshot", func(e *staticDestinationEndpoints) {
			e.worker.Selection.Release = artifactStoredRef([]byte("other"))
		}, "worker readiness"},
		{"worker unready", func(e *staticDestinationEndpoints) { e.worker.Ready = false }, "worker readiness"},
		{"classifier image", func(e *staticDestinationEndpoints) { e.classifierWorker.ImageDigest += "changed" }, "classifier worker readiness"},
		{"classifier revision", func(e *staticDestinationEndpoints) { e.classifierWorker.WorkerRevision += "changed" }, "classifier worker readiness"},
		{"classifier unready", func(e *staticDestinationEndpoints) { e.classifierWorker.Status = "" }, "classifier worker readiness"},
		{"changed classifier config", func(e *staticDestinationEndpoints) { e.classifierWorker.ConfigurationSHA256 = strings.Repeat("0", 64) }, "classifier worker readiness"},
		{"missing classifier variant", func(e *staticDestinationEndpoints) { e.classifierWorker.Variants = nil }, "artifact differs"},
		{"changed taxonomy", func(e *staticDestinationEndpoints) { e.classifierService.ClassOrder = nil }, "v5 capabilities"},
		{"private endpoint unavailable", func(e *staticDestinationEndpoints) { e.err = errors.New("HTTP 403") }, "HTTP 403"},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoints := validatedEndpoints(prepared)
			require.NoError(t, (policyregistry.DestinationValidator{Endpoints: endpoints}).ValidatePreparedSelection(context.Background(), prepared))
			test.alter(&endpoints)
			require.ErrorContains(t, (policyregistry.DestinationValidator{Endpoints: endpoints}).ValidatePreparedSelection(context.Background(), prepared), test.expected)
		})
	}
}

func TestServingPreparationNeverActivatesAndRetryDoesNotRequireHealthyDestination(t *testing.T) {
	store, _, set := controllerFixture(t)
	prepared, err := policyregistry.ReadPreparedSelection(context.Background(), store, policyregistry.TargetStable, "", selectionSetView(t, set).Default)
	require.NoError(t, err)
	controller, err := policyregistry.NewServingController(store, policyregistry.DestinationValidator{Endpoints: validatedEndpoints(prepared)}, func() time.Time { return servingEpoch }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	preparation, err := controller.Prepare(context.Background(), ref)
	require.NoError(t, err)
	require.True(t, preparation.Prepared)
	require.Nil(t, preparation.Activation)
	require.Empty(t, store.states)
	activation, err := controller.Activate(context.Background(), ref, "workflow")
	require.NoError(t, err)
	proposal.RequestID = uuid.NewString()
	stale := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
	_, err = controller.Prepare(context.Background(), stale)
	require.ErrorIs(t, err, policyregistry.ErrConflict)
	unavailable, err := policyregistry.NewServingController(store, policyregistry.DestinationValidator{Endpoints: staticDestinationEndpoints{err: errors.New("offline")}}, func() time.Time { return servingEpoch }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	preparation, err = unavailable.Prepare(context.Background(), ref)
	require.NoError(t, err)
	require.False(t, preparation.Prepared)
	require.Equal(t, activation.Activation.ID, preparation.Activation.Activation.ID)
	replayed, err := unavailable.Activate(context.Background(), ref, "retry")
	require.NoError(t, err)
	require.True(t, replayed.Replayed)
	require.Equal(t, activation.Activation.ID, replayed.Activation.ID)
}

func TestServingControllerRejectsMissingOrTamperedAuditArtifactsBeforeActivation(t *testing.T) {
	for _, label := range []string{"evidence", "build-attestation", "binding-attestation"} {
		for _, tamper := range []bool{false, true} {
			t.Run(label+map[bool]string{false: "/missing", true: "/tampered"}[tamper], func(t *testing.T) {
				store, controller, set := controllerFixture(t)
				proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
				ref := store.publishArtifact(t, policyregistry.ServingProposal, proposal)
				if tamper {
					store.artifacts[artifactRef(label)] = []byte("tampered")
				} else {
					delete(store.artifacts, artifactRef(label))
				}
				_, err := controller.Prepare(context.Background(), ref)
				require.Error(t, err)
				_, err = controller.Activate(context.Background(), ref, "workflow")
				require.Error(t, err)
				require.Empty(t, store.states)
			})
		}
	}
}

func TestServingControllerVerifiesSourceBuildEvidenceForDerivedCompositions(t *testing.T) {
	store, controller, set := controllerFixture(t)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	initial, err := controller.Activate(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal), "workflow")
	require.NoError(t, err)
	source := fixtureCandidate()
	source.Provenance.BuildAttestation = artifactRef("unpublished-source-attestation")
	proposal = storedProposal(t, store, initial.Snapshot, set, servingEpoch)
	proposal.Scope = policyregistry.ChangeRouter
	proposal.SourceCandidate = store.publishArtifact(t, policyregistry.ServingCandidate, source)
	_, err = controller.Activate(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal), "workflow")
	require.ErrorContains(t, err, "source build attestation")
	require.Equal(t, initial.Snapshot.Generation, store.states[set.Target].Generation)
}

// countingDestinationEndpoints answers like the real destinations — the classifier attests its own
// runtime binding and selection, the worker derives its attestation from the validation request — and
// records every call.
type countingDestinationEndpoints struct {
	t               *testing.T
	store           policyregistry.ServingStore
	classifier      staticDestinationEndpoints
	classifierCalls int
	selectionCalls  int
	workerCalls     int
}

func (e *countingDestinationEndpoints) AttestClassifier(context.Context, policyregistry.RevisionBinding) (policyregistry.ClassifierAttestation, error) {
	return policyregistry.ClassifierAttestation{}, errors.New("unexpected legacy classifier attestation")
}

func (e *countingDestinationEndpoints) AttestClassifierWorker(_ context.Context, binding policyregistry.ClassifierRuntimeBinding) (policyregistry.ClassifierWorkerAttestation, error) {
	e.classifierCalls++
	attestation := e.classifier.classifierWorker
	attestation.WorkerRevision = binding.WorkerRevision
	return attestation, nil
}

func (e *countingDestinationEndpoints) AttestClassifierService(_ context.Context, _ policyregistry.ClassifierRuntimeBinding, selectionID string) (policyregistry.ClassifierServiceAttestation, error) {
	e.selectionCalls++
	attestation := e.classifier.classifierService
	attestation.ClassifierSelectionID = selectionID
	return attestation, nil
}

func (e *countingDestinationEndpoints) ValidateWorker(ctx context.Context, _ policyregistry.RevisionBinding, request policyregistry.WorkerValidationRequest) (policyregistry.WorkerAttestation, error) {
	e.workerCalls++
	prepared, err := policyregistry.ReadPreparedSelection(ctx, e.store, request.Target, request.ProfileKey, request.Selection)
	require.NoError(e.t, err)
	return validatedEndpoints(prepared).worker, nil
}

func preparedLanes(t *testing.T, store *servingMemoryStore, set policyregistry.SelectionSetV4) []policyregistry.PreparedSelection {
	t.Helper()
	store.publishArtifact(t, policyregistry.ServingSelectionSet, set)
	lanes := make([]policyregistry.PreparedSelection, 0, len(set.Profiles)+1)
	prepared, err := policyregistry.ReadPreparedSelection(context.Background(), store, set.Target, "", selectionSetView(t, set).Default)
	require.NoError(t, err)
	lanes = append(lanes, prepared)
	for key := range set.Profiles {
		profile, err := policyregistry.ReadPreparedSelection(context.Background(), store, set.Target, key, selectionSetView(t, set).Profiles[key])
		require.NoError(t, err)
		lanes = append(lanes, profile)
	}
	return lanes
}

func TestActivationMemoizesDestinationAttestationsPerRevisionBinding(t *testing.T) {
	store, _, set := controllerFixture(t)
	set.Profiles[profileKeyOne] = set.DefaultPolicy
	set.Profiles[profileKeyTwo] = set.DefaultPolicy
	lanes := preparedLanes(t, store, set)
	require.Len(t, lanes, 3)
	for _, lane := range lanes[1:] {
		require.Equal(t, lanes[0].Binding.Classifier, lane.Binding.Classifier)
		require.Equal(t, lanes[0].Binding.Router, lane.Binding.Router)
	}
	endpoints := &countingDestinationEndpoints{t: t, store: store, classifier: validatedEndpoints(lanes[0])}

	unmemoized := policyregistry.DestinationValidator{Endpoints: endpoints}
	for _, lane := range lanes {
		require.NoError(t, unmemoized.ValidatePreparedSelection(context.Background(), lane))
	}
	require.Equal(t, 3, endpoints.classifierCalls, "without memoization every lane re-attests the shared classifier revision")
	require.Equal(t, 3, endpoints.workerCalls)

	endpoints.classifierCalls, endpoints.workerCalls = 0, 0
	var audit bytes.Buffer
	controller, err := policyregistry.NewServingController(store, unmemoized, func() time.Time { return servingEpoch }, slog.New(slog.NewJSONHandler(&audit, nil)))
	require.NoError(t, err)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	preparation, err := controller.Prepare(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal))
	require.NoError(t, err)
	require.True(t, preparation.Prepared)
	require.Equal(t, 1, endpoints.classifierCalls, "lanes sharing one classifier revision are attested once per activation")
	require.Equal(t, 3, endpoints.workerCalls, "worker attestations depend on the validation request, so each lane keeps its own")

	entry := destinationValidationEntry(t, &audit)
	require.Equal(t, "attested", entry["destination_validation_outcome"])
	require.InDelta(t, float64(3), entry["destination_validation_lanes"], 1e-9)
	require.InDelta(t, float64(5), entry["destination_validation_http_calls"], 1e-9)
	require.InDelta(t, float64(4), entry["destination_validation_cache_hits"], 1e-9)

	// A second activation re-attests: the memo never outlives one validation.
	endpoints.classifierCalls = 0
	proposal.RequestID = uuid.NewString()
	_, err = controller.Prepare(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal))
	require.NoError(t, err)
	require.Equal(t, 1, endpoints.classifierCalls)
}

func TestActivationAttestsEveryDistinctRevisionBinding(t *testing.T) {
	store, _, set := controllerFixture(t)
	lanes := preparedLanes(t, store, set)
	require.Len(t, lanes, 1)
	otherSet := variantSet(t, store, set, "worker-0002")
	other, err := policyregistry.ReadPreparedSelection(context.Background(), store, set.Target, "", selectionSetView(t, otherSet).Default)
	require.NoError(t, err)
	require.NotEqual(t, lanes[0].Binding.Router, other.Binding.Router)

	endpoints := &countingDestinationEndpoints{t: t, store: store, classifier: validatedEndpoints(lanes[0])}
	validator := (policyregistry.DestinationValidator{Endpoints: endpoints}).BeginActivation()
	require.NoError(t, validator.ValidatePreparedSelection(context.Background(), lanes[0]))
	require.NoError(t, validator.ValidatePreparedSelection(context.Background(), other))
	require.Equal(t, 1, endpoints.classifierCalls, "one classifier runtime binding is attested once per activation")
	require.Equal(t, 2, endpoints.selectionCalls, "a different selection must never reuse another selection's attestation")
	require.Equal(t, 2, endpoints.workerCalls, "a different Router revision must never reuse another revision's attestation")
	require.Equal(t, policyregistry.ValidationStats{HTTPCalls: 5, CacheHits: 1}, validator.Stats())
}

func TestActivationMemoizesDestinationFailuresFailClosed(t *testing.T) {
	store, _, set := controllerFixture(t)
	lanes := preparedLanes(t, store, set)
	failing := &flakyDestinationEndpoints{}
	validator := (policyregistry.DestinationValidator{Endpoints: failing}).BeginActivation()
	require.ErrorContains(t, validator.ValidatePreparedSelection(context.Background(), lanes[0]), "HTTP 503")
	require.ErrorContains(t, validator.ValidatePreparedSelection(context.Background(), lanes[0]), "HTTP 503")
	require.Equal(t, 1, failing.calls, "a recorded attestation failure is replayed instead of retried")
	require.Equal(t, policyregistry.ValidationStats{HTTPCalls: 1, CacheHits: 1}, validator.Stats())
}

func TestBlockedActivationLogsPartialDestinationValidation(t *testing.T) {
	store, _, set := controllerFixture(t)
	set.Profiles[profileKeyOne] = set.DefaultPolicy
	var audit bytes.Buffer
	validator := policyregistry.DestinationValidator{Endpoints: &flakyDestinationEndpoints{}}
	controller, err := policyregistry.NewServingController(store, validator, func() time.Time { return servingEpoch }, slog.New(slog.NewJSONHandler(&audit, nil)))
	require.NoError(t, err)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	_, err = controller.Prepare(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal))
	require.Error(t, err)

	entry := destinationValidationEntry(t, &audit)
	require.Equal(t, "blocked", entry["destination_validation_outcome"])
	require.InDelta(t, float64(1), entry["destination_validation_lanes"], 1e-9, "a blocked validation stops on the failing lane and reports partial counts")
}

func TestAttestedLanesStayAttestedWhenAProposalCheckRejects(t *testing.T) {
	store, _, set := controllerFixture(t)
	lanes := preparedLanes(t, store, set)
	endpoints := &countingDestinationEndpoints{t: t, store: store, classifier: validatedEndpoints(lanes[0])}
	var audit bytes.Buffer
	controller, err := policyregistry.NewServingController(store, policyregistry.DestinationValidator{Endpoints: endpoints}, func() time.Time { return servingEpoch }, slog.New(slog.NewJSONHandler(&audit, nil)))
	require.NoError(t, err)
	proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
	proposal.Scope = policyregistry.ChangeRoster
	_, err = controller.Prepare(context.Background(), store.publishArtifact(t, policyregistry.ServingProposal, proposal))
	require.ErrorContains(t, err, "bootstrap requires a full release proposal")

	entry := destinationValidationEntry(t, &audit)
	require.Equal(t, "attested", entry["destination_validation_outcome"], "a rejection outside destination validation leaves every attested lane attested")
	require.InDelta(t, float64(1), entry["destination_validation_lanes"], 1e-9)
}

// flakyDestinationEndpoints fails the first classifier worker attestation and would succeed afterwards.
type flakyDestinationEndpoints struct {
	calls int
}

func (e *flakyDestinationEndpoints) AttestClassifier(context.Context, policyregistry.RevisionBinding) (policyregistry.ClassifierAttestation, error) {
	return policyregistry.ClassifierAttestation{}, errors.New("unexpected legacy classifier attestation")
}

func (e *flakyDestinationEndpoints) AttestClassifierWorker(context.Context, policyregistry.ClassifierRuntimeBinding) (policyregistry.ClassifierWorkerAttestation, error) {
	e.calls++
	if e.calls == 1 {
		return policyregistry.ClassifierWorkerAttestation{}, errors.New("HTTP 503")
	}
	return policyregistry.ClassifierWorkerAttestation{Status: policyregistry.ClassifierWorkerReady}, nil
}

func (e *flakyDestinationEndpoints) AttestClassifierService(context.Context, policyregistry.ClassifierRuntimeBinding, string) (policyregistry.ClassifierServiceAttestation, error) {
	return policyregistry.ClassifierServiceAttestation{}, errors.New("unexpected classifier service attestation")
}

func (e *flakyDestinationEndpoints) ValidateWorker(context.Context, policyregistry.RevisionBinding, policyregistry.WorkerValidationRequest) (policyregistry.WorkerAttestation, error) {
	return policyregistry.WorkerAttestation{}, errors.New("unexpected worker validation")
}

// destinationValidationEntry returns the per-activation destination validation audit line.
func destinationValidationEntry(t *testing.T, audit *bytes.Buffer) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(audit)
	for {
		var entry map[string]any
		require.NoError(t, decoder.Decode(&entry))
		if _, exists := entry["destination_validation_lanes"]; exists {
			return entry
		}
	}
}
