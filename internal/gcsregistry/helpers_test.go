package gcsregistry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"weave-os/router/internal/policyregistry"
)

const (
	testBucket  = "registry-bucket"
	testPrefix  = "weave/policy"
	testRoot    = "gs://registry-bucket/weave/policy"
	testDigest  = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	otherDigest = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

func pureRegistry() *Registry {
	return &Registry{bucketName: testBucket, prefix: testPrefix, rootURI: testRoot}
}

func TestParseRegistryURI(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		uri    string
		bucket string
		prefix string
		err    string
	}{
		{name: "bucket and prefix", uri: "gs://registry-bucket/weave/policy", bucket: testBucket, prefix: testPrefix},
		{name: "trims space and a trailing slash", uri: "  gs://registry-bucket/weave/policy/ \n", bucket: testBucket, prefix: testPrefix},
		{name: "trims repeated trailing slashes", uri: "gs://registry-bucket/weave/policy///", bucket: testBucket, prefix: testPrefix},
		{name: "preserves bucket case and nested prefix", uri: "gs://Bucket/A/B", bucket: "Bucket", prefix: "A/B"},
		{name: "accepts a dot file prefix", uri: "gs://registry-bucket/.hidden", bucket: testBucket, prefix: ".hidden"},
		{name: "collapses a slash immediately after the bucket", uri: "gs://registry-bucket//weave/policy", bucket: testBucket, prefix: testPrefix},
		{name: "keeps a query in the prefix", uri: "gs://registry-bucket/weave/policy?generation=1", bucket: testBucket, prefix: "weave/policy?generation=1"},
		{name: "keeps a fragment in the prefix", uri: "gs://registry-bucket/weave/policy#frag", bucket: testBucket, prefix: "weave/policy#frag"},
		{name: "empty", uri: "", err: `invalid GCS URI ""`},
		{name: "whitespace only", uri: "   ", err: `invalid GCS URI ""`},
		{name: "non gs scheme", uri: "https://registry-bucket/weave/policy", err: `invalid GCS URI "https://registry-bucket/weave/policy"`},
		{name: "scheme is case sensitive", uri: "GS://registry-bucket/weave/policy", err: `invalid GCS URI "GS://registry-bucket/weave/policy"`},
		{name: "bucket only", uri: "gs://registry-bucket", err: `invalid GCS object URI "gs://registry-bucket"`},
		{name: "bucket slash trims to bucket only", uri: "gs://registry-bucket/", err: `invalid GCS object URI "gs://registry-bucket"`},
		{name: "empty bucket", uri: "gs:///weave/policy", err: `invalid GCS object URI "gs:///weave/policy"`},
		{name: "scheme with no bucket", uri: "gs://", err: `invalid GCS URI "gs:"`},
		{name: "empty path segment", uri: "gs://registry-bucket/weave//policy", err: `invalid GCS object path "weave//policy"`},
		{name: "parent segment", uri: "gs://registry-bucket/foo/../bar", err: `invalid GCS object path "foo/../bar"`},
		{name: "dotdot inside a segment", uri: "gs://registry-bucket/foo/bar..baz", err: `invalid GCS object path "foo/bar..baz"`},
		{name: "dotdot at the start of the prefix", uri: "gs://registry-bucket/..hidden", err: `invalid GCS object path "..hidden"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bucket, prefix, err := parseRegistryURI(tt.uri)
			if tt.err != "" {
				require.EqualError(t, err, tt.err)
				require.Empty(t, bucket)
				require.Empty(t, prefix)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.bucket, bucket)
			require.Equal(t, tt.prefix, prefix)
		})
	}
}

func TestNewRegistry(t *testing.T) {
	t.Parallel()
	registry, err := NewRegistry(nil, testRoot)
	require.Nil(t, registry)
	require.EqualError(t, err, "router policy registry requires a storage client")

	registry, err = NewRegistry(nil, "not a uri")
	require.Nil(t, registry)
	require.EqualError(t, err, "router policy registry requires a storage client")

	client, err := storage.NewClient(context.Background(), option.WithoutAuthentication(), option.WithEndpoint("http://127.0.0.1:1"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	registry, err = NewRegistry(client, "gs://registry-bucket/weave//policy")
	require.Nil(t, registry)
	require.EqualError(t, err, `invalid GCS object path "weave//policy"`)

	registry, err = NewRegistry(client, "  gs://registry-bucket/weave/policy/ ")
	require.NoError(t, err)
	require.Equal(t, client, registry.client)
	require.NotNil(t, registry.bucket)
	require.Equal(t, testBucket, registry.bucketName)
	require.Equal(t, testPrefix, registry.prefix)
	require.Equal(t, testRoot, registry.RootURI())
	require.Equal(t, testRoot, registry.rootURI)
}

func TestObjectURIAndName(t *testing.T) {
	t.Parallel()
	registry := pureRegistry()
	require.Equal(t, "gs://registry-bucket/weave/policy/head.json", registry.objectURI(testPrefix+"/head.json"))
	require.Equal(t, "gs://registry-bucket/weave/policy/a b.json", registry.objectURI(testPrefix+"/a b.json"))
	require.Equal(t, "gs://registry-bucket/", registry.objectURI(""))

	tests := []struct {
		name string
		uri  string
		want string
		err  string
	}{
		{name: "object under the prefix", uri: testRoot + "/head.json", want: testPrefix + "/head.json"},
		{name: "nested object", uri: testRoot + "/a/b.json", want: testPrefix + "/a/b.json"},
		{name: "trims a trailing slash", uri: testRoot + "/a/", want: testPrefix + "/a"},
		{name: "other bucket", uri: "gs://other-bucket/weave/policy/head.json", err: "router policy object is outside configured registry"},
		{name: "other prefix", uri: "gs://registry-bucket/other/head.json", err: "router policy object is outside configured registry"},
		{name: "prefix without a child", uri: testRoot, err: "router policy object is outside configured registry"},
		{name: "prefix with only a slash", uri: testRoot + "/", err: "router policy object is outside configured registry"},
		{name: "prefix sibling", uri: "gs://registry-bucket/weave/policy-extra/head.json", err: "router policy object is outside configured registry"},
		{name: "not a gs uri", uri: "http://registry-bucket/weave/policy/head.json", err: `invalid GCS URI "http://registry-bucket/weave/policy/head.json"`},
		{name: "empty", uri: "", err: `invalid GCS URI ""`},
		{name: "parent segment", uri: testRoot + "/../secret", err: `invalid GCS object path "weave/policy/../secret"`},
		{name: "empty path segment", uri: testRoot + "/a//b.json", err: `invalid GCS object path "weave/policy/a//b.json"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			name, err := registry.objectName(tt.uri)
			if tt.err != "" {
				require.EqualError(t, err, tt.err)
				require.Empty(t, name)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, name)
		})
	}
}

