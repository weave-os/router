package middleware

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
)

const releaseTestProfile = "2b4a4f0e-7d59-4c5b-9d5f-6c1f0f7f7a01"

type releaseStore struct {
	policyregistry.ServingStore
	mu         sync.Mutex
	objects    map[policyregistry.ObjectRef][]byte
	roster     *rosterdata.Roster
	state      policyregistry.ServingStateSnapshot
	stateReads int
	reads      []policyregistry.ServingKind
}

func (*releaseStore) RootURI() string { return admissionTestRoot }

func (s *releaseStore) ReadServingObject(ctx context.Context, kind policyregistry.ServingKind, ref policyregistry.ObjectRef) (policyregistry.ServingManifest, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, kind)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	payload, exists := s.objects[ref]
	if !exists {
		return nil, nil, policyregistry.ErrNotFound
	}
	manifest, err := policyregistry.DecodeServingObject(payload, admissionTestRoot, kind, ref)
	return manifest, payload, err
}

func (s *releaseStore) ReadServingPolicy(context.Context, policyregistry.ObjectRef) (*rosterdata.Roster, error) {
	return s.roster, nil
}

func (s *releaseStore) ReadServingState(context.Context, policyregistry.ServingTarget) (policyregistry.ServingStateSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateReads++
	return s.state, nil
}

func (s *releaseStore) ReadClassifierRuntimeBinding(_ context.Context, environment policyregistry.Environment, release string) (policyregistry.ResolvedClassifierRuntimeBinding, error) {
	return policyregistry.ResolvedClassifierRuntimeBinding{
		Ref:     policyregistry.ObjectRef{URI: "gs://runtime/binding.json", SHA256: strings.Repeat("9", 64), Generation: 1},
		Binding: policyregistry.ClassifierRuntimeBinding{Environment: environment, ReleaseSHA256: release, ImageDigest: "sha256:" + strings.Repeat("6", 64)},
	}, nil
}

func (s *releaseStore) publish(t *testing.T, manifest policyregistry.ServingManifest) policyregistry.ObjectRef {
	t.Helper()
	require.NoError(t, manifest.Validate(admissionTestRoot))
	payload, err := policyregistry.CanonicalBytes(manifest)
	require.NoError(t, err)
	digest := policyregistry.Digest(payload)
	ref := policyregistry.ObjectRef{URI: admissionTestRoot + "/artifacts/" + digest + ".json", SHA256: digest, Generation: 1}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[ref] = payload
	return ref
}

func (s *releaseStore) takeReads() []policyregistry.ServingKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	reads := s.reads
	s.reads = nil
	return reads
}

func (s *releaseStore) remove(refs ...policyregistry.ObjectRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range refs {
		delete(s.objects, ref)
	}
}

func (s *releaseStore) activate(t *testing.T, set policyregistry.ObjectRef, withdraw ...string) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	digest := strings.Repeat("a", 64)
	at := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC).Add(time.Duration(s.state.Generation) * time.Minute)
	next := policyregistry.Activation{
		ID: uuid.NewString(), Sequence: s.state.State.Sequence + 1, SelectionSet: set, ActivatedAt: at, RequestID: "run", Actor: "operator", WorkflowActor: "workflow",
		Proposal: policyregistry.ObjectRef{URI: admissionTestRoot + "/artifacts/" + digest + ".json", SHA256: digest, Generation: 1},
	}
	activations := map[string]policyregistry.Activation{next.ID: next}
	for id, previous := range s.state.State.Activations {
		if id == s.state.State.CurrentActivationID {
			previous.SupersededAt = &at
		}
		if slices.Contains(withdraw, id) {
			previous.WithdrawnAt, previous.ReplacementID = &at, next.ID
		}
		activations[id] = previous
	}
	s.state = policyregistry.ServingStateSnapshot{Generation: s.state.Generation + 1, State: policyregistry.ServingControlState{
		SchemaVersion: policyregistry.ServingControlStateV1, Target: policyregistry.TargetStable, CurrentActivationID: next.ID, Sequence: next.Sequence, Activations: activations,
	}}
	require.NoError(t, s.state.State.Validate(admissionTestRoot, policyregistry.TargetStable))
	return next.ID
}

