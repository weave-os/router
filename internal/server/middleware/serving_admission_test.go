package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	routepolicy "weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
)

const (
	admissionTestRoot       = "gs://admission-fixture/registry"
	admissionTestModel      = "gpt-5.6-sol"
	admissionTestArm        = providers.ProviderOpenAI + "/" + admissionTestModel
	admissionTestClass      = "low"
	admissionTestCredential = "rk_admission-fixture"
	admissionTestBody       = "{ \"model\":\"auto\",\n \"messages\":[{\"role\":\"user\",\"content\":\"hello\"}] }"
)

type admissionAttributionFunc func(context.Context, string, policyregistry.ServingAssertion) error

func (f admissionAttributionFunc) RecordServingRequest(ctx context.Context, requestID string, assertion policyregistry.ServingAssertion) error {
	return f(ctx, requestID, assertion)
}

type admissionManifestStore struct {
	policyregistry.ServingStore // Unexpected mutable-head reads fail the test instead of supplying a fallback.
	objects                     map[policyregistry.ObjectRef][]byte
	policy                      *rosterdata.Roster
	policyRef                   policyregistry.ObjectRef
	objectReads                 []policyregistry.ServingKind
	policyReads                 int
	runtime                     policyregistry.ResolvedClassifierRuntimeBinding
	set                         policyregistry.SelectionSetV4
}

func (s *admissionManifestStore) ReadClassifierRuntimeBinding(_ context.Context, environment policyregistry.Environment, releaseSHA256 string) (policyregistry.ResolvedClassifierRuntimeBinding, error) {
	if s.runtime.Binding.Environment != environment || s.runtime.Binding.ReleaseSHA256 != releaseSHA256 {
		return policyregistry.ResolvedClassifierRuntimeBinding{}, policyregistry.ErrNotFound
	}
	return s.runtime, nil
}

func (*admissionManifestStore) RootURI() string { return admissionTestRoot }

func (s *admissionManifestStore) ReadServingObject(_ context.Context, kind policyregistry.ServingKind, ref policyregistry.ObjectRef) (policyregistry.ServingManifest, []byte, error) {
	s.objectReads = append(s.objectReads, kind)
	payload, ok := s.objects[ref]
	if !ok {
		return nil, nil, policyregistry.ErrNotFound
	}
	manifest, err := policyregistry.DecodeServingManifest(payload, admissionTestRoot, kind)
	if err != nil {
		return nil, nil, err
	}
	return manifest, payload, nil
}

func (s *admissionManifestStore) ReadServingPolicy(_ context.Context, ref policyregistry.ObjectRef) (*rosterdata.Roster, error) {
	s.policyReads++
	if ref != s.policyRef {
		return nil, policyregistry.ErrNotFound
	}
	return s.policy, nil
}

func (s *admissionManifestStore) put(t *testing.T, kind policyregistry.ServingKind, manifest policyregistry.ServingManifest) policyregistry.ObjectRef {
	t.Helper()
	require.NoError(t, manifest.Validate(admissionTestRoot))
	payload, err := policyregistry.CanonicalBytes(manifest)
	require.NoError(t, err)
	digest := policyregistry.Digest(payload)
	ref := policyregistry.ObjectRef{URI: admissionTestRoot + "/artifacts/" + digest + ".json", SHA256: digest, Generation: 1}
	s.objects[ref] = payload
	return ref
}

type admittedModelRouter struct{}

func (admittedModelRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{Provider: providers.ProviderOpenAI, Model: admissionTestModel}, nil
}

func admissionMiddlewareFixture(t *testing.T) (*ServingAdmissionConfig, policyregistry.ServingAssertion, *admissionManifestStore, *int) {
	t.Helper()
	return admissionMiddlewareFixtureForTarget(t, policyregistry.TargetStable)
}

