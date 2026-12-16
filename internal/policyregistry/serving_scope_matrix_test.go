package policyregistry_test

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
)

func publishChangedPolicy(t *testing.T, store *servingMemoryStore, base *rosterdata.Roster, bonus float64) policyregistry.PolicyObject {
	t.Helper()
	payload, err := rosterdata.CanonicalBytes(base)
	require.NoError(t, err)
	changed, err := rosterdata.ParseValidated(payload)
	require.NoError(t, err)
	changed.Preferences.PreferredModelBonus = bonus
	payload, err = rosterdata.CanonicalBytes(changed)
	require.NoError(t, err)
	return storePolicy(store, payload, changed)
}

func permissiveController(t *testing.T, store *servingMemoryStore) *policyregistry.ServingController {
	t.Helper()
	controller, err := policyregistry.NewServingController(
		store,
		preparedValidator(func(context.Context, policyregistry.PreparedSelection) error { return nil }),
		func() time.Time { return servingEpoch },
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	require.NoError(t, err)
	return controller
}

func TestServingProposalScopeMatrixRetainsOutOfScopeComponents(t *testing.T) {
	ctx := context.Background()
	store, initialSet := cohortFixture(t)
	controller := permissiveController(t, store)
	initial, err := controller.Activate(ctx, store.publishArtifact(t, policyregistry.ServingProposal, cohortProposal(t, store, initialSet, nil, policyregistry.ChangeFull, "")), "workflow")
	require.NoError(t, err)
	forward := func(scope policyregistry.ChangeScope, set policyregistry.SelectionSetV4, source policyregistry.ObjectRef, profile string) policyregistry.DeploymentProposalV2 {
		proposal := cohortProposal(t, store, set, &initial.Activation.SelectionSet, scope, profile)
		proposal.SourceCandidate = source
		return proposal
	}
	candidate := fixtureCandidate()
	basePolicy := store.policies[policyregistry.ObjectRef{URI: initialSet.DefaultPolicy.URI, SHA256: initialSet.DefaultPolicy.SHA256, Generation: initialSet.DefaultPolicy.Generation}]

	rosterSet := initialSet
	rosterSet.DefaultPolicy = publishChangedPolicy(t, store, basePolicy, 0.65)
	require.NoError(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeRoster, rosterSet, initialSet.Code.Candidate, "")), "a roster update changes only the selection-owned policy")
	reattested := candidate
	reattested.Provenance.WeaveRevision = strings.Repeat("9", 40)
	rosterWithNewCandidate := rosterSet
	rosterWithNewCandidate.Code.Candidate = store.publishArtifact(t, policyregistry.ServingCandidate, reattested)
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeRoster, rosterWithNewCandidate, initialSet.Code.Candidate, "")), "retain the exact code candidate")
	rosterWithProfileChange := rosterSet
	rosterWithProfileChange.Profiles = maps.Clone(rosterSet.Profiles)
	rosterWithProfileChange.Profiles[profileKeyTwo] = rosterSet.DefaultPolicy
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeRoster, rosterWithProfileChange, initialSet.Code.Candidate, "")), "retain destination profile revisions")

	profileSet := initialSet
	profileSet.Profiles = maps.Clone(initialSet.Profiles)
	profileSet.Profiles[profileKeyOne] = publishChangedPolicy(t, store, basePolicy, 0.75)
	require.NoError(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeProfile, profileSet, initialSet.Code.Candidate, profileKeyOne)))
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeProfile, profileSet, initialSet.Code.Candidate, profileKeyTwo)), "out-of-scope customer tuple")
	withoutProfile := profileSet
	withoutProfile.Profiles = map[string]policyregistry.PolicyObject{profileKeyOne: profileSet.Profiles[profileKeyOne]}
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeProfile, withoutProfile, initialSet.Code.Candidate, profileKeyOne)), "cannot be removed")

	release := fixtureClassifierRelease(basePolicy.ClassOrder)
	release.RuntimeImageDigest = "sha256:" + strings.Repeat("5", 64)
	classifierSet := initialSet
	classifierSet.Classifier.Release = store.publishArtifact(t, policyregistry.ServingClassifierReleases, release)
	classifierBinding := testRuntimeBinding(policyregistry.EnvironmentProd, classifierSet.Classifier.Release.SHA256)
	store.putRuntimeBinding(t, classifierSet.Classifier.Release.SHA256, classifierBinding)
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeClassifier, classifierSet, initialSet.Code.Candidate, "")), "classifier runtime binding differs")
	classifierBinding["image_digest"] = release.RuntimeImageDigest
	store.putRuntimeBinding(t, classifierSet.Classifier.Release.SHA256, classifierBinding)
	require.NoError(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeClassifier, classifierSet, initialSet.Code.Candidate, "")))
	classifierWithNewCandidate := classifierSet
	classifierWithNewCandidate.Code.Candidate = rosterWithNewCandidate.Code.Candidate
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeClassifier, classifierWithNewCandidate, initialSet.Code.Candidate, "")), "retain destination Router candidate")
	classifierWithRoster := classifierSet
	classifierWithRoster.DefaultPolicy = rosterSet.DefaultPolicy
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeClassifier, classifierWithRoster, initialSet.Code.Candidate, "")), "retain destination Router candidate")

	routerCandidate := candidate
	routerCandidate.RouterImageDigest = "sha256:" + strings.Repeat("6", 64)
	routerCandidate.Requirements = policyregistry.BuiltRouterCandidateRequirements()
	routerCandidateRef := store.publishArtifact(t, policyregistry.ServingCandidate, routerCandidate)
	routerSet := initialSet
	routerSet.Code.Candidate = routerCandidateRef
	routerSet.Code.Router.Name, routerSet.Code.Router.ImageDigest = "worker-0002", routerCandidate.RouterImageDigest
	require.NoError(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeRouter, routerSet, routerCandidateRef, "")))
	routerWithClassifier := routerSet
	routerWithClassifier.Classifier = classifierSet.Classifier
	require.Error(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeRouter, routerWithClassifier, routerCandidateRef, "")), "a router proposal cannot change the classifier selection")

	fullSet := routerSet
	fullSet.Profiles = maps.Clone(routerSet.Profiles)
	fullSet.Profiles[profileKeyTwo] = rosterSet.DefaultPolicy
	require.ErrorContains(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeFull, fullSet, routerCandidateRef, "")), "retain destination profile revisions", "a full promotion never rewrites a registered profile's policy")
	require.NoError(t, controller.ValidateProposal(ctx, forward(policyregistry.ChangeFull, routerSet, routerCandidateRef, "")))
}