// releasePrimary stands in for Postgres: it runs the real decision with whatever the primary says now.
type releasePrimary struct {
	mu       sync.Mutex
	refuse   error
	profile  string
	bindings map[string]policyregistry.SessionReleaseBinding
	timings  policyregistry.AdmissionTimings
	decided  func()
	finished chan struct{}
}

func (p *releasePrimary) Admit(ctx context.Context, installationID, keyID, sessionID string, decide policyregistry.AdmissionDecision) (policyregistry.AdmissionScope, policyregistry.SessionReleaseBinding, error) {
	if p.finished != nil {
		defer close(p.finished)
	}
	p.mu.Lock()
	refuse, profile := p.refuse, p.profile
	var previous *policyregistry.SessionReleaseBinding
	if bound, exists := p.bindings[sessionID]; exists {
		previous = &bound
	}
	p.mu.Unlock()
	if refuse != nil {
		return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, refuse
	}
	var timings policyregistry.AdmissionTimings
	admitted, err := decide(ctx, policyregistry.SerializedAdmission{
		Projection: policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: profile}, Previous: previous, Timings: &timings,
		Clock: func(context.Context) (time.Time, error) { return time.Date(2026, 9, 12, 13, 0, 0, 0, time.UTC), nil },
	})
	if err != nil {
		return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, err
	}
	p.mu.Lock()
	p.bindings[sessionID], p.timings = admitted, timings
	p.mu.Unlock()
	if p.decided != nil {
		p.decided()
	}
	digest, persistent := policyregistry.ServingConversationDigest(keyID, sessionID)
	return policyregistry.AdmissionScope{InstallationID: installationID, CredentialIdentity: keyID, ConversationDigest: digest, Persistent: persistent}, admitted, nil
}

type releaseWorker struct {
	cfg     *ServingAdmissionConfig
	store   *releaseStore
	primary *releasePrimary
}

type publishedRelease struct {
	set, candidate, classifier policyregistry.ObjectRef
	view                       policyregistry.SelectionSetView
}

func newReleaseWorker(t *testing.T) *releaseWorker {
	t.Helper()
	cfg, _, fixture, _ := admissionMiddlewareFixture(t)
	worker := &releaseWorker{cfg: cfg, store: &releaseStore{objects: map[policyregistry.ObjectRef][]byte{}, roster: fixture.policy}, primary: &releasePrimary{bindings: map[string]policyregistry.SessionReleaseBinding{}}}
	cfg.Store = worker.store
	cfg.Attribution = admissionAttributionFunc(noopAttribution)
	worker.restart(t)
	return worker
}

func (w *releaseWorker) restart(t *testing.T) {
	t.Helper()
	var err error
	w.cfg.Cache, err = policyregistry.NewServingRuntimeCache(w.store, func(context.Context, policyregistry.Candidate) (map[router.Strategy]router.Router, error) {
		return map[router.Strategy]router.Router{router.StrategyHMM: admittedModelRouter{}}, nil
	})
	require.NoError(t, err)
	w.cfg.Decisions, err = policyregistry.NewAdmissionDecisionCache(w.primary, 1000, time.Minute, time.Now)
	require.NoError(t, err)
}