func admissionMiddlewareFixtureForTarget(t *testing.T, target policyregistry.ServingTarget) (*ServingAdmissionConfig, policyregistry.ServingAssertion, *admissionManifestStore, *int) {
	t.Helper()
	policy := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionPolicyV1, ClassOrder: []string{admissionTestClass},
		Ranking:  rosterdata.Ranking{Alpha: map[string]float64{admissionTestClass: .4}, AlphaMin: map[string]float64{admissionTestClass: .1}, AlphaMax: map[string]float64{admissionTestClass: .8}, QualityBiasNeutral: .7, WIIScoreVersion: "wii-v1", WIINormalizationSHA256: "wii", WPIScoreVersion: "wpi-v1", WPINormalizationSHA256: "wpi"},
		Clusters: map[string]rosterdata.Cluster{admissionTestClass: {ComplexityLabel: admissionTestClass, Arms: []string{admissionTestArm}, CostRefUSD: 1, LatencyRefMS: 1, ArmScores: map[string]float64{admissionTestArm: 1}, ArmIndices: map[string]rosterdata.ArmIndices{admissionTestArm: {WII: 80, WPI: 40}}}},
	}
	policyBytes, err := rosterdata.CanonicalBytes(policy)
	require.NoError(t, err)
	policySHA := policyregistry.Digest(policyBytes)
	policyRef := policyregistry.ObjectRef{URI: admissionTestRoot + "/router_policy/v1/policies/sha256/" + policySHA + ".json", SHA256: policySHA, Generation: 1}
	store := &admissionManifestStore{objects: make(map[policyregistry.ObjectRef][]byte), policy: policy, policyRef: policyRef}
	artifact := func(name string) policyregistry.ObjectRef {
		return policyregistry.ObjectRef{URI: admissionTestRoot + "/artifacts/" + name, SHA256: policyregistry.Digest([]byte(name)), Generation: 1}
	}
	packageSHA := strings.Repeat("e", 64)
	release := &policyregistry.ClassifierReleaseManifestV1{
		SchemaVersion: policyregistry.ServingClassifierReleaseV1, APIMajor: routepolicy.ClassifierAPIMajorV5, WireSchema: routepolicy.SchemaVersionV5,
		Taxonomy: policyregistry.ClassifierTaxonomy{ClassOrder: policy.ClassOrder, SHA256: policyregistry.TaxonomyDigest(policy.ClassOrder)},
		Variants: map[routepolicy.ClassifierVariantID]policyregistry.ClassifierVariantManifest{routepolicy.ClassifierVariantPrimary: {
			Kind: policyregistry.ClassifierVariantKindHMMPackage, ArtifactID: "hmm_router_sidecar_package_eeeeeeeeeeeeeeee", ArtifactSHA256: packageSHA,
			PackageWeaveDataRef: &policyregistry.WeaveDataModelArtifactRef{
				DataID: "weave_model_artifact_test", DataKind: policyregistry.ClassifierModelArtifactDataKind, SchemaVersion: "hmm_router_classifier_package_v1", Version: "v1",
				StorageURI: "gs://model-artifacts/classifier.tar.gz", ContentSHA256: packageSHA, Role: policyregistry.ClassifierModelArtifactRoleTrainedPolicy, Required: true,
			},
			AuxiliaryModels: map[string]policyregistry.ObjectRef{}, SemanticConfigurationSHA256: strings.Repeat("a", 64), EmbeddingContractSHA256: strings.Repeat("c", 64),
		}},
		RuntimeImageDigest: "sha256:" + strings.Repeat("c", 64),
		Provenance:         policyregistry.ClassifierReleaseProvenance{RouterRevision: strings.Repeat("a", 40), WeaveRevision: strings.Repeat("b", 40), BuildAttestation: artifact("build-attestation")},
	}
	classifierRef := store.put(t, policyregistry.ServingClassifierReleases, release)
	store.runtime = policyregistry.ResolvedClassifierRuntimeBinding{
		Ref: policyregistry.ObjectRef{URI: policyregistry.ClassifierRuntimeBindingURI(admissionTestRoot, policyregistry.EnvironmentProd, classifierRef.SHA256), SHA256: strings.Repeat("9", 64), Generation: 1},
		Binding: policyregistry.ClassifierRuntimeBinding{
			Environment: policyregistry.EnvironmentProd, ReleaseSHA256: classifierRef.SHA256, WorkerRevision: "classifier-worker-0001",
			WorkerURL: "https://classifier-worker-0001.example", WorkerAudience: "https://classifier-worker.example",
			ImageDigest: release.RuntimeImageDigest, ConfigurationSHA256: strings.Repeat("5", 64),
		},
	}
	candidate := &policyregistry.CandidateV3{
		SchemaVersion: policyregistry.ServingCandidateV3, RouterImageDigest: "sha256:" + strings.Repeat("d", 64),
		Requirements: policyregistry.CandidateRequirementsV3{RuntimeContract: policyregistry.ManagedRuntimeContractV1, PolicySchema: policy.SchemaVersion, SupportedAPIMajors: []routepolicy.ClassifierAPIMajor{routepolicy.ClassifierAPIMajorV5}},
		Provenance:   policyregistry.ServingProvenance{RouterRevision: strings.Repeat("a", 40), WeaveRevision: strings.Repeat("b", 40), BuildAttestation: artifact("build-attestation")},
	}
	releaseRef := store.put(t, policyregistry.ServingCandidate, candidate)
	store.set = policyregistry.SelectionSetV4{
		SchemaVersion: policyregistry.ServingSelectionSetV4, Target: target,
		Code: policyregistry.CandidateCodeV4{
			Candidate: releaseRef, Project: "fixture-project", Region: "fixture-region", Attestation: artifact("binding-attestation"),
			Router: policyregistry.RevisionBinding{Name: "worker-0001", URL: "https://worker-0001.example", Audience: "https://worker.example", ImageDigest: candidate.RouterImageDigest, Configuration: artifact("worker-config")},
		},
		Classifier:       policyregistry.ClassifierServiceBinding{Release: classifierRef, EnabledVariants: []routepolicy.ClassifierVariantID{routepolicy.ClassifierVariantPrimary}},
		DefaultPolicy:    policyregistry.PolicyObject{URI: policyRef.URI, SHA256: policyRef.SHA256, Generation: policyRef.Generation, SchemaVersion: policy.SchemaVersion},
		StrategyPolicies: map[router.Strategy]policyregistry.PolicyObject{},
		Profiles:         map[string]policyregistry.PolicyObject{},
	}
	bindingRef := store.put(t, policyregistry.ServingSelectionSet, &store.set)
	binding := store.set.Code
	builds := new(int)
	cache, err := policyregistry.NewServingRuntimeCache(store, func(_ context.Context, candidate policyregistry.Candidate) (map[router.Strategy]router.Router, error) {
		*builds++
		require.Equal(t, releaseRef.SHA256, candidate.HeadSnapshot.Head.ReleaseSHA256)
		require.Same(t, policy, candidate.Policy)
		return map[router.Strategy]router.Router{router.StrategyHMM: admittedModelRouter{}}, nil
	})
	require.NoError(t, err)
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	digest, persistent := policyregistry.ServingConversationDigest("credential", "conversation")
	assertion := policyregistry.ServingAssertion{
		APIKeyID: "credential", Scope: policyregistry.AdmissionScope{InstallationID: "installation", CredentialIdentity: "credential", ConversationDigest: digest, Persistent: persistent},
		Admission: policyregistry.SessionReleaseBinding{Target: target, ActivationID: "activation-previous", Selection: policyregistry.ServingSelection{Release: releaseRef, Binding: bindingRef}, BindingGeneration: 3, CreatedAt: now, LastAdmittedAt: now},
	}
	decisions, err := policyregistry.NewAdmissionDecisionCache(&directAdmissionStore{assertion: assertion}, 10, time.Minute, time.Now)
	require.NoError(t, err)
	return &ServingAdmissionConfig{Decisions: decisions, Store: store, Cache: cache, Identity: policyregistry.WorkerIdentity{Target: target, Project: binding.Project, Region: binding.Region, Revision: binding.Router.Name, ImageDigest: binding.Router.ImageDigest, Configuration: binding.Router.Configuration}}, assertion, store, builds
}