func TestHeadAndServingObjectNames(t *testing.T) {
	t.Parallel()
	registry := pureRegistry()
	require.Equal(t, testPrefix+"/runtime_state/router_policy/v1/environments/prod-01/lanes/stable/head.json", registry.headObjectName(policyregistry.EnvironmentProd, policyregistry.LaneStable))
	require.Equal(t, testPrefix+"/runtime_state/router_policy/v1/environments/prod-01/lanes/beta/head.json", registry.headObjectName(policyregistry.EnvironmentProd, policyregistry.LaneBeta))
	require.Equal(t, testPrefix+"/runtime_state/router_policy/v1/environments/staging-01/lanes/stable/head.json", registry.headObjectName(policyregistry.EnvironmentStaging, policyregistry.LaneStable))
	require.Equal(t, testPrefix+"/runtime_state/router_policy/v1/environments/staging-01/lanes/beta/head.json", registry.headObjectName(policyregistry.EnvironmentStaging, policyregistry.LaneBeta))
	require.Equal(t, testPrefix+"/runtime_state/router_policy/v1/environments/nope/lanes/canary/head.json", registry.headObjectName("nope", "canary"))
	require.Equal(t, testPrefix+"/runtime_state/router_policy/v1/environments//lanes//head.json", registry.headObjectName("", ""))

	tests := []struct {
		target policyregistry.ServingTarget
		state  string
		legacy string
	}{
		{policyregistry.TargetStaging, testPrefix + "/state/staging-01/staging.json", testPrefix + "/runtime_state/router_serving/v1/targets/staging-01/staging/state.json"},
		{policyregistry.TargetStable, testPrefix + "/state/prod-01/prod/stable.json", testPrefix + "/runtime_state/router_serving/v1/targets/prod-01/prod/stable/state.json"},
		{policyregistry.TargetInternal, testPrefix + "/state/prod-01/prod/weave-internal.json", testPrefix + "/runtime_state/router_serving/v1/targets/prod-01/prod/weave-internal/state.json"},
		{policyregistry.TargetBeta, testPrefix + "/state/prod-01/prod/beta.json", testPrefix + "/runtime_state/router_serving/v1/targets/prod-01/prod/beta/state.json"},
	}
	for _, tt := range tests {
		t.Run(string(tt.target), func(t *testing.T) {
			t.Parallel()
			state, err := registry.servingStateName(tt.target)
			require.NoError(t, err)
			require.Equal(t, tt.state, state)
			legacy, err := registry.servingLegacyStateName(tt.target)
			require.NoError(t, err)
			require.Equal(t, tt.legacy, legacy)
		})
	}

	for _, target := range []policyregistry.ServingTarget{"", "prod", "staging/stable", "PROD/STABLE"} {
		t.Run("reject "+string(target), func(t *testing.T) {
			t.Parallel()
			state, err := registry.servingStateName(target)
			require.EqualError(t, err, fmt.Sprintf("unsupported managed target %q", target))
			require.Empty(t, state)
			legacy, err := registry.servingLegacyStateName(target)
			require.EqualError(t, err, fmt.Sprintf("unsupported managed target %q", target))
			require.Empty(t, legacy)
		})
	}
}

