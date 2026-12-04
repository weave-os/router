package policyregistry_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
)

const alternateRosterArm = "openai/gpt-6-sol"

var fixtureRouterImage = "sha256:" + strings.Repeat("1", 64)

func artifactStoredRef(payload []byte) policyregistry.ObjectRef {
	digest := policyregistry.Digest(payload)
	return policyregistry.ObjectRef{URI: testRegistryRoot + "/artifacts/" + digest + ".json", SHA256: digest, Generation: 1}
}

// publishArtifact stores a manifest under artifacts/ after proving it decodes for its family kind.
func (s *servingMemoryStore) publishArtifact(t *testing.T, kind policyregistry.ServingKind, manifest policyregistry.ServingManifest) policyregistry.ObjectRef {
	t.Helper()
	payload := servingPayload(t, manifest)
	_, err := policyregistry.DecodeServingManifest(payload, testRegistryRoot, kind)
	require.NoError(t, err)
	ref := artifactStoredRef(payload)
	s.putRaw(ref, payload)
	return ref
}

func publishRosterArm(t *testing.T, store *servingMemoryStore, base policyregistry.PolicyObject) policyregistry.PolicyObject {
	t.Helper()
	roster := store.policies[policyregistry.ObjectRef{URI: base.URI, SHA256: base.SHA256, Generation: base.Generation}]
	payload, err := rosterdata.CanonicalBytes(roster)
	require.NoError(t, err)
	payload = bytes.ReplaceAll(payload, []byte(roster.AllArms()[0]), []byte(alternateRosterArm))
	changed, err := rosterdata.ParseValidated(payload)
	require.NoError(t, err)
	return storePolicy(store, payload, changed)
}

func storePolicy(store *servingMemoryStore, payload []byte, roster *rosterdata.Roster) policyregistry.PolicyObject {
	digest := policyregistry.Digest(payload)
	ref := policyregistry.ObjectRef{URI: testRegistryRoot + "/router_policy/v1/policies/sha256/" + digest + ".json", SHA256: digest, Generation: 1}
	store.policies[ref] = roster
	return policyregistry.PolicyObject{URI: ref.URI, SHA256: ref.SHA256, Generation: ref.Generation, SchemaVersion: roster.SchemaVersion}
}

func fixturePolicy(label string) policyregistry.PolicyObject {
	digest := policyregistry.Digest([]byte(label))
	return policyregistry.PolicyObject{URI: testRegistryRoot + "/router_policy/v1/policies/sha256/" + digest + ".json", SHA256: digest, Generation: 1, SchemaVersion: rosterdata.SchemaVersionPolicyV1}
}

func fixtureCode(candidate policyregistry.ObjectRef) policyregistry.CandidateCodeV4 {
	return policyregistry.CandidateCodeV4{
		Candidate: candidate, Project: "test-project", Region: "test-region",
		Router:      policyregistry.RevisionBinding{Name: "worker-0001", URL: "https://worker-0001.example", Audience: "https://worker.example", ImageDigest: fixtureRouterImage, Configuration: artifactRef("worker-config")},
		Attestation: artifactRef("binding-attestation"),
	}
}

// fixtureSet is a self-contained selection set whose candidate, classifier release and policies
// are referenced but not stored; it exercises activation and admission, not lane resolution.
func fixtureSet(label string) policyregistry.SelectionSetV4 {
	return policyregistry.SelectionSetV4{
		SchemaVersion: policyregistry.ServingSelectionSetV4, Target: policyregistry.TargetStable,
		Code:             fixtureCode(artifactStoredRef([]byte("candidate-" + label))),
		Classifier:       policyregistry.ClassifierServiceBinding{Release: artifactStoredRef([]byte("classifier-release")), EnabledVariants: []policy.ClassifierVariantID{policy.ClassifierVariantPrimary}},
		DefaultPolicy:    fixturePolicy("default-" + label),
		StrategyPolicies: map[router.Strategy]policyregistry.PolicyObject{},
		Profiles:         map[string]policyregistry.PolicyObject{},
	}
}

func selectionSetRef(t *testing.T, set policyregistry.SelectionSetV4) policyregistry.ObjectRef {
	t.Helper()
	return artifactStoredRef(servingPayload(t, set))
}

func selectionSetView(t *testing.T, set policyregistry.SelectionSetV4) policyregistry.SelectionSetView {
	t.Helper()
	return set.View(selectionSetRef(t, set))
}