func (w *releaseWorker) releaseV3(t *testing.T, label string, profiles ...string) publishedRelease {
	t.Helper()
	artifact := func(name string) policyregistry.ObjectRef {
		return policyregistry.ObjectRef{URI: admissionTestRoot + "/evidence/" + name, SHA256: policyregistry.Digest([]byte(name)), Generation: 1}
	}
	revision := strings.Repeat("a", 40)
	image := func(digit string) string { return "sha256:" + strings.Repeat(digit, 64) }
	classes := w.store.roster.ClassOrder
	classifier := policyregistry.ClassifierComponent{
		Package: artifact("package"), Configuration: artifact("classifier-config"), AuxiliaryModels: map[string]policyregistry.ObjectRef{},
		Identity: policyregistry.ClassifierIdentity{ArtifactID: "classifier", PackageSHA256: artifact("package").SHA256, ImageDigest: image("c"), WireSchema: policyregistry.ClassifierWireSchemaV4, ClassOrder: classes, TaxonomySHA256: policyregistry.TaxonomyDigest(classes)},
	}
	policyObject := releasePolicyObject()
	candidate := w.store.publish(t, &policyregistry.CandidateV2{SchemaVersion: policyregistry.ServingCandidateV2, CandidateComposition: policyregistry.CandidateComposition{
		RouterImageDigest: image("d"), Policy: policyObject, Classifier: classifier,
		Requirements: policyregistry.ServingRequirements{RuntimeContract: policyregistry.ManagedRuntimeContractV1, PolicySchema: policyObject.SchemaVersion, ClassifierWireSchema: classifier.Identity.WireSchema, TaxonomySHA256: classifier.Identity.TaxonomySHA256},
		Provenance:   policyregistry.ServingProvenance{RouterRevision: revision, WeaveRevision: revision, BuildAttestation: artifact("router-" + label)},
	}})
	set := &policyregistry.SelectionSetV3{
		SchemaVersion: policyregistry.ServingSelectionSetV3, Target: policyregistry.TargetStable, DefaultPolicy: policyObject, Profiles: releaseProfiles(profiles),
		Code: policyregistry.CodeBinding{Candidate: candidate, LaneBinding: policyregistry.LaneBinding{
			Project: "project", Region: "region", Attestation: artifact("attestation-" + label),
			Router:     policyregistry.RevisionBinding{Name: "worker-0001", URL: "https://worker-0001.example", Audience: "https://worker.example", ImageDigest: image("d"), Configuration: artifact("config")},
			Classifier: policyregistry.RevisionBinding{Name: "classifier-0001", URL: "https://classifier-0001.example", Audience: "https://classifier.example", ImageDigest: image("c"), Configuration: classifier.Configuration},
		}},
	}
	ref := w.store.publish(t, set)
	return publishedRelease{set: ref, candidate: candidate, view: set.View(ref)}
}

func releasePolicyObject() policyregistry.PolicyObject {
	digest := strings.Repeat("f", 64)
	return policyregistry.PolicyObject{URI: admissionTestRoot + "/router_policy/v1/policies/sha256/" + digest + ".json", SHA256: digest, Generation: 1, SchemaVersion: rosterdata.SchemaVersionPolicyV1}
}

func releaseProfiles(keys []string) map[string]policyregistry.PolicyObject {
	profiles := map[string]policyregistry.PolicyObject{releaseTestProfile: releasePolicyObject()}
	for _, key := range keys {
		profiles[key] = releasePolicyObject()
	}
	return profiles
}