func TestDirectConversationIDUsesAnthropicHandoffEnvelope(t *testing.T) {
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route/handoff", nil)
	body := []byte(`{"user":"chat-session","metadata":{"user_id":"{\"session_id\":\"anthropic-session\"}"}}`)

	assert.Equal(t, "anthropic-session", directConversationID(request, body))
}

func TestDirectConversationIDReadsTheCloudCodeInnerRequest(t *testing.T) {
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/streamGenerateContent", nil)
	firstTurn := []byte(`{"model":"m","requestId":"r1","request":{"contents":[{"role":"user","parts":[{"text":"fix the build"}]}]}}`)
	laterTurn := []byte(`{"model":"m","requestId":"r2","request":{"contents":[{"role":"user","parts":[{"text":"fix the build"}]},{"role":"model","parts":[{"text":"done"}]}]}}`)

	first := directConversationID(request, firstTurn)
	require.NotEmpty(t, first)
	assert.Equal(t, first, directConversationID(request, laterTurn))
}

func TestDirectConversationIDSeparatesCloudCodeSessionsWithTheSameOpener(t *testing.T) {
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/streamGenerateContent", nil)
	opener := `"contents":[{"role":"user","parts":[{"text":"fix the build"}]}]`

	first := directConversationID(request, []byte(`{"model":"m","request":{"sessionId":"-101",`+opener+`}}`))
	assert.Equal(t, "cloud_code_session:-101", first)
	assert.NotEqual(t, first, directConversationID(request, []byte(`{"model":"m","request":{"sessionId":"-202",`+opener+`}}`)))
}