func fixtureClassifierRelease(classOrder []string) policyregistry.ClassifierReleaseManifestV1 {
	packageSHA := strings.Repeat("b", 64)
	return policyregistry.ClassifierReleaseManifestV1{
		SchemaVersion: policyregistry.ServingClassifierReleaseV1,
		APIMajor:      policy.ClassifierAPIMajorV5, WireSchema: policy.SchemaVersionV5,
		Taxonomy: policyregistry.ClassifierTaxonomy{ClassOrder: classOrder, SHA256: policyregistry.TaxonomyDigest(classOrder)},
		Variants: map[policy.ClassifierVariantID]policyregistry.ClassifierVariantManifest{
			policy.ClassifierVariantPrimary: {
				Kind:       policyregistry.ClassifierVariantKindHMMPackage,
				ArtifactID: "hmm_router_sidecar_package_bbbbbbbbbbbbbbbb", ArtifactSHA256: packageSHA,
				PackageWeaveDataRef: &policyregistry.WeaveDataModelArtifactRef{
					DataID: "weave_model_artifact_test", DataKind: policyregistry.ClassifierModelArtifactDataKind,
					SchemaVersion: "hmm_router_classifier_package_v1", Version: "v1",
					StorageURI: "gs://model-artifacts/classifier.tar.gz", ContentSHA256: packageSHA,
					Role: policyregistry.ClassifierModelArtifactRoleTrainedPolicy, Required: true,
				},
				AuxiliaryModels:             map[string]policyregistry.ObjectRef{},
				SemanticConfigurationSHA256: strings.Repeat("a", 64),
				EmbeddingContractSHA256:     strings.Repeat("c", 64),
			},
		},
		RuntimeImageDigest: "sha256:" + strings.Repeat("6", 64),
		Provenance: policyregistry.ClassifierReleaseProvenance{
			RouterRevision: strings.Repeat("7", 40), WeaveRevision: strings.Repeat("8", 40),
			BuildAttestation: artifactRef("build-attestation"),
		},
	}
}

func fixtureCandidate() policyregistry.CandidateV3 {
	return policyregistry.CandidateV3{
		SchemaVersion:     policyregistry.ServingCandidateV3,
		RouterImageDigest: fixtureRouterImage,
		Requirements: policyregistry.CandidateRequirementsV3{
			RuntimeContract:    policyregistry.ManagedRuntimeContractV1,
			PolicySchema:       rosterdata.SchemaVersionPolicyV1,
			SupportedAPIMajors: []policy.ClassifierAPIMajor{policy.ClassifierAPIMajorV5},
		},
		Provenance: policyregistry.ServingProvenance{RouterRevision: strings.Repeat("2", 40), WeaveRevision: strings.Repeat("3", 40), BuildAttestation: artifactRef("build-attestation")},
	}
}

// publishComposition stores a complete stable-target selection set: candidate, classifier
// release with its runtime binding, and the default policy.
func publishComposition(t *testing.T, store *servingMemoryStore) policyregistry.SelectionSetV4 {
	t.Helper()
	legacy := validLoader(t)
	policyBytes, err := rosterdata.CanonicalBytes(legacy.policy)
	require.NoError(t, err)
	defaultPolicy := storePolicy(store, policyBytes, legacy.policy)
	candidateRef := store.publishArtifact(t, policyregistry.ServingCandidate, fixtureCandidate())
	releaseRef := store.publishArtifact(t, policyregistry.ServingClassifierReleases, fixtureClassifierRelease(legacy.policy.ClassOrder))
	store.putRuntimeBinding(t, releaseRef.SHA256, testRuntimeBinding(policyregistry.EnvironmentProd, releaseRef.SHA256))
	set := policyregistry.SelectionSetV4{
		SchemaVersion: policyregistry.ServingSelectionSetV4, Target: policyregistry.TargetStable,
		Code:             fixtureCode(candidateRef),
		Classifier:       policyregistry.ClassifierServiceBinding{Release: releaseRef, ServiceURL: "https://classifier.example", Audience: "https://classifier.example", EnabledVariants: []policy.ClassifierVariantID{policy.ClassifierVariantPrimary}},
		DefaultPolicy:    defaultPolicy,
		StrategyPolicies: map[router.Strategy]policyregistry.PolicyObject{},
		Profiles:         map[string]policyregistry.PolicyObject{},
	}
	store.publishArtifact(t, policyregistry.ServingSelectionSet, set)
	return set
}

// cohortFixture is a stored selection set whose two profiles share code but serve different rosters.
func cohortFixture(t *testing.T) (*servingMemoryStore, policyregistry.SelectionSetV4) {
	t.Helper()
	store, _, set := controllerFixture(t)
	set.Profiles = map[string]policyregistry.PolicyObject{profileKeyOne: set.DefaultPolicy, profileKeyTwo: publishRosterArm(t, store, set.DefaultPolicy)}
	return store, set
}

func cohortProposal(t *testing.T, store *servingMemoryStore, set policyregistry.SelectionSetV4, previous *policyregistry.ObjectRef, scope policyregistry.ChangeScope, profile string) policyregistry.DeploymentProposalV2 {
	t.Helper()
	return policyregistry.DeploymentProposalV2{SchemaVersion: policyregistry.ServingProposalV2, Target: set.Target, PreviousSelectionSet: previous,
		SelectionSet: store.publishArtifact(t, policyregistry.ServingSelectionSet, set), SourceCandidate: set.Code.Candidate, Scope: scope, ProfileKey: profile,
		Actor: "test-operator", Reason: "cohort configuration", RequestID: "synthetic-cohort-release", CreatedAt: servingEpoch,
		Evidence: []policyregistry.ObjectRef{artifactRef("evidence")}, WithdrawActivations: []string{}}
}
