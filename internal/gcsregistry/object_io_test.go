package gcsregistry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"weave-os/router/internal/policyregistry"
)

type storedObject struct {
	generation int64
	body       []byte
}

type fakeGCS struct {
	mu       sync.Mutex
	objects  map[string]storedObject
	status   int
	requests []string
}

func (f *fakeGCS) put(name string, generation int64, body []byte) {
	if f.objects == nil {
		f.objects = make(map[string]storedObject)
	}
	f.objects[name] = storedObject{generation: generation, body: body}
}

func (f *fakeGCS) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func (f *fakeGCS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	if decoded, unescapeErr := url.PathUnescape(path); unescapeErr == nil {
		path = decoded
	}
	f.requests = append(f.requests, r.Method+" "+path+"?"+r.URL.RawQuery)
	w.Header().Set("Content-Type", "application/json")
	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, `{"error":{"code":`+strconv.Itoa(f.status)+`,"message":"forced"}}`)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "unsupported "+r.Method, http.StatusBadRequest)
		return
	}
	_, name, found := strings.Cut(r.URL.Path, "/o/")
	if !found {
		http.NotFound(w, r)
		return
	}
	name, err := url.PathUnescape(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	object, ok := f.objects[name]
	generation := object.generation
	if raw := r.URL.Query().Get("generation"); raw != "" {
		generation, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if !ok || object.generation != generation {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":404,"message":"not found"}}`)
		return
	}
	if r.URL.Query().Get("alt") == "media" {
		w.Header().Set("X-Goog-Generation", strconv.FormatInt(generation, 10))
		w.Header().Set("Content-Length", strconv.Itoa(len(object.body)))
		_, _ = w.Write(object.body)
		return
	}
	requireEncode(w, map[string]any{
		"name": name, "bucket": testBucket, "generation": strconv.FormatInt(generation, 10),
		"metageneration": "1", "size": strconv.Itoa(len(object.body)), "contentType": "application/json",
	})
}

func requireEncode(w http.ResponseWriter, value any) {
	if err := json.NewEncoder(w).Encode(value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func openRegistry(t *testing.T, handler http.Handler) *Registry {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := storage.NewClient(context.Background(), option.WithEndpoint(server.URL), option.WithoutAuthentication(), storage.WithJSONReads())
	require.NoError(t, err)
	registry, err := NewRegistry(client, testRoot+"/")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Close()) })
	require.Equal(t, testRoot, registry.RootURI())
	return registry
}

func policyRef(generation int64) (string, policyregistry.ObjectRef) {
	name := testPrefix + "/" + policyregistry.PolicyObjectPrefix + testDigest + ".json"
	ref := policyregistry.ObjectRef{URI: testRoot + "/" + policyregistry.PolicyObjectPrefix + testDigest + ".json", SHA256: testDigest, Generation: generation}
	return name, ref
}

func TestValidationDoesNotCallStorage(t *testing.T) {
	t.Parallel()
	fake := &fakeGCS{status: http.StatusBadRequest}
	registry := openRegistry(t, fake)
	ctx := t.Context()
	_, policy := policyRef(0)
	release := policyregistry.ObjectRef{SHA256: testDigest, Generation: 2, URI: testRoot + "/router_policy/v1/releases/sha256/" + testDigest + ".json"}

	_, err := registry.ReadPolicyPayload(ctx, policy)
	require.EqualError(t, err, "immutable object reference has invalid digest or generation")
	_, err = registry.ReadPolicyPayload(ctx, release)
	require.EqualError(t, err, "immutable object URI does not match its digest path")
	_, err = registry.ReadHead(ctx, "nope", policyregistry.LaneStable)
	require.EqualError(t, err, `unsupported router policy environment "nope"`)
	_, err = registry.ReadClassifierRuntimeBinding(ctx, "dev", testDigest)
	require.EqualError(t, err, `unsupported classifier runtime environment "dev"`)
	_, err = registry.ServingRef(ctx, "unknown", testDigest)
	require.EqualError(t, err, `unsupported serving object kind "unknown"`)
	_, err = registry.ReadServingState(ctx, "prod")
	require.EqualError(t, err, `unsupported managed target "prod"`)
	_, err = registry.CompareAndSwapServingState(ctx, policyregistry.ServingControlState{Target: policyregistry.TargetStable}, -1)
	require.EqualError(t, err, "negative expected serving generation")
	require.EqualError(t, registry.VerifyServingArtifact(ctx, policyregistry.ObjectRef{SHA256: testDigest, Generation: 1, URI: "gs://bucket/obj?x=1"}), "artifact reference must be a credential-free GCS object URI")
	_, err = registry.PublishServingManifest(ctx, policyregistry.ServingReleases, []byte(`{}`))
	require.EqualError(t, err, `serving kind "releases" is read-only: folded into "candidate"`)
	require.Empty(t, fake.seen())
}