func runAdmissionMiddleware(t *testing.T, cfg *ServingAdmissionConfig, assertion policyregistry.ServingAssertion, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	return runAdmissionMiddlewareWithBody(t, cfg, assertion, admissionTestBody, handler)
}

func runAdmissionMiddlewareWithBody(t *testing.T, cfg *ServingAdmissionConfig, assertion policyregistry.ServingAssertion, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	return runAdmission(t, cfg, assertion, body, func(*gin.Context) {}, handler)
}

func runAdmissionMiddlewareWithPrelude(t *testing.T, cfg *ServingAdmissionConfig, assertion policyregistry.ServingAssertion, prelude, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	return runAdmission(t, cfg, assertion, admissionTestBody, prelude, handler)
}

func runAdmission(t *testing.T, cfg *ServingAdmissionConfig, assertion policyregistry.ServingAssertion, body string, prelude, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages?original=1", strings.NewReader(body))
	request.Header.Set(auth.RouterKeyHeader, admissionTestCredential)
	request.Header.Set(policyregistry.ServingAssertionHeader, "forged-client-assertion")
	if assertion.TestPlan != nil {
		request = request.WithContext(policyregistry.WithServingAssertion(request.Context(), assertion))
	}
	request = request.WithContext(observability.WithRequestID(request.Context(), "request-original"))
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set(ctxKeyInstallation, &auth.Installation{ID: assertion.Scope.InstallationID})
		c.Set(ctxKeyAPIKey, &auth.APIKey{ID: assertion.APIKeyID})
		prelude(c)
		c.Next()
	})
	engine.POST("/v1/messages", WithServingAdmission(cfg), handler)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestServingAdmissionRejectsMalformedBodyBeforeBinding(t *testing.T) {
	cfg, admitted, _, _ := admissionMiddlewareFixture(t)
	store := &directAdmissionStore{assertion: admitted}
	var err error
	cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(store, 10, time.Minute, time.Now)
	require.NoError(t, err)
	response := runAdmissionMiddlewareWithBody(t, cfg, policyregistry.ServingAssertion{}, `{"messages":`, func(*gin.Context) {
		t.Fatal("malformed request reached inference")
	})
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), "invalid_request_body")
	require.Zero(t, store.calls, "rejected requests must not create or refresh session bindings")
}

func TestServingAdmissionPreservesBodyAndSnapshotWithAttributionBeforeDispatch(t *testing.T) {
	cfg, admitted, _, builds := admissionMiddlewareFixture(t)
	var recorded policyregistry.ServingAssertion
	var attributedSnapshot *policyregistry.Snapshot
	var order []string
	cfg.Attribution = admissionAttributionFunc(func(ctx context.Context, requestID string, assertion policyregistry.ServingAssertion) error {
		assert.Equal(t, "request-original", requestID)
		assert.Equal(t, admitted.Admission, assertion.Admission)
		assert.Equal(t, admitted.Scope, assertion.Scope)
		_, hasDeadline := ctx.Deadline()
		assert.True(t, hasDeadline)
		recorded = assertion
		attributedSnapshot = policyregistry.ServingSnapshotFromContext(ctx)
		require.NotNil(t, attributedSnapshot)
		order = append(order, "attribution")
		return nil
	})
	response := runAdmissionMiddleware(t, cfg, admitted, func(c *gin.Context) {
		order = append(order, "dispatch")
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, admissionTestBody, string(body))
		assert.Equal(t, recorded.BodySHA256, policyregistry.Digest(body))
		snapshot := policyregistry.ServingSnapshotFromContext(c.Request.Context())
		require.Same(t, attributedSnapshot, snapshot)
		assert.Equal(t, admitted.Admission.Selection.Release.SHA256, snapshot.HeadSnapshot.Head.ReleaseSHA256)
		decision, err := snapshot.Routers[router.StrategyHMM].Route(c.Request.Context(), router.Request{})
		require.NoError(t, err)
		assert.Equal(t, admissionTestModel, decision.Model)
		identity, ok := requestcontext.ServingIdentityFromContext(c.Request.Context())
		require.True(t, ok)
		assert.Equal(t, admitted.Admission.BindingGeneration, identity.BindingGeneration)
		assert.Equal(t, admitted.Admission.ActivationID, identity.ActivationID)
		assert.Equal(t, admitted.Admission.Selection.Binding.SHA256, identity.BindingID)
		assert.NotEmpty(t, identity.StateNamespace)
		c.Status(http.StatusAccepted)
	})
	assert.Equal(t, http.StatusAccepted, response.Code)
	assert.Equal(t, []string{"attribution", "dispatch"}, order)
	assert.Equal(t, 1, *builds)
}