func (w *releaseWorker) release(t *testing.T, label string, profiles ...string) publishedRelease {
	t.Helper()
	artifact := func(name string) policyregistry.ObjectRef {
		return policyregistry.ObjectRef{URI: admissionTestRoot + "/evidence/" + name, SHA256: policyregistry.Digest([]byte(name)), Generation: 1}
	}
	revision := strings.Repeat("a", 40)
	image := "sha256:" + strings.Repeat("d", 64)
	candidate := w.store.publish(t, &policyregistry.CandidateV3{
		SchemaVersion: policyregistry.ServingCandidateV3, RouterImageDigest: image,
		Requirements: policyregistry.CandidateRequirementsV3{RuntimeContract: policyregistry.ManagedRuntimeContractV1, PolicySchema: rosterdata.SchemaVersionPolicyV1, SupportedAPIMajors: []policy.ClassifierAPIMajor{policy.ClassifierAPIMajorV5}},
		Provenance:   policyregistry.ServingProvenance{RouterRevision: revision, WeaveRevision: revision, BuildAttestation: artifact("router-" + label)},
	})
	classes := w.store.roster.ClassOrder
	packageSHA := strings.Repeat("b", 64)
	classifier := w.store.publish(t, &policyregistry.ClassifierReleaseManifestV1{
		SchemaVersion: policyregistry.ServingClassifierReleaseV1, APIMajor: policy.ClassifierAPIMajorV5, WireSchema: policy.SchemaVersionV5, RuntimeImageDigest: "sha256:" + strings.Repeat("6", 64),
		Taxonomy: policyregistry.ClassifierTaxonomy{ClassOrder: classes, SHA256: policyregistry.TaxonomyDigest(classes)},
		Variants: map[policy.ClassifierVariantID]policyregistry.ClassifierVariantManifest{policy.ClassifierVariantPrimary: {
			Kind: policyregistry.ClassifierVariantKindHMMPackage, ArtifactID: "primary", ArtifactSHA256: packageSHA, SemanticConfigurationSHA256: packageSHA, EmbeddingContractSHA256: packageSHA, AuxiliaryModels: map[string]policyregistry.ObjectRef{},
			PackageWeaveDataRef: &policyregistry.WeaveDataModelArtifactRef{DataID: "data", DataKind: policyregistry.ClassifierModelArtifactDataKind, SchemaVersion: "v1", Version: "v1", StorageURI: "gs://models/package", ContentSHA256: packageSHA, Role: policyregistry.ClassifierModelArtifactRoleTrainedPolicy, Required: true},
		}},
		Provenance: policyregistry.ClassifierReleaseProvenance{RouterRevision: revision, WeaveRevision: revision, BuildAttestation: artifact("classifier-" + label)},
	})
	set := &policyregistry.SelectionSetV4{
		SchemaVersion: policyregistry.ServingSelectionSetV4, Target: policyregistry.TargetStable, DefaultPolicy: releasePolicyObject(),
		StrategyPolicies: map[router.Strategy]policyregistry.PolicyObject{}, Profiles: releaseProfiles(profiles),
		Classifier: policyregistry.ClassifierServiceBinding{Release: classifier, EnabledVariants: []policy.ClassifierVariantID{policy.ClassifierVariantPrimary}},
		Code: policyregistry.CandidateCodeV4{Candidate: candidate, Project: "project", Region: "region", Attestation: artifact("attestation-" + label),
			Router: policyregistry.RevisionBinding{Name: "worker-0001", URL: "https://worker-0001.example", Audience: "https://worker.example", ImageDigest: image, Configuration: artifact("config")}},
	}
	ref := w.store.publish(t, set)
	return publishedRelease{set: ref, candidate: candidate, classifier: classifier, view: set.View(ref)}
}

func (w *releaseWorker) evictPreparedReleases(t *testing.T) {
	t.Helper()
	const lanes = 200
	keys := make([]string, lanes)
	for index := range keys {
		keys[index] = uuid.NewSHA1(uuid.NameSpaceOID, []byte("lane-"+strconv.Itoa(index))).String()
	}
	filler := w.release(t, "filler", keys...)
	for _, key := range keys {
		_, err := w.cfg.Cache.Snapshot(t.Context(), policyregistry.SessionReleaseBinding{Target: policyregistry.TargetStable, ProfileKey: key, Selection: filler.view.Profiles[key]})
		require.NoError(t, err)
	}
	w.store.takeReads()
}

func (w *releaseWorker) boundConversations() int {
	w.primary.mu.Lock()
	defer w.primary.mu.Unlock()
	return len(w.primary.bindings)
}