func TestReadPolicyPayloadSizeBoundary(t *testing.T) {
	t.Parallel()
	exact := bytes.Repeat([]byte("a"), policyregistry.MaxPolicyObjectBytes)
	over := bytes.Repeat([]byte("b"), policyregistry.MaxPolicyObjectBytes+1)
	name, ref := policyRef(11)
	fake := &fakeGCS{}
	fake.put(name, ref.Generation, exact)
	overName := testPrefix + "/" + policyregistry.PolicyObjectPrefix + otherDigest + ".json"
	overRef := policyregistry.ObjectRef{URI: testRoot + "/" + policyregistry.PolicyObjectPrefix + otherDigest + ".json", SHA256: otherDigest, Generation: 11}
	fake.put(overName, overRef.Generation, over)
	registry := openRegistry(t, fake)

	payload, err := registry.ReadPolicyPayload(t.Context(), ref)
	require.NoError(t, err)
	require.Len(t, payload, policyregistry.MaxPolicyObjectBytes)
	require.Equal(t, policyregistry.Digest(exact), policyregistry.Digest(payload))

	payload, err = registry.ReadPolicyPayload(t.Context(), overRef)
	require.EqualError(t, err, "router policy object exceeds "+strconv.Itoa(policyregistry.MaxPolicyObjectBytes)+" bytes")
	require.Nil(t, payload)
	require.NotErrorIs(t, err, policyregistry.ErrNotFound)
}

func TestReadServingPolicyParsesOnlyAfterTheSizeGate(t *testing.T) {
	t.Parallel()
	name, ref := policyRef(3)
	fake := &fakeGCS{}
	fake.put(name, ref.Generation, []byte("{"))
	registry := openRegistry(t, fake)

	roster, err := registry.ReadServingPolicy(t.Context(), ref)
	require.Nil(t, roster)
	require.ErrorContains(t, err, "rosterdata: parse roster")

	_, err = registry.ReadPolicy(t.Context(), ref)
	require.ErrorContains(t, err, "rosterdata: parse roster")
}

func TestReadReleaseRejectsUndecodableBytes(t *testing.T) {
	t.Parallel()
	name := testPrefix + "/router_policy/v1/releases/sha256/" + testDigest + ".json"
	ref := policyregistry.ObjectRef{URI: testRoot + "/router_policy/v1/releases/sha256/" + testDigest + ".json", SHA256: testDigest, Generation: 5}
	fake := &fakeGCS{}
	fake.put(name, ref.Generation, []byte("[]"))
	registry := openRegistry(t, fake)

	_, err := registry.ReadRelease(t.Context(), ref)
	require.ErrorContains(t, err, "decode router policy release")
}

func TestStorageStatusesMapThroughReaders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		status   int
		action   string
		notFound bool
		conflict bool
	}{
		{name: "missing head", status: http.StatusNotFound, action: "read lane-head attributes", notFound: true},
		{name: "head precondition", status: http.StatusPreconditionFailed, action: "read lane-head attributes", conflict: true},
		{name: "head rejected", status: http.StatusBadRequest, action: "read lane-head attributes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			registry := openRegistry(t, &fakeGCS{status: tt.status})
			_, err := registry.ReadHead(t.Context(), policyregistry.EnvironmentProd, policyregistry.LaneStable)
			require.ErrorContains(t, err, tt.action)
			if tt.notFound {
				require.ErrorIs(t, err, policyregistry.ErrNotFound)
				return
			}
			require.NotErrorIs(t, err, policyregistry.ErrNotFound)
			if tt.conflict {
				require.ErrorIs(t, err, policyregistry.ErrConflict)
				return
			}
			require.NotErrorIs(t, err, policyregistry.ErrConflict)
		})
	}
}

func TestMediaReadStatusesAndWrongGeneration(t *testing.T) {
	t.Parallel()
	name, ref := policyRef(8)
	fake := &fakeGCS{}
	fake.put(name, ref.Generation, []byte("{}"))
	registry := openRegistry(t, fake)
	ctx := t.Context()

	wrong := ref
	wrong.Generation++
	_, err := registry.ReadPolicyPayload(ctx, wrong)
	require.ErrorIs(t, err, policyregistry.ErrNotFound)
	require.ErrorContains(t, err, "open router policy object")

	missing := ref
	missing.SHA256 = otherDigest
	missing.URI = testRoot + "/" + policyregistry.PolicyObjectPrefix + otherDigest + ".json"
	_, err = registry.ReadPolicyPayload(ctx, missing)
	require.ErrorIs(t, err, policyregistry.ErrNotFound)

	forced := &fakeGCS{status: http.StatusPreconditionFailed}
	forcedRegistry := openRegistry(t, forced)
	_, err = forcedRegistry.ReadPolicyPayload(ctx, ref)
	require.ErrorIs(t, err, policyregistry.ErrConflict)
	require.ErrorContains(t, err, "open router policy object")

	rejected := openRegistry(t, &fakeGCS{status: http.StatusBadRequest})
	_, err = rejected.ReadPolicyPayload(ctx, ref)
	require.ErrorContains(t, err, "open router policy object")
	require.NotErrorIs(t, err, policyregistry.ErrNotFound)
	require.NotErrorIs(t, err, policyregistry.ErrConflict)
}