func TestServingAdmissionAttributionFailurePreventsDispatch(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "storage failure"}[configured], func(t *testing.T) {
			cfg, admitted, _, _ := admissionMiddlewareFixture(t)
			if configured {
				cfg.Attribution = admissionAttributionFunc(func(context.Context, string, policyregistry.ServingAssertion) error {
					return errors.New("primary unavailable")
				})
			}
			response := runAdmissionMiddleware(t, cfg, admitted, func(*gin.Context) { t.Fatal("inference dispatched before attribution persisted") })
			assert.Equal(t, http.StatusServiceUnavailable, response.Code)
			assert.Contains(t, response.Body.String(), "serving_attribution_unavailable")
		})
	}
}

func TestServingAdmissionFleetMismatchPreventsSnapshotLoad(t *testing.T) {
	cfg, admitted, store, builds := admissionMiddlewareFixture(t)
	cfg.Identity.Target = policyregistry.TargetInternal
	cfg.Attribution = admissionAttributionFunc(func(context.Context, string, policyregistry.ServingAssertion) error {
		t.Fatal("rejected worker identity wrote attribution")
		return nil
	})
	response := runAdmissionMiddleware(t, cfg, admitted, func(*gin.Context) { t.Fatal("wrong worker dispatched inference") })
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "serving_admission_rejected")
	assert.Empty(t, store.objectReads)
	assert.Zero(t, store.policyReads)
	assert.Zero(t, *builds)
}

func TestServingAdmissionDisabledDoesNotReadBodyOrRequireDependencies(t *testing.T) {
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(admissionTestBody))
	originalBody := &struct{ io.ReadCloser }{request.Body}
	request.Body = originalBody
	request.Header.Set(policyregistry.ServingAssertionHeader, "untrusted-legacy-header")
	engine := gin.New()
	engine.POST("/v1/messages", WithServingAdmission(nil), func(c *gin.Context) {
		assert.Same(t, originalBody, c.Request.Body)
		assert.Nil(t, policyregistry.ServingSnapshotFromContext(c.Request.Context()))
		_, exists := requestcontext.ServingIdentityFromContext(c.Request.Context())
		assert.False(t, exists)
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, admissionTestBody, string(body))
		c.Status(http.StatusAccepted)
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusAccepted, response.Code)
}

type directAdmissionStore struct {
	calls     int
	assertion policyregistry.ServingAssertion
	err       error
}

func (s *directAdmissionStore) Admit(_ context.Context, installationID, keyID, _ string, _ policyregistry.AdmissionDecision) (policyregistry.AdmissionScope, policyregistry.SessionReleaseBinding, error) {
	s.calls++
	if s.err != nil {
		return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, s.err
	}
	if installationID != s.assertion.Scope.InstallationID || keyID != s.assertion.APIKeyID {
		return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, errors.New("identity mismatch")
	}
	return s.assertion.Scope, s.assertion.Admission, nil
}