func (w *releaseWorker) admitStatus(t *testing.T, conversation string) int {
	t.Helper()
	body := `{"model":"auto","messages":[{"role":"user","content":"` + conversation + `"}]}`
	assertion := policyregistry.ServingAssertion{APIKeyID: "credential", Scope: policyregistry.AdmissionScope{InstallationID: "installation"}}
	return runAdmissionMiddlewareWithBody(t, w.cfg, assertion, body, func(c *gin.Context) { c.Status(http.StatusAccepted) }).Code
}

func (w *releaseWorker) uncached(t *testing.T, conversation string) int {
	t.Helper()
	w.cfg.Decisions.InvalidateAll()
	return w.admitStatus(t, conversation)
}

func (w *releaseWorker) warm(t *testing.T) {
	t.Helper()
	require.Equal(t, http.StatusAccepted, w.uncached(t, "warm"))
	require.Equal(t, http.StatusAccepted, w.uncached(t, "warm"))
	w.store.takeReads()
}

func (w *releaseWorker) boundTo() string {
	w.primary.mu.Lock()
	defer w.primary.mu.Unlock()
	for _, bound := range w.primary.bindings {
		return bound.ActivationID
	}
	return ""
}

func TestWarmWorkerDoesNotReadItsReleaseAgain(t *testing.T) {
	worker := newReleaseWorker(t)
	release := worker.release(t, "first")
	worker.store.activate(t, release.set)
	worker.warm(t)

	stateReads := worker.store.stateReads
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "new conversation"))
	require.Equal(t, http.StatusAccepted, worker.admitStatus(t, "new conversation"))
	require.Empty(t, worker.store.takeReads(), "a prepared release is already verified")
	require.Equal(t, stateReads+1, worker.store.stateReads, "the uncached admission still reads live control state")

	worker.store.remove(release.set, release.candidate, release.classifier)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "after deletion"), "withdrawal, not deletion, stops a warm worker")
}

func TestOneServedRequestWarmsAWorker(t *testing.T) {
	worker := newReleaseWorker(t)
	release := worker.release(t, "first")
	worker.store.activate(t, release.set)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "first conversation"))
	worker.store.takeReads()
	worker.store.remove(release.set, release.candidate, release.classifier)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "second conversation"))
	require.Empty(t, worker.store.takeReads())
}

func TestWorkerFailsClosedOnAReleaseItHasNotPrepared(t *testing.T) {
	missing := map[string]func(publishedRelease) policyregistry.ObjectRef{
		"selection set":      func(r publishedRelease) policyregistry.ObjectRef { return r.set },
		"candidate":          func(r publishedRelease) policyregistry.ObjectRef { return r.candidate },
		"classifier release": func(r publishedRelease) policyregistry.ObjectRef { return r.classifier },
	}
	for name, object := range missing {
		t.Run("cold worker without its "+name, func(t *testing.T) {
			worker := newReleaseWorker(t)
			release := worker.release(t, "first")
			worker.store.activate(t, release.set)
			payload := worker.store.objects[object(release)]
			worker.store.remove(object(release))
			for range 2 {
				require.Equal(t, http.StatusServiceUnavailable, worker.uncached(t, "cold"))
			}
			worker.store.objects[object(release)] = payload
			require.Equal(t, http.StatusAccepted, worker.uncached(t, "cold"), "a failed read is not held")
		})
		t.Run("restarted worker without its "+name, func(t *testing.T) {
			worker := newReleaseWorker(t)
			release := worker.release(t, "first")
			worker.store.activate(t, release.set)
			worker.warm(t)
			worker.store.remove(object(release))
			worker.restart(t)
			require.Equal(t, http.StatusServiceUnavailable, worker.uncached(t, "warm"))
		})
		t.Run("warm worker whose next release lacks its "+name, func(t *testing.T) {
			worker := newReleaseWorker(t)
			worker.store.activate(t, worker.release(t, "first").set)
			worker.warm(t)
			next := worker.release(t, "next")
			worker.store.activate(t, next.set)
			require.Equal(t, http.StatusAccepted, worker.uncached(t, "warm"), "the retained conversation reads the next set once, without preparing it")
			worker.store.remove(object(next))
			require.Equal(t, http.StatusServiceUnavailable, worker.uncached(t, "new conversation"))
		})
	}
	t.Run("warm worker asked for a lane it has not prepared", func(t *testing.T) {
		worker := newReleaseWorker(t)
		release := worker.release(t, "first")
		worker.store.activate(t, release.set)
		worker.warm(t)
		worker.primary.profile = releaseTestProfile
		worker.store.remove(release.classifier)
		require.Equal(t, http.StatusServiceUnavailable, worker.uncached(t, "profiled"))
		require.Subset(t, worker.store.takeReads(), []policyregistry.ServingKind{policyregistry.ServingSelectionSet, policyregistry.ServingCandidate, policyregistry.ServingClassifierReleases})
	})
}