func TestReadExactRejectsInvalidReferences(t *testing.T) {
	t.Parallel()
	registry := pureRegistry()
	releasePrefix := "router_policy/v1/releases/sha256/"
	matchingRelease := testRoot + "/" + releasePrefix + testDigest + ".json"
	tests := []struct {
		name   string
		ref    policyregistry.ObjectRef
		prefix string
		err    string
	}{
		{name: "empty digest", ref: policyregistry.ObjectRef{SHA256: "", Generation: 4, URI: matchingRelease}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "short digest", ref: policyregistry.ObjectRef{SHA256: testDigest[:63], Generation: 4, URI: matchingRelease}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "uppercase digest", ref: policyregistry.ObjectRef{SHA256: "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF", Generation: 4, URI: matchingRelease}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "non hex digest", ref: policyregistry.ObjectRef{SHA256: "gggggggggggggggggggggggggggggggggggggggggggggggggggggggggggggggg", Generation: 4, URI: matchingRelease}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "zero generation", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 0, URI: matchingRelease}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "negative generation", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: -5, URI: matchingRelease}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "digest check runs before the uri check", ref: policyregistry.ObjectRef{SHA256: "bad", Generation: -1, URI: "not-a-uri"}, prefix: releasePrefix, err: "immutable object reference has invalid digest or generation"},
		{name: "outside the registry", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: "gs://other-bucket/weave/policy/" + releasePrefix + testDigest + ".json"}, prefix: releasePrefix, err: "router policy object is outside configured registry"},
		{name: "wrong namespace", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: testRoot + "/not-a-release/" + testDigest + ".json"}, prefix: releasePrefix, err: "immutable object URI does not match its digest path"},
		{name: "namespace sibling", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: testRoot + "/router_policy/v1/releases/sha256extra/" + testDigest + ".json"}, prefix: releasePrefix, err: "immutable object URI does not match its digest path"},
		{name: "digest filename mismatch", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: testRoot + "/" + releasePrefix + otherDigest + ".json"}, prefix: releasePrefix, err: "immutable object URI does not match its digest path"},
		{name: "missing json suffix", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: testRoot + "/" + releasePrefix + testDigest}, prefix: releasePrefix, err: "immutable object URI does not match its digest path"},
		{name: "json suffix with a trailing segment", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: testRoot + "/" + releasePrefix + testDigest + ".json/extra"}, prefix: releasePrefix, err: "immutable object URI does not match its digest path"},
		{name: "policy path is not a release path", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: testRoot + "/" + policyregistry.PolicyObjectPrefix + testDigest + ".json"}, prefix: releasePrefix, err: "immutable object URI does not match its digest path"},
		{name: "release path is not a policy path", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 4, URI: matchingRelease}, prefix: policyregistry.PolicyObjectPrefix, err: "immutable object URI does not match its digest path"},
		{name: "max generation still rejects a bad uri", ref: policyregistry.ObjectRef{SHA256: testDigest, Generation: 1<<63 - 1, URI: "http://example"}, prefix: releasePrefix, err: `invalid GCS URI "http://example"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			payload, err := registry.readExact(t.Context(), tt.ref, tt.prefix)
			require.EqualError(t, err, tt.err)
			require.Nil(t, payload)
		})
	}
}

func TestPublicReadersUseTheirContentAddressedPrefix(t *testing.T) {
	t.Parallel()
	registry := pureRegistry()
	release := policyregistry.ObjectRef{SHA256: testDigest, Generation: 2, URI: testRoot + "/router_policy/v1/releases/sha256/" + testDigest + ".json"}
	policy := policyregistry.ObjectRef{SHA256: testDigest, Generation: 2, URI: testRoot + "/" + policyregistry.PolicyObjectPrefix + testDigest + ".json"}
	invalid := policyregistry.ObjectRef{SHA256: testDigest, Generation: 0, URI: release.URI}

	ctx := t.Context()
	_, err := registry.ReadRelease(ctx, policy)
	require.EqualError(t, err, "immutable object URI does not match its digest path")
	_, err = registry.ReadPolicy(ctx, release)
	require.EqualError(t, err, "immutable object URI does not match its digest path")
	_, err = registry.ReadServingPolicy(ctx, release)
	require.EqualError(t, err, "immutable object URI does not match its digest path")
	payload, err := registry.ReadPolicyPayload(ctx, release)
	require.EqualError(t, err, "immutable object URI does not match its digest path")
	require.Nil(t, payload)

	for _, read := range []struct {
		name string
		call func(context.Context) error
	}{
		{name: "release", call: func(ctx context.Context) error { _, err := registry.ReadRelease(ctx, invalid); return err }},
		{name: "policy", call: func(ctx context.Context) error { _, err := registry.ReadPolicy(ctx, invalid); return err }},
		{name: "serving policy", call: func(ctx context.Context) error { _, err := registry.ReadServingPolicy(ctx, invalid); return err }},
		{name: "policy payload", call: func(ctx context.Context) error {
			_, err := registry.ReadPolicyPayload(ctx, invalid)
			return err
		}},
	} {
		t.Run(read.name, func(t *testing.T) {
			t.Parallel()
			require.EqualError(t, read.call(t.Context()), "immutable object reference has invalid digest or generation")
		})
	}
}

func TestReadGuardsRejectBeforeStorage(t *testing.T) {
	t.Parallel()
	registry := pureRegistry()
	ctx := t.Context()

	_, err := registry.ReadHead(ctx, "nope", policyregistry.LaneStable)
	require.EqualError(t, err, `unsupported router policy environment "nope"`)
	_, err = registry.ReadHead(ctx, policyregistry.EnvironmentProd, "canary")
	require.EqualError(t, err, `unsupported router policy lane "canary"`)
	_, err = registry.ReadHead(ctx, "", policyregistry.LaneBeta)
	require.EqualError(t, err, `unsupported router policy environment ""`)

	_, err = registry.ReadClassifierRuntimeBinding(ctx, "dev", "bad")
	require.EqualError(t, err, "classifier runtime binding requires a release digest")
	_, err = registry.ReadClassifierRuntimeBinding(ctx, policyregistry.EnvironmentProd, testDigest[:63])
	require.EqualError(t, err, "classifier runtime binding requires a release digest")
	_, err = registry.ReadClassifierRuntimeBinding(ctx, "dev", testDigest)
	require.EqualError(t, err, `unsupported classifier runtime environment "dev"`)
	_, err = registry.ReadClassifierRuntimeBinding(ctx, "", testDigest)
	require.EqualError(t, err, `unsupported classifier runtime environment ""`)

	_, err = registry.ServingRef(ctx, "nope", "bad")
	require.EqualError(t, err, "invalid serving digest")
	_, err = registry.ServingRef(ctx, "", testDigest)
	require.EqualError(t, err, `unsupported serving object kind ""`)
	_, err = registry.ServingRef(ctx, "unknown", testDigest)
	require.EqualError(t, err, `unsupported serving object kind "unknown"`)

	_, err = registry.ReadServingState(ctx, "")
	require.EqualError(t, err, `unsupported managed target ""`)
	_, err = registry.ReadServingState(ctx, "prod")
	require.EqualError(t, err, `unsupported managed target "prod"`)

	_, err = registry.CompareAndSwapServingState(ctx, policyregistry.ServingControlState{Target: "nope"}, -1)
	require.EqualError(t, err, "negative expected serving generation")
	_, err = registry.CompareAndSwapServingState(ctx, policyregistry.ServingControlState{}, 0)
	require.EqualError(t, err, `unsupported managed target ""`)
	_, err = registry.CompareAndSwapServingState(ctx, policyregistry.ServingControlState{Target: policyregistry.TargetStaging}, 4)
	require.EqualError(t, err, "invalid serving control-state schema, target or sequence")

	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{})
	require.EqualError(t, err, "artifact reference requires a digest and positive storage generation")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 0, URI: "gs://bucket/obj"})
	require.EqualError(t, err, "artifact reference requires a digest and positive storage generation")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: -1, URI: "gs://bucket/obj"})
	require.EqualError(t, err, "artifact reference requires a digest and positive storage generation")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "https://example.com/obj"})
	require.EqualError(t, err, "artifact reference must be a credential-free GCS object URI")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://bucket/obj?x=1"})
	require.EqualError(t, err, "artifact reference must be a credential-free GCS object URI")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://user:pass@bucket/obj"})
	require.EqualError(t, err, "artifact reference must be a credential-free GCS object URI")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://bucket/obj#frag"})
	require.EqualError(t, err, "artifact reference must be a credential-free GCS object URI")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://bucket"})
	require.EqualError(t, err, "artifact reference must be a credential-free GCS object URI")
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://bucket/a/../b"})
	require.EqualError(t, err, `invalid GCS object path "a/../b"`)
	err = registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://bucket/"})
	require.EqualError(t, err, `invalid GCS object URI "gs://bucket/"`)

	folded := map[policyregistry.ServingKind]policyregistry.ServingKind{
		policyregistry.ServingReleases:      policyregistry.ServingCandidate,
		policyregistry.ServingClassifiers:   policyregistry.ServingCandidate,
		policyregistry.ServingBindings:      policyregistry.ServingSelectionSet,
		policyregistry.ServingProfiles:      policyregistry.ServingSelectionSet,
		policyregistry.ServingSelectionSets: policyregistry.ServingSelectionSet,
		policyregistry.ServingProposals:     policyregistry.ServingProposal,
	}
	for kind, into := range folded {
		_, err = registry.PublishServingManifest(ctx, kind, []byte(`{}`))
		require.EqualError(t, err, fmt.Sprintf("serving kind %q is read-only: folded into %q", kind, into))
	}
	_, err = registry.PublishServingManifest(ctx, "nope", []byte(`{}`))
	require.EqualError(t, err, `unsupported serving object kind "nope"`)
	_, err = registry.PublishServingManifest(ctx, policyregistry.ServingCandidate, []byte(`not-json`))
	require.ErrorContains(t, err, "read serving manifest schema")
	_, err = registry.PublishServingManifest(ctx, policyregistry.ServingCandidate, []byte(`{}`))
	require.EqualError(t, err, "serving manifest declares no schema_version")
	_, err = registry.PublishServingManifest(ctx, policyregistry.ServingCandidate, []byte(`null`))
	require.EqualError(t, err, "serving manifest declares no schema_version")
	_, err = registry.PublishServingManifest(ctx, policyregistry.ServingSelectionSet, []byte(`{"schema_version":"nope"}`))
	require.EqualError(t, err, `schema "nope" is not a selection_set manifest`)
	_, err = registry.PublishServingManifest(ctx, policyregistry.ServingCandidate, nil)
	require.ErrorContains(t, err, "read serving manifest schema")
}

func TestClassifyStorageError(t *testing.T) {
	t.Parallel()
	notExist := fmt.Errorf("stat object: %w", storage.ErrObjectNotExist)
	precondition := fmt.Errorf("commit: %w", &googleapi.Error{Code: http.StatusPreconditionFailed, Message: "generation mismatch"})
	joined := errors.Join(errors.New("other"), &googleapi.Error{Code: http.StatusPreconditionFailed})
	unavailable := fmt.Errorf("upstream: %w", &googleapi.Error{Code: http.StatusServiceUnavailable, Message: "unavailable"})
	plain := errors.New("boom")

	tests := []struct {
		name         string
		err          error
		action       string
		wantNotFound bool
		wantConflict bool
		want         string
	}{
		{name: "missing object", err: storage.ErrObjectNotExist, action: "read lane-head attributes", wantNotFound: true, want: "read lane-head attributes: router policy registry object not found"},
		{name: "wrapped missing object", err: notExist, action: "open router policy object", wantNotFound: true, want: "open router policy object: router policy registry object not found"},
		{name: "precondition", err: precondition, action: "commit immutable router policy object", wantConflict: true, want: "commit immutable router policy object: router policy lane-head generation conflict"},
		{name: "joined precondition", err: joined, action: "write serving control state", wantConflict: true, want: "write serving control state: router policy lane-head generation conflict"},
		{name: "raw not found status is not the sentinel", err: &googleapi.Error{Code: http.StatusNotFound, Message: "missing"}, action: "open", want: "open: googleapi: Error 404: missing"},
		{name: "unavailable", err: unavailable, action: "open router policy object", want: "open router policy object: upstream: googleapi: Error 503: unavailable"},
		{name: "plain", err: plain, action: "read immutable object attributes", want: "read immutable object attributes: boom"},
		{name: "already not found", err: policyregistry.ErrNotFound, action: "read", wantNotFound: true, want: "read: router policy registry object not found"},
		{name: "already conflict", err: policyregistry.ErrConflict, action: "read", wantConflict: true, want: "read: router policy lane-head generation conflict"},
		{name: "text that mentions 412", err: errors.New("412 precondition failed"), action: "commit", want: "commit: 412 precondition failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := classifyStorageError(tt.action, tt.err)
			require.EqualError(t, got, tt.want)
			if tt.wantNotFound {
				require.ErrorIs(t, got, policyregistry.ErrNotFound)
			} else {
				require.NotErrorIs(t, got, policyregistry.ErrNotFound)
			}
			if tt.wantConflict {
				require.ErrorIs(t, got, policyregistry.ErrConflict)
			} else {
				require.NotErrorIs(t, got, policyregistry.ErrConflict)
			}
			require.NotErrorIs(t, got, storage.ErrObjectNotExist)
			if tt.wantNotFound || tt.wantConflict {
				var apiErr *googleapi.Error
				require.NotErrorAs(t, got, &apiErr)
			}
		})
	}
}

func TestIsPreconditionFailure(t *testing.T) {
	t.Parallel()
	require.False(t, isPreconditionFailure(nil))
	require.False(t, isPreconditionFailure(storage.ErrObjectNotExist))
	require.False(t, isPreconditionFailure(errors.New("412 precondition failed")))
	require.False(t, isPreconditionFailure(codedError(http.StatusPreconditionFailed)))
	require.False(t, isPreconditionFailure(&googleapi.Error{Code: http.StatusNotFound}))
	require.False(t, isPreconditionFailure(&googleapi.Error{Code: http.StatusConflict}))
	require.True(t, isPreconditionFailure(&googleapi.Error{Code: http.StatusPreconditionFailed}))
	require.True(t, isPreconditionFailure(fmt.Errorf("wrap: %w", &googleapi.Error{Code: http.StatusPreconditionFailed, Message: "mismatch"})))
	require.True(t, isPreconditionFailure(errors.Join(errors.New("nope"), &googleapi.Error{Code: http.StatusPreconditionFailed})))
}

type codedError int

func (c codedError) Error() string { return "coded" }