func TestDirectAdmissionMapsCredentialFailuresAndInfrastructureFailures(t *testing.T) {
	for _, test := range []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
	}{
		{name: "invalid credential", err: auth.ErrInvalidToken, wantStatus: http.StatusUnauthorized, wantBody: "invalid_key"},
		{name: "revoked subject", err: auth.ErrPersonalCredentialRequired, wantStatus: http.StatusUnauthorized, wantBody: "invalid_key"},
		{name: "registry outage", err: errors.New("primary unavailable"), wantStatus: http.StatusServiceUnavailable, wantBody: "serving_admission_unavailable"},
		{name: "classifier changed", err: policyregistry.ErrRoutingModelChanged, wantStatus: http.StatusConflict, wantBody: "start_new_thread_to_change_router"},
		{name: "classifier has no conversation", err: policyregistry.ErrRoutingModelSessionRequired, wantStatus: http.StatusBadRequest, wantBody: "send Session-Id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg, admitted, _, _ := admissionMiddlewareFixture(t)
			store := &directAdmissionStore{assertion: admitted, err: test.err}
			var err error
			cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(store, 10, time.Minute, time.Now)
			require.NoError(t, err)
			response := runAdmissionMiddleware(t, cfg, policyregistry.ServingAssertion{}, func(*gin.Context) { t.Fatal("failed admission dispatched") })
			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), test.wantBody)
		})
	}
}
func TestDirectAdmissionRefusesAnAssignedProfileTheTargetDoesNotServe(t *testing.T) {
	for _, test := range []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "non-default routing model", err: fmt.Errorf("%w: %w", policyregistry.ErrRoutingModelNotAssigned, policyregistry.ErrAssignedProfileUnserved), wantStatus: http.StatusForbidden, wantCode: "routing_model_not_permitted"},
		{name: "default lane", err: policyregistry.ErrAssignedProfileUnserved, wantStatus: http.StatusForbidden, wantCode: "serving_admission_rejected"},
		{name: "database failure stays unavailable", err: errors.New("conn reset by peer"), wantStatus: http.StatusServiceUnavailable, wantCode: "serving_admission_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg, admitted, _, _ := admissionMiddlewareFixture(t)
			store := &directAdmissionStore{assertion: admitted, err: test.err}
			var err error
			cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(store, 10, time.Minute, time.Now)
			require.NoError(t, err)
			response := runAdmissionMiddleware(t, cfg, policyregistry.ServingAssertion{}, func(*gin.Context) { t.Fatal("refused admission dispatched") })
			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			var body struct {
				Error json.RawMessage `json:"error"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			var code string
			if json.Unmarshal(body.Error, &code) != nil {
				var envelope struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				}
				require.NoError(t, json.Unmarshal(body.Error, &envelope))
				code = envelope.Code
				if test.wantCode == "serving_admission_rejected" {
					assert.Equal(t, assignedProfileUnservedMessage, envelope.Message)
				}
			}
			assert.Equal(t, test.wantCode, code)
		})
	}
}

func TestDirectAdmissionServesAnAssignedProfileTheTargetServes(t *testing.T) {
	cfg, admitted, _, _ := admissionMiddlewareFixture(t)
	admitted.Admission.RoutingModel = router.ModelAutoEfficient
	store := &directAdmissionStore{assertion: admitted}
	var err error
	cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(store, 10, time.Minute, time.Now)
	require.NoError(t, err)
	cfg.Attribution = admissionAttributionFunc(func(context.Context, string, policyregistry.ServingAssertion) error { return nil })
	dispatched := false
	body := `{"model":"` + string(router.ModelAutoEfficient) + `","messages":[{"role":"user","content":"hello"}]}`
	response := runAdmissionMiddlewareWithBody(t, cfg, admitted, body, func(c *gin.Context) {
		dispatched = true
		c.Status(http.StatusOK)
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, dispatched)
}

func TestDirectAdmissionRetainsPolicyAcrossWorkerCodeRelease(t *testing.T) {
	cfg, admitted, _, _ := admissionMiddlewareFixture(t)
	primary := &directAdmissionStore{assertion: admitted}
	var err error
	cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(primary, 10, time.Minute, time.Now)
	require.NoError(t, err)
	cfg.Identity.Revision = "worker-0002"
	cfg.Identity.ImageDigest = "sha256:" + strings.Repeat("e", 64)
	cfg.Attribution = admissionAttributionFunc(func(_ context.Context, _ string, got policyregistry.ServingAssertion) error {
		require.Equal(t, admitted.Admission, got.Admission)
		return nil
	})
	for range 2 {
		response := runAdmissionMiddleware(t, cfg, admitted, func(c *gin.Context) {
			require.NotNil(t, policyregistry.ServingSnapshotFromContext(c.Request.Context()))
			body, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			require.Equal(t, admissionTestBody, string(body))
			c.Status(http.StatusNoContent)
		})
		require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	}
	// The fixture sends no session ID; its first-message fingerprint lets turn two reuse the admission.
	require.Equal(t, 1, primary.calls)
}
func TestDirectAdmissionRejectsOtherFleet(t *testing.T) {
	cfg, admitted, _, _ := admissionMiddlewareFixture(t)
	primary := &directAdmissionStore{assertion: admitted}
	var err error
	cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(primary, 10, time.Minute, time.Now)
	require.NoError(t, err)
	cfg.Identity.Target = policyregistry.TargetInternal
	response := runAdmissionMiddleware(t, cfg, admitted, func(c *gin.Context) { t.Fatal("cross-fleet dispatch") })
	require.Equal(t, http.StatusForbidden, response.Code)
}

func TestDirectConversationIDFallsBackToConversationFingerprint(t *testing.T) {
	messagesRequest := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	firstTurn := []byte(`{"model":"auto","system":"turn one","messages":[{"role":"user","content":[{"type":"text","text":"<current_datetime>2026-10-30T15:40:06</current_datetime> fix the build"}]}]}`)
	laterTurn := []byte(`{"model":"auto","system":"turn two","messages":[{"role":"user","content":[{"type":"text","text":"<current_datetime>2026-10-30T15:40:06</current_datetime> fix the build","cache_control":{"type":"ephemeral"}}]},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}]}`)
	otherConversation := []byte(`{"model":"auto","messages":[{"role":"user","content":"<current_datetime>2026-10-30T16:02:11</current_datetime> fix the build"}]}`)

	first := directConversationID(messagesRequest, firstTurn)
	require.NotEmpty(t, first, "session-less clients need a stable conversation identity")
	assert.Equal(t, first, directConversationID(messagesRequest, laterTurn))
	assert.NotEqual(t, first, directConversationID(messagesRequest, otherConversation))
	stringOpener := []byte(`{"model":"auto","messages":[{"role":"user","content":"<current_datetime>2026-10-30T15:40:06</current_datetime> fix the build"}]}`)
	assert.Equal(t, first, directConversationID(messagesRequest, stringOpener), "string and single-block openers must match")

	responses := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
	responsesTurn := []byte(`{"model":"auto","input":[{"role":"developer","content":"sys"},{"role":"user","content":[{"type":"input_text","text":"fix the build"}]}]}`)
	require.NotEmpty(t, directConversationID(responses, responsesTurn))
	assert.Equal(t, "prompt_cache_key:cache-1", directConversationID(responses, []byte(`{"model":"auto","prompt_cache_key":"cache-1","input":"fix the build"}`)))
	routeResponses := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route/responses", nil)
	assert.Equal(t, directConversationID(responses, responsesTurn), directConversationID(routeResponses, responsesTurn), "decision-only Responses routing keys conversations like /v1/responses")

	omittedRoleConversationID := directConversationID(responses, []byte(`{"model":"auto","input":[{"type":"message","content":"hello"}]}`))
	assert.Equal(t, omittedRoleConversationID, directConversationID(responses, []byte(`{"model":"auto","input":[{"type":"message","role":"user","content":"hello"}]}`)), "Responses message items default to the user role")
	gemini := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/auto:generateContent", nil)
	assert.Equal(t,
		directConversationID(gemini, []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)),
		directConversationID(gemini, []byte(`{"contents":[{"parts":[{"text":"hello"}]}]}`)),
		"Gemini contents default to the user role")
	require.NotEmpty(t, directConversationID(gemini, []byte(`{"contents":[{"parts":[{"text":"hello"}]}]}`)))

	explicit := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	explicit.Header.Set("Session-Id", "client-session")
	assert.Equal(t, "client-session", directConversationID(explicit, firstTurn))
}

func TestDirectConversationIDUsesUpstreamGatewaySession(t *testing.T) {
	body := []byte(`{"model":"weave-auto","messages":[{"role":"user","content":"same opener"}]}`)
	conversation := func(session string) string {
		headers := http.Header{"X-Gateway-Session": {session}}
		ctx := requestcontext.WithUpstreamGateway(t.Context(), requestcontext.UpstreamGatewaySession{Headers: []string{"X-Gateway-Session"}}, headers)
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
		request.Header = headers
		return directConversationID(request, body)
	}

	assert.NotEqual(t, conversation("gateway-a"), conversation("gateway-b"), "separate gateway sessions must not share an admission binding")
	first := conversation("gateway-a")
	assert.Equal(t, first, conversation("gateway-a"), "the same gateway session keeps one admission binding")
}