func TestWarmWorkerFollowsLiveControlState(t *testing.T) {
	worker := newReleaseWorker(t)
	first := worker.store.activate(t, worker.release(t, "first").set)
	worker.warm(t)
	require.Equal(t, first, worker.boundTo())
	bindings := worker.primary.bindings
	second := worker.store.activate(t, worker.release(t, "second").set)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "warm"))
	require.Equal(t, first, worker.boundTo(), "an active conversation keeps its activation")

	worker.primary.bindings = map[string]policyregistry.SessionReleaseBinding{}
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "new conversation"))
	require.Equal(t, second, worker.boundTo(), "an activation serves the first uncached admission after it")

	worker.primary.bindings = bindings
	third := worker.store.activate(t, worker.release(t, "third").set, first)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "warm"))
	require.Equal(t, third, worker.boundTo(), "a withdrawal moves the conversation on its next uncached admission")

	for name, refusal := range map[string]struct {
		err    error
		status int
	}{
		"credential revoked":      {err: auth.ErrInvalidToken, status: http.StatusUnauthorized},
		"subject access disabled": {err: auth.ErrPersonalCredentialRequired, status: http.StatusUnauthorized},
		"channel not permitted":   {err: policyregistry.ErrServingChannelNotPermitted, status: http.StatusForbidden},
	} {
		worker.primary.refuse = refusal.err
		require.Equal(t, refusal.status, worker.uncached(t, "warm"), name)
	}
	worker.primary.refuse = nil
	worker.primary.profile = "7d6c3a52-0c55-4f0e-8f37-0b2f5f8f1b02"
	require.Equal(t, http.StatusForbidden, worker.uncached(t, "warm"), "a profile the release does not serve is refused, not defaulted")
	worker.primary.profile = ""
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "warm"))
}

func TestWarmWorkerRefusesACanceledRequest(t *testing.T) {
	worker := newReleaseWorker(t)
	worker.store.activate(t, worker.release(t, "first").set)
	worker.warm(t)
	worker.cfg.Attribution = admissionAttributionFunc(func(context.Context, string, policyregistry.ServingAssertion) error {
		t.Error("a canceled request wrote attribution")
		return nil
	})
	assertion := policyregistry.ServingAssertion{APIKeyID: "credential", Scope: policyregistry.AdmissionScope{InstallationID: "installation"}}
	response := runAdmission(t, worker.cfg, assertion, `{"model":"auto","messages":[{"role":"user","content":"warm"}]}`, func(c *gin.Context) {
		canceled, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(canceled)
	}, func(*gin.Context) { t.Error("a canceled request dispatched") })
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
}

func TestConcurrentAdmissionsShareOneWarmWorker(t *testing.T) {
	worker := newReleaseWorker(t)
	first, second := worker.release(t, "first"), worker.release(t, "second")
	worker.store.activate(t, first.set)
	worker.warm(t)
	var admissions sync.WaitGroup
	for caller := range 12 {
		admissions.Go(func() {
			for turn := range 15 {
				if turn%5 == caller%5 {
					worker.cfg.Decisions.InvalidateAll()
				}
				if status := worker.admitStatus(t, "conversation "+strconv.Itoa((caller+turn)%7)); status != http.StatusAccepted {
					t.Errorf("caller %d turn %d got %d", caller, turn, status)
				}
			}
		})
	}
	for range 6 {
		worker.store.activate(t, second.set)
		worker.store.activate(t, first.set)
	}
	admissions.Wait()
}