func TestServingProposalTargetMatrixRejectsCrossTargetSelections(t *testing.T) {
	for _, target := range []policyregistry.ServingTarget{policyregistry.TargetStable, policyregistry.TargetInternal, policyregistry.TargetBeta} {
		t.Run(string(target), func(t *testing.T) {
			store, _, set := controllerFixture(t)
			set.Target = target
			controller := permissiveController(t, store)
			proposal := storedProposal(t, store, policyregistry.ServingStateSnapshot{}, set, servingEpoch)
			require.NoError(t, controller.ValidateProposal(context.Background(), proposal))
			wrongTarget := policyregistry.TargetStable
			if target == wrongTarget {
				wrongTarget = policyregistry.TargetInternal
			}
			proposal.Target = wrongTarget
			require.ErrorContains(t, controller.ValidateProposal(context.Background(), proposal), "targets differ")
		})
	}
}

func TestServingProposalRejectsInternalOnlyVariantsOutsideInternalTarget(t *testing.T) {
	set := fixtureSet("qwen")
	set.Classifier.EnabledVariants = []policy.ClassifierVariantID{policy.ClassifierVariantPrimary, policy.ClassifierVariantQwen}
	require.ErrorContains(t, set.Validate(testRegistryRoot), "internal-only variant")
	set.Target = policyregistry.TargetInternal
	require.NoError(t, set.Validate(testRegistryRoot))
}