func TestServingRefNamespaceFallback(t *testing.T) {
	t.Parallel()
	artifacts := testPrefix + "/" + policyregistry.ServingArtifactsNamespace + testDigest + ".json"
	legacy := testPrefix + "/router_serving/v1/releases/sha256/" + testDigest + ".json"
	artifactsRef := policyregistry.ObjectRef{URI: "gs://" + testBucket + "/" + artifacts, SHA256: testDigest, Generation: 9}
	legacyRef := policyregistry.ObjectRef{URI: "gs://" + testBucket + "/" + legacy, SHA256: testDigest, Generation: 4}

	both := &fakeGCS{}
	both.put(artifacts, 9, []byte("artifact"))
	both.put(legacy, 4, []byte("legacy"))
	registry := openRegistry(t, both)
	got, err := registry.ServingRef(t.Context(), policyregistry.ServingCandidate, testDigest)
	require.NoError(t, err)
	require.Equal(t, artifactsRef, got)
	for _, request := range both.seen() {
		require.NotContains(t, request, "router_serving")
		require.Contains(t, request, policyregistry.ServingArtifactsNamespace+testDigest)
	}

	onlyLegacy := &fakeGCS{}
	onlyLegacy.put(legacy, 4, []byte("legacy"))
	registry = openRegistry(t, onlyLegacy)
	got, err = registry.ServingRef(t.Context(), policyregistry.ServingCandidate, testDigest)
	require.NoError(t, err)
	require.Equal(t, legacyRef, got)

	missing := &fakeGCS{}
	registry = openRegistry(t, missing)
	_, err = registry.ServingRef(t.Context(), policyregistry.ServingClassifierReleases, testDigest)
	require.ErrorIs(t, err, policyregistry.ErrNotFound)
	require.ErrorContains(t, err, "read immutable object attributes")
	require.NotEmpty(t, missing.seen())
	for _, request := range missing.seen() {
		require.Contains(t, request, policyregistry.ServingArtifactsNamespace+testDigest)
	}

	stopped := &fakeGCS{status: http.StatusBadRequest}
	registry = openRegistry(t, stopped)
	_, err = registry.ServingRef(t.Context(), policyregistry.ServingCandidate, testDigest)
	require.ErrorContains(t, err, "read immutable object attributes")
	require.NotErrorIs(t, err, policyregistry.ErrNotFound)
	require.NotEmpty(t, stopped.seen())
	for _, request := range stopped.seen() {
		require.NotContains(t, request, "router_serving")
	}
}

func TestVerifyServingArtifactSizeAndDigest(t *testing.T) {
	t.Parallel()
	const generation int64 = 3
	object := "evidence/blob"
	uri := "gs://other-bucket/" + object
	exact := bytes.Repeat([]byte("e"), policyregistry.MaxPolicyObjectBytes)
	over := bytes.Repeat([]byte("o"), policyregistry.MaxPolicyObjectBytes+1)
	fake := &fakeGCS{}
	fake.put(object, generation, []byte("evidence"))
	fake.put(object+"-exact", generation, exact)
	fake.put(object+"-over", generation, over)
	registry := openRegistry(t, fake)
	ctx := t.Context()

	match := policyregistry.ObjectRef{URI: uri, SHA256: policyregistry.Digest([]byte("evidence")), Generation: generation}
	require.NoError(t, registry.VerifyServingArtifact(ctx, match))
	requests := fake.seen()
	require.NotEmpty(t, requests)
	require.Contains(t, requests[0], "/b/other-bucket/o/")

	mismatch := match
	mismatch.SHA256 = testDigest
	require.EqualError(t, registry.VerifyServingArtifact(ctx, mismatch), "serving evidence artifact digest mismatch")

	exactRef := policyregistry.ObjectRef{URI: "gs://other-bucket/" + object + "-exact", SHA256: testDigest, Generation: generation}
	require.EqualError(t, registry.VerifyServingArtifact(ctx, exactRef), "serving evidence artifact digest mismatch")

	overRef := policyregistry.ObjectRef{URI: "gs://other-bucket/" + object + "-over", SHA256: policyregistry.Digest(over), Generation: generation}
	require.EqualError(t, registry.VerifyServingArtifact(ctx, overRef), "serving evidence artifact exceeds size limit")

	missing := match
	missing.URI = "gs://other-bucket/missing"
	require.ErrorIs(t, registry.VerifyServingArtifact(ctx, missing), policyregistry.ErrNotFound)
	require.ErrorContains(t, registry.VerifyServingArtifact(ctx, missing), "read serving evidence artifact")
}

func TestEmptyPolicyObjectIsWithinTheSizeGate(t *testing.T) {
	t.Parallel()
	name, ref := policyRef(1)
	fake := &fakeGCS{}
	fake.put(name, ref.Generation, nil)
	registry := openRegistry(t, fake)
	payload, err := registry.ReadPolicyPayload(t.Context(), ref)
	require.NoError(t, err)
	require.Empty(t, payload)
}