func TestRefusedAdmissionLeavesNoBinding(t *testing.T) {
	versions := map[string]func(*releaseWorker, *testing.T, string, ...string) publishedRelease{"v3": (*releaseWorker).releaseV3, "v4": (*releaseWorker).release}
	for version, publish := range versions {
		for name, profile := range map[string]string{"lane this worker never prepared": releaseTestProfile, "evicted snapshot": ""} {
			t.Run(version+" "+name, func(t *testing.T) {
				worker := newReleaseWorker(t)
				good, bad := publish(worker, t, "good"), publish(worker, t, "bad")
				worker.store.activate(t, good.set)
				worker.store.activate(t, bad.set)
				worker.warm(t)
				bound := worker.boundConversations()
				worker.primary.profile = profile
				if profile == "" {
					worker.evictPreparedReleases(t)
				}
				worker.store.remove(bad.set)

				require.Equal(t, http.StatusServiceUnavailable, worker.uncached(t, "refused"))
				require.Equal(t, bound, worker.boundConversations(), "a refused admission must not pin the conversation")

				worker.store.activate(t, good.set)
				require.Equal(t, http.StatusAccepted, worker.uncached(t, "refused"), "the conversation recovers when the operator rolls back")
			})
		}
	}
}

func TestEvictionDuringAdmissionLeavesNoBinding(t *testing.T) {
	worker := newReleaseWorker(t)
	release := worker.release(t, "first")
	worker.store.activate(t, release.set)
	worker.warm(t)
	bound := worker.boundConversations()
	worker.store.remove(release.set)
	worker.primary.decided = func() { worker.evictPreparedReleases(t) }
	if status := worker.uncached(t, "evicted while admitting"); status != http.StatusAccepted {
		require.Equal(t, bound, worker.boundConversations(), "a request refused after its decision must not leave a binding")
	}
}

func TestCanceledAdmissionLeavesNoBinding(t *testing.T) {
	worker := newReleaseWorker(t)
	release := worker.release(t, "first")
	worker.store.activate(t, release.set)
	worker.warm(t)
	bound := worker.boundConversations()
	worker.store.remove(release.set)
	worker.primary.finished = make(chan struct{})
	assertion := policyregistry.ServingAssertion{APIKeyID: "credential", Scope: policyregistry.AdmissionScope{InstallationID: "installation"}}
	response := runAdmission(t, worker.cfg, assertion, `{"model":"auto","messages":[{"role":"user","content":"client already left"}]}`, func(c *gin.Context) {
		canceled, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(canceled)
	}, func(*gin.Context) { t.Error("a canceled request dispatched") })
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	select {
	case <-worker.primary.finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the detached admission did not finish")
	}
	require.Equal(t, bound, worker.boundConversations(), "a client that has left gets no reuse, so its admission still fails on the missing object")
}

func TestAdmissionCountsOnlyRealSelectionSetReads(t *testing.T) {
	worker := newReleaseWorker(t)
	worker.store.activate(t, worker.release(t, "first").set)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "warm"))
	require.Equal(t, 1, worker.primary.timings.SelectionSetReads)
	worker.warm(t)
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "prepared lane"))
	require.Zero(t, worker.primary.timings.SelectionSetReads, "a held selection set is not a read")
	require.Zero(t, worker.primary.timings.SelectionSetRead)
	worker.primary.profile = releaseTestProfile
	require.Equal(t, http.StatusAccepted, worker.uncached(t, "unprepared lane"))
	require.Equal(t, 1, worker.primary.timings.SelectionSetReads)
}
