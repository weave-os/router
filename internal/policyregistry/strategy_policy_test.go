package policyregistry_test

import (
	"context"
	"strings"
	"testing"

	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"

	"github.com/stretchr/testify/require"
)

func TestServingCandidatePinsAnIndependentQwenRoster(t *testing.T) {
	store, _, set := controllerFixture(t)
	strategyPolicy := publishRosterArm(t, store, set.DefaultPolicy)
	release := fixtureClassifierRelease(store.policies[policyregistry.ObjectRef{URI: set.DefaultPolicy.URI, SHA256: set.DefaultPolicy.SHA256, Generation: set.DefaultPolicy.Generation}].ClassOrder)
	release.Variants[policy.ClassifierVariantQwen] = policyregistry.ClassifierVariantManifest{
		Kind: policyregistry.ClassifierVariantKindQwenBundle, ArtifactID: "qwen-test",
		ArtifactSHA256: strings.Repeat("d", 64), BundleSHA256: strings.Repeat("d", 64),
		AuxiliaryModels: map[string]policyregistry.ObjectRef{}, SemanticConfigurationSHA256: strings.Repeat("f", 64),
	}
	set.Target = policyregistry.TargetInternal
	set.Classifier.Release = store.publishArtifact(t, policyregistry.ServingClassifierReleases, release)
	store.putRuntimeBinding(t, set.Classifier.Release.SHA256, testRuntimeBinding(policyregistry.EnvironmentProd, set.Classifier.Release.SHA256))
	set.Classifier.EnabledVariants = []policy.ClassifierVariantID{policy.ClassifierVariantPrimary, policy.ClassifierVariantQwen}
	set.StrategyPolicies = map[router.Strategy]policyregistry.PolicyObject{router.StrategyHMMQwen: strategyPolicy}
	store.publishArtifact(t, policyregistry.ServingSelectionSet, set)
	selection := selectionSetView(t, set).Default

	var received policyregistry.Candidate
	cache, err := policyregistry.NewServingRuntimeCache(store, func(_ context.Context, runtime policyregistry.Candidate) (map[router.Strategy]router.Router, error) {
		received = runtime
		return map[router.Strategy]router.Router{
			router.StrategyHMM:     stubRouter{},
			router.StrategyHMMQwen: stubRouter{},
		}, nil
	})
	require.NoError(t, err)
	snapshot, err := cache.Snapshot(context.Background(), policyregistry.SessionReleaseBinding{
		Target:    set.Target,
		Selection: selection,
	})
	require.NoError(t, err)
	require.Equal(t, set.DefaultPolicy, received.Release.Policy)
	qwenPolicy, exists := received.StrategyPolicies[router.StrategyHMMQwen]
	require.True(t, exists)
	require.Equal(t, strategyPolicy.SHA256, qwenPolicy.Reference.SHA256)
	require.Equal(t, []string{alternateRosterArm}, qwenPolicy.Roster.AllArms())
	require.Equal(t, []string{alternateRosterArm}, snapshot.StrategyPolicies[router.StrategyHMMQwen].Roster.AllArms())

	source := policyregistry.AdmittedRosterSource{}
	for _, strategy := range []router.Strategy{router.StrategyHMM, router.StrategyHMMBeta, router.StrategyHMMQwen} {
		t.Run(string(strategy), func(t *testing.T) {
			ctx := router.WithStrategy(policyregistry.WithServingSnapshot(context.Background(), snapshot), strategy)
			expectedRoster, expectedReference := snapshot.Policy, set.DefaultPolicy
			if strategy == router.StrategyHMMQwen {
				expectedRoster, expectedReference = qwenPolicy.Roster, strategyPolicy
			}
			arms, err := source.Roster(ctx, strategy)
			require.NoError(t, err)
			require.Equal(t, expectedRoster.AllArms(), arms)
			distribution, err := source.DistributionRoster(ctx, strategy)
			require.NoError(t, err)
			require.Same(t, expectedRoster, distribution)
			clusters, err := source.ClusterRoster(ctx, strategy)
			require.NoError(t, err)
			require.Equal(t, expectedReference.SHA256, clusters.PolicySHA256)
		})
	}
	require.Equal(t, set.DefaultPolicy, snapshot.Release.Policy, "strategy discovery must not mutate the default snapshot")

	t.Run("strategy policy requires an enabled classifier variant", func(t *testing.T) {
		invalid := set
		invalid.Classifier.EnabledVariants = []policy.ClassifierVariantID{policy.ClassifierVariantPrimary}
		store.publishArtifact(t, policyregistry.ServingSelectionSet, invalid)
		_, err := policyregistry.ReadPreparedSelection(context.Background(), store, invalid.Target, "", selectionSetView(t, invalid).Default)
		require.ErrorContains(t, err, "strategy variant")
	})
	t.Run("incompatible strategy taxonomy fails closed", func(t *testing.T) {
		incompatible := *qwenPolicy.Roster
		incompatible.ClassOrder = []string{"unknown-class"}
		reference := policyregistry.ObjectRef{URI: strategyPolicy.URI, SHA256: strategyPolicy.SHA256, Generation: strategyPolicy.Generation}
		store.policies[reference] = &incompatible
		_, err := policyregistry.ReadPreparedSelection(context.Background(), store, set.Target, "", selection)
		require.ErrorContains(t, err, "does not match classifier schema and taxonomy")
	})
}
