package policyregistry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"weave-os/router/internal/router"
	routerpolicy "weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
	"weave-os/router/internal/subscriptions/entitlement"
)

type ServingStore interface {
	RootURI() string
	ReadServingObject(context.Context, ServingKind, ObjectRef) (ServingManifest, []byte, error)
	ReadServingPolicy(context.Context, ObjectRef) (*rosterdata.Roster, error)
	ReadServingState(context.Context, ServingTarget) (ServingStateSnapshot, error)
	CompareAndSwapServingState(context.Context, ServingControlState, int64) (ServingStateSnapshot, error)
	ReadClassifierRuntimeBinding(context.Context, Environment, string) (ResolvedClassifierRuntimeBinding, error)
}

type ServingValidationStore interface {
	ServingStore
	VerifyServingArtifact(context.Context, ObjectRef) error
}

type PreparedSelection struct {
	Selection                ServingSelection
	ProfileKey               string
	Target                   ServingTarget
	Candidate                CandidateComposition
	Binding                  LaneBinding
	ClassifierReleaseV5      *ClassifierReleaseManifestV1
	ClassifierServiceBinding *ClassifierServiceBinding
	ClassifierRuntimeBinding *ResolvedClassifierRuntimeBinding
	Policy                   *rosterdata.Roster
	PolicyReference          PolicyObject
	StrategyPolicies         map[router.Strategy]StrategyPolicy
}

type ServingValidator interface {
	ValidatePreparedSelection(context.Context, PreparedSelection) error
}

type ServingController struct {
	store     ServingValidationStore
	validator ServingValidator
	clock     func() time.Time
	logger    *slog.Logger
}

func NewServingController(store ServingValidationStore, validator ServingValidator, clock func() time.Time, logger *slog.Logger) (*ServingController, error) {
	if store == nil || validator == nil || clock == nil || logger == nil {
		return nil, errors.New("serving controller requires store, validator, clock and logger")
	}
	return &ServingController{store: store, validator: validator, clock: clock, logger: logger}, nil
}

func readServing[T ServingManifest](ctx context.Context, store ServingStore, kind ServingKind, ref ObjectRef) (T, error) {
	typed, _, err := readServingPayload[T](ctx, store, kind, ref)
	return typed, err
}

func readServingPayload[T ServingManifest](ctx context.Context, store ServingStore, kind ServingKind, ref ObjectRef) (T, []byte, error) {
	var zero T
	if err := validateServingArtifactRef(ref, store.RootURI(), kind); err != nil {
		return zero, nil, err
	}
	manifest, payload, err := store.ReadServingObject(ctx, kind, ref)
	if err != nil {
		return zero, nil, err
	}
	typed, ok := manifest.(T)
	if !ok {
		return zero, nil, errors.New("registry returned the wrong manifest kind")
	}
	if err := typed.Validate(store.RootURI()); err != nil {
		return zero, nil, err
	}
	return typed, payload, nil
}

type PreparationResult struct {
	Proposal   ObjectRef         `json:"proposal"`
	Prepared   bool              `json:"prepared"`
	Activation *ActivationResult `json:"activation,omitempty"`
}

func readProposal(ctx context.Context, store ServingStore, ref ObjectRef) (ProposalView, []byte, error) {
	manifest, payload, err := readServingFamily(ctx, store, ServingProposal, ref)
	if err != nil {
		return ProposalView{}, nil, err
	}
	typed, ok := manifest.(ProposalManifest)
	if !ok {
		return ProposalView{}, nil, errors.New("registry returned the wrong manifest kind")
	}
	return typed.View(), payload, nil
}

func (c *ServingController) Prepare(ctx context.Context, proposalRef ObjectRef) (PreparationResult, error) {
	logger := c.logger.With("proposal_sha256", proposalRef.SHA256)
	proposal, proposalPayload, err := readProposal(ctx, c.store, proposalRef)
	if err != nil {
		logger.Error("Failed to read immutable proposal for serving preparation", "err", err)
		return PreparationResult{}, err
	}
	logger = logger.With("target", proposal.Target, "operator", proposal.Actor)
	snapshot, err := c.store.ReadServingState(ctx, proposal.Target)
	if errors.Is(err, ErrNotFound) {
		snapshot = ServingStateSnapshot{}
	} else if err != nil {
		logger.Error("Failed to read authoritative target for serving preparation", "err", err)
		return PreparationResult{}, err
	}
	transition, err := NextServingActivation(snapshot, proposalPayload, proposalRef, c.store.RootURI(), proposal.Actor, c.clock().UTC())
	if err != nil {
		logger.Warn("Serving preparation transition rejected", "generation", snapshot.Generation, "legacy_state_path", snapshot.LegacyPath, "err", err)
		return PreparationResult{}, err
	}
	if transition.Replayed {
		logger.Info("Serving preparation reconciled a previous activation", "activation_id", transition.Activation.ID, "outcome", transition.Outcome)
		return PreparationResult{Proposal: proposalRef, Activation: &transition}, nil
	}
	if requiresRollbackSource(proposal) {
		if err := c.validateRollbackSource(ctx, snapshot, proposal); err != nil {
			logger.Warn("Serving preparation rollback source rejected", "source_candidate_sha256", proposal.SourceCandidate.SHA256, "err", err)
			return PreparationResult{}, err
		}
	}
	if err := c.validateProposal(ctx, proposal); err != nil {
		logger.Error("Serving destination validation blocked preparation", "selection_set_sha256", proposal.SelectionSet.SHA256, "err", err)
		return PreparationResult{}, err
	}
	logger.Info("Serving proposal prepared without activation", "selection_set_sha256", proposal.SelectionSet.SHA256, "generation", snapshot.Generation)
	return PreparationResult{Proposal: proposalRef, Prepared: true}, nil
}

func requiresRollbackSource(proposal ProposalView) bool {
	return proposal.Scope == ChangeRollback || len(proposal.WithdrawActivations) > 0
}

func (c *ServingController) validateRollbackSource(ctx context.Context, snapshot ServingStateSnapshot, proposal ProposalView) error {
	for _, activation := range snapshot.State.Activations {
		set, err := readSelectionSetView(ctx, c.store, activation.SelectionSet)
		if errors.Is(err, ErrUnsupportedServingSchema) {
			continue
		}
		if err != nil {
			return err
		}
		if set.Target != proposal.Target {
			return errors.New("rollback history belongs to another target")
		}
		profileKey := ""
		if proposal.Scope == ChangeProfile {
			profileKey = proposal.ProfileKey
		}
		if selection, exists := set.selection(profileKey); exists && selection.Release == proposal.SourceCandidate {
			return nil
		}
	}
	return errors.New("rollback requires a known-good source release previously serving the same target and profile")
}

func (c *ServingController) Activate(ctx context.Context, proposalRef ObjectRef, workflowActor string) (ActivationResult, error) {
	return c.activate(ctx, proposalRef, workflowActor)
}

func (c *ServingController) activate(ctx context.Context, proposalRef ObjectRef, workflowActor string) (ActivationResult, error) {
	logger := c.logger.With("proposal_sha256", proposalRef.SHA256, "workflow_actor", workflowActor)
	proposal, proposalPayload, err := readProposal(ctx, c.store, proposalRef)
	if err != nil {
		logger.Error("Failed to read immutable serving activation proposal", "err", err)
		return ActivationResult{}, err
	}
	logger = logger.With("target", proposal.Target, "operator", proposal.Actor)
	snapshot, err := c.store.ReadServingState(ctx, proposal.Target)
	if err != nil && !errors.Is(err, ErrNotFound) {
		logger.Error("Failed to read authoritative serving state", "err", err)
		return ActivationResult{}, err
	}
	if errors.Is(err, ErrNotFound) {
		snapshot = ServingStateSnapshot{}
	}
	transition, err := NextServingActivation(snapshot, proposalPayload, proposalRef, c.store.RootURI(), workflowActor, c.clock().UTC())
	if err != nil {
		logger.Warn("Serving activation transition rejected", "generation", snapshot.Generation, "legacy_state_path", snapshot.LegacyPath, "err", err)
		return transition, err
	}
	if transition.Replayed {
		logger.Info("Serving activation reconciled a previous outcome", "activation_id", transition.Activation.ID, "outcome", transition.Outcome)
		return transition, nil
	}
	if requiresRollbackSource(proposal) {
		if err := c.validateRollbackSource(ctx, snapshot, proposal); err != nil {
			logger.Warn("Serving rollback source validation rejected", "source_candidate_sha256", proposal.SourceCandidate.SHA256, "err", err)
			return ActivationResult{}, err
		}
	}
	if err := c.validateProposal(ctx, proposal); err != nil {
		logger.Error("Serving proposal validation blocked activation", "err", err)
		return ActivationResult{}, err
	}
	committed, err := c.store.CompareAndSwapServingState(ctx, transition.Snapshot.State, snapshot.WriteGeneration())
	if err != nil {
		logger.Error("Serving activation CAS failed; keep the proposal for outcome reconciliation", "legacy_state_path", snapshot.LegacyPath, "err", err)
		return ActivationResult{}, err
	}
	transition.Snapshot = committed
	logger.Info("Serving activation committed", "activation_id", transition.Activation.ID, "sequence", transition.Activation.Sequence, "generation", committed.Generation, "migrated_state_path", snapshot.LegacyPath)
	return transition, nil
}

func (c *ServingController) ValidateProposal(ctx context.Context, proposal ProposalManifest) error {
	if err := proposal.Validate(c.store.RootURI()); err != nil {
		return err
	}
	return c.validateProposal(ctx, proposal.View())
}

func (c *ServingController) validateProposal(ctx context.Context, proposal ProposalView) error {
	for _, evidence := range proposal.Evidence {
		if err := c.store.VerifyServingArtifact(ctx, evidence); err != nil {
			return fmt.Errorf("verify proposal evidence: %w", err)
		}
	}
	lanes := newLaneReader(c.store)
	set, err := lanes.selectionSet(ctx, proposal.SelectionSet)
	if err != nil {
		return err
	}
	if set.Target != proposal.Target {
		return errors.New("proposal and selection set targets differ")
	}
	destinations := beginActivationValidation(c.validator)
	defer destinations.log(c.logger.With("target", proposal.Target, "selection_set_sha256", proposal.SelectionSet.SHA256))
	prepared, err := c.validateSelection(ctx, destinations, proposal.Target, "", set.Default.Selection)
	if err != nil {
		return fmt.Errorf("default selection: %w", err)
	}
	base, baseBinding := prepared.Candidate, prepared.Binding
	base.Policy = prepared.PolicyReference
	for key, lane := range set.Profiles {
		profile, err := c.validateSelection(ctx, destinations, proposal.Target, key, lane.Selection)
		if err != nil {
			return fmt.Errorf("profile %q: %w", key, err)
		}
		if profile.Candidate.RouterImageDigest != base.RouterImageDigest || !profile.Candidate.Classifier.Equal(base.Classifier) {
			return errors.New("profile must share its lane's worker image and classifier bundle")
		}
		if profile.Binding.Router != baseBinding.Router || profile.Binding.Classifier != baseBinding.Classifier {
			return errors.New("profile must reuse its lane's prepared worker and classifier revisions")
		}
	}
	source, err := lanes.candidate(ctx, proposal.SourceCandidate)
	if err != nil {
		return err
	}
	if err := c.store.VerifyServingArtifact(ctx, source.Provenance.BuildAttestation); err != nil {
		return fmt.Errorf("verify source build attestation: %w", err)
	}
	if (proposal.Scope == ChangeFull || proposal.Scope == ChangeRollback) && set.Default.Candidate != proposal.SourceCandidate {
		return errors.New("full promotion must reuse the exact selected source composition")
	}
	if proposal.PreviousSelectionSet == nil {
		if proposal.Scope != ChangeFull {
			return errors.New("bootstrap requires a full release proposal")
		}
		return nil
	}
	previous, err := lanes.selectionSet(ctx, *proposal.PreviousSelectionSet)
	if err != nil {
		return err
	}
	if previous.Target != proposal.Target {
		return errors.New("previous selection set belongs to another target")
	}
	if proposal.Scope == ChangeRollback {
		return c.validateExactRollback(ctx, proposal)
	}
	if proposal.Scope == ChangeRoster || proposal.Scope == ChangeProfile {
		if proposal.SourceCandidate != set.Default.Candidate || set.Default.Candidate != previous.Default.Candidate || set.Default.Binding != previous.Default.Binding {
			c.logger.Warn("Rejected configuration-only promotion", "target", proposal.Target, "scope", proposal.Scope, "selection_set_sha256", proposal.SelectionSet.SHA256, "previous_candidate_sha256", previous.Default.Candidate.SHA256, "candidate_sha256", set.Default.Candidate.SHA256, "source_candidate_sha256", proposal.SourceCandidate.SHA256)
			return errors.New("configuration-only promotion must retain the exact code candidate and binding")
		}
	}
	for key, lane := range previous.Profiles {
		next, exists := set.Profiles[key]
		if !exists {
			if proposal.Scope == ChangeCustom && key == entitlement.LegacyBoostProfileKey {
				continue
			}
			return errors.New("registered profile keys cannot be removed")
		}
		if proposal.Scope != ChangeProfile && !sameLaneProfile(lane.Profile, next.Profile) {
			return errors.New("base promotion must retain destination profile revisions")
		}
		if proposal.Scope == ChangeProfile && key != proposal.ProfileKey || proposal.Scope == ChangeRoster {
			same, err := lanes.sameLane(ctx, lane, next)
			if err != nil {
				return err
			}
			if !same {
				return errors.New("proposal changes an out-of-scope customer tuple")
			}
		}
	}
	for key := range set.Profiles {
		if _, exists := previous.Profiles[key]; !exists && (proposal.Scope != ChangeProfile || key != proposal.ProfileKey) {
			return errors.New("profile registration requires an explicit named-profile proposal")
		}
	}
	if proposal.Scope == ChangeProfile {
		_, exists := set.Profiles[proposal.ProfileKey]
		sameDefault, err := lanes.sameLane(ctx, previous.Default, set.Default)
		if err != nil {
			return err
		}
		if !exists || !sameDefault {
			return errors.New("profile-only promotion must preserve the default and name a registered profile")
		}
		return nil
	}
	oldBase, err := lanes.effectiveCandidate(ctx, previous.Default)
	if err != nil {
		return err
	}
	oldBinding := previous.Default.Binding
	if (proposal.Scope == ChangeRoster || proposal.Scope == ChangeClassifier) && baseBinding.Router != oldBinding.Router {
		return errors.New("component-only proposal must reuse the destination worker revision")
	}
	if (proposal.Scope == ChangeRoster || proposal.Scope == ChangeRouter) && baseBinding.Classifier != oldBinding.Classifier {
		return errors.New("component-only proposal must reuse the destination classifier revision")
	}
	switch proposal.Scope {
	case ChangeRouter:
		if err := c.validateRouterOnlyLanes(ctx, lanes, set, previous, source); err != nil {
			c.logger.Warn("Rejected router-only proposal", "target", proposal.Target, "selection_set_sha256", proposal.SelectionSet.SHA256, "err", err)
			return err
		}
	case ChangeRoster:
		if base.RouterImageDigest != oldBase.RouterImageDigest || !base.Classifier.Equal(oldBase.Classifier) || base.ClassifierReleaseSHA256 != oldBase.ClassifierReleaseSHA256 || !slices.Equal(base.EnabledClassifierVariants, oldBase.EnabledClassifierVariants) {
			return errors.New("roster-only promotion must retain destination image and classifier")
		}
	case ChangeClassifier:
		if set.Default.Candidate != previous.Default.Candidate || proposal.SourceCandidate != set.Default.Candidate || base.RouterImageDigest != oldBase.RouterImageDigest || base.Policy != oldBase.Policy || !maps.Equal(base.StrategyPolicies, oldBase.StrategyPolicies) {
			return errors.New("classifier-only promotion must retain destination Router candidate, image, policy and strategy policies")
		}
	case ChangeFull, ChangeProfile, ChangeCustom, ChangeRollback:
	}
	return nil
}

func (c *ServingController) validateRouterOnlyLanes(ctx context.Context, lanes *laneReader, next, previous resolvedSelectionSet, source CandidateComposition) error {
	if len(next.Profiles) != len(previous.Profiles) {
		return errors.New("router-only promotion must retain the destination profile inventory")
	}
	predecessorRouterConfiguration := previous.Default.Binding.Router.Configuration
	sharedRouter := next.Default.Binding.Router
	if err := c.validateRouterOnlyLane(ctx, lanes, previous.Default, next.Default, source, predecessorRouterConfiguration, sharedRouter); err != nil {
		return fmt.Errorf("default lane: %w", err)
	}
	for key, previousLane := range previous.Profiles {
		nextLane, exists := next.Profiles[key]
		if !exists {
			return errors.New("registered profile keys cannot be removed")
		}
		if err := c.validateRouterOnlyLane(ctx, lanes, previousLane, nextLane, source, predecessorRouterConfiguration, sharedRouter); err != nil {
			return fmt.Errorf("profile %s lane: %w", key, err)
		}
	}
	return nil
}

func (c *ServingController) validateRouterOnlyLane(ctx context.Context, lanes *laneReader, previous, next resolvedLane, source CandidateComposition, predecessorRouterConfiguration ObjectRef, sharedRouter RevisionBinding) error {
	if next.Candidate == previous.Candidate || next.Binding == previous.Binding {
		return errors.New("router-only promotion must publish a new release and binding for every lane")
	}
	previousCandidate, err := lanes.effectiveCandidate(ctx, previous)
	if err != nil {
		return fmt.Errorf("read predecessor release: %w", err)
	}
	nextCandidate, err := lanes.effectiveCandidate(ctx, next)
	if err != nil {
		return fmt.Errorf("read successor release: %w", err)
	}
	if previous.Binding.Router.Configuration != predecessorRouterConfiguration {
		return errors.New("router-only promotion requires an identical predecessor Router configuration across lanes")
	}
	if nextCandidate.RouterImageDigest != source.RouterImageDigest || nextCandidate.Provenance != source.Provenance {
		return errors.New("router-only promotion must carry the source Router image and provenance")
	}
	expectedCandidate := previousCandidate
	expectedCandidate.RouterImageDigest = nextCandidate.RouterImageDigest
	expectedCandidate.Provenance = nextCandidate.Provenance
	expectedCandidate.SupportedAPIMajors = source.SupportedAPIMajors
	if !expectedCandidate.Equal(nextCandidate) {
		return errors.New("router-only promotion must retain destination policy, classifier, and requirements")
	}
	if next.Binding.Router == previous.Binding.Router || next.Binding.Router != sharedRouter {
		return errors.New("router-only promotion must share one new Router revision across every lane")
	}
	expectedBinding := previous.Binding
	expectedBinding.Attestation = next.Binding.Attestation
	expectedBinding.Router = next.Binding.Router
	if expectedBinding != next.Binding {
		return errors.New("router-only promotion must retain destination target, project, region, and classifier revision")
	}
	return nil
}

type resolvedLane struct {
	Selection             ServingSelection
	Candidate             ObjectRef
	Binding               LaneBinding
	Profile               *laneProfile
	PolicyReference       PolicyObject
	ClassifierService     *ClassifierServiceBinding
	ClassifierRelease     *ClassifierReleaseManifestV1
	ClassifierSelectionID string
	CandidateComposition  *CandidateComposition
}

type laneProfile struct {
	Key          string
	Policy       PolicyObject
	Requirements ServingRequirements
}

type resolvedSelectionSet struct {
	Target   ServingTarget
	Default  resolvedLane
	Profiles map[string]resolvedLane
}

func sameLaneProfile(left, right *laneProfile) bool {
	if (left == nil) != (right == nil) {
		return false
	}
	return left == nil || *left == *right
}

func (r *laneReader) sameLane(ctx context.Context, left, right resolvedLane) (bool, error) {
	if left.Binding != right.Binding || !sameLaneProfile(left.Profile, right.Profile) {
		return false, nil
	}
	if left.Candidate == right.Candidate && left.PolicyReference == right.PolicyReference && sameClassifierServiceBinding(left.ClassifierService, right.ClassifierService) {
		return true, nil
	}
	leftCandidate, err := r.effectiveCandidate(ctx, left)
	if err != nil {
		return false, err
	}
	rightCandidate, err := r.effectiveCandidate(ctx, right)
	if err != nil {
		return false, err
	}
	return leftCandidate.Equal(rightCandidate), nil
}

func sameClassifierServiceBinding(left, right *ClassifierServiceBinding) bool {
	if (left == nil) != (right == nil) {
		return false
	}
	if left == nil {
		return true
	}
	return left.Release == right.Release && left.ServiceURL == right.ServiceURL && left.Audience == right.Audience && slices.Equal(left.EnabledVariants, right.EnabledVariants)
}

type laneReader struct {
	store      ServingStore
	candidates map[ObjectRef]CandidateComposition
}

func newLaneReader(store ServingStore) *laneReader {
	return &laneReader{store: store, candidates: make(map[ObjectRef]CandidateComposition)}
}

func (r *laneReader) candidate(ctx context.Context, ref ObjectRef) (CandidateComposition, error) {
	if candidate, exists := r.candidates[ref]; exists {
		return candidate, nil
	}
	candidate, err := readCandidate(ctx, r.store, ref)
	if err != nil {
		return CandidateComposition{}, err
	}
	r.candidates[ref] = candidate
	return candidate, nil
}

func (r *laneReader) effectiveCandidate(ctx context.Context, lane resolvedLane) (CandidateComposition, error) {
	if lane.CandidateComposition != nil {
		candidate := *lane.CandidateComposition
		if lane.PolicyReference != (PolicyObject{}) {
			candidate.Policy = lane.PolicyReference
		}
		return candidate, nil
	}
	candidate, err := r.candidate(ctx, lane.Candidate)
	if err != nil {
		return CandidateComposition{}, fmt.Errorf("read lane candidate %s: %w", lane.Candidate.SHA256, err)
	}
	if lane.PolicyReference != (PolicyObject{}) {
		candidate.Policy = lane.PolicyReference
	}
	return candidate, nil
}

func (r *laneReader) selectionSet(ctx context.Context, ref ObjectRef) (resolvedSelectionSet, error) {
	selectionSet, err := readServing[*SelectionSetV4](ctx, r.store, ServingSelectionSet, ref)
	if err != nil {
		return resolvedSelectionSet{}, err
	}
	candidate, err := readServing[*CandidateV3](ctx, r.store, ServingCandidate, selectionSet.Code.Candidate)
	if err != nil {
		return resolvedSelectionSet{}, fmt.Errorf("read code candidate %s: %w", selectionSet.Code.Candidate.SHA256, err)
	}
	release, err := readServing[*ClassifierReleaseManifestV1](ctx, r.store, ServingClassifierReleases, selectionSet.Classifier.Release)
	if err != nil {
		return resolvedSelectionSet{}, fmt.Errorf("read classifier release %s: %w", selectionSet.Classifier.Release.SHA256, err)
	}
	view := selectionSet.View(ref)
	profiles := make(map[string]resolvedLane, len(selectionSet.Profiles))
	for key, policy := range selectionSet.Profiles {
		composition, err := classifierCandidateCompositionV5(*candidate, *release, selectionSet.Classifier, selectionSet.StrategyPolicies, policy, selectionSet.Classifier.Release.SHA256)
		if err != nil {
			return resolvedSelectionSet{}, fmt.Errorf("profile %q classifier selection: %w", key, err)
		}
		profiles[key] = resolvedLane{Selection: view.Profiles[key], Candidate: selectionSet.Code.Candidate, Binding: v4WorkerBinding(selectionSet.Code), Profile: &laneProfile{Key: key, Policy: policy, Requirements: composition.Requirements}, PolicyReference: policy, ClassifierService: &selectionSet.Classifier, ClassifierRelease: release, ClassifierSelectionID: ref.SHA256, CandidateComposition: &composition}
	}
	defaultComposition, err := classifierCandidateCompositionV5(*candidate, *release, selectionSet.Classifier, selectionSet.StrategyPolicies, selectionSet.DefaultPolicy, selectionSet.Classifier.Release.SHA256)
	if err != nil {
		return resolvedSelectionSet{}, fmt.Errorf("default classifier selection: %w", err)
	}
	return resolvedSelectionSet{Target: selectionSet.Target, Default: resolvedLane{Selection: view.Default, Candidate: selectionSet.Code.Candidate, Binding: v4WorkerBinding(selectionSet.Code), PolicyReference: selectionSet.DefaultPolicy, ClassifierService: &selectionSet.Classifier, ClassifierRelease: release, ClassifierSelectionID: ref.SHA256, CandidateComposition: &defaultComposition}, Profiles: profiles}, nil
}

func readSelectionSetView(ctx context.Context, store ServingStore, ref ObjectRef) (SelectionSetView, error) {
	selectionSet, err := readServing[*SelectionSetV4](ctx, store, ServingSelectionSet, ref)
	if err != nil {
		return SelectionSetView{}, err
	}
	return selectionSet.View(ref), nil
}

const (
	destinationValidationAttested = "attested"
	destinationValidationBlocked  = "blocked"
)

type activationValidation struct {
	validator ServingValidator
	reporter  ActivationValidator
	lanes     int
	blocked   bool
}

func beginActivationValidation(validator ServingValidator) *activationValidation {
	if scoped, ok := validator.(ActivationScopedValidator); ok {
		activation := scoped.BeginActivation()
		return &activationValidation{validator: activation, reporter: activation}
	}
	return &activationValidation{validator: validator}
}

func (a *activationValidation) validate(ctx context.Context, prepared PreparedSelection) error {
	a.lanes++
	err := a.validator.ValidatePreparedSelection(ctx, prepared)
	a.blocked = a.blocked || err != nil
	return err
}

func (a *activationValidation) log(logger *slog.Logger) {
	if a.reporter == nil {
		return
	}
	outcome := destinationValidationAttested
	if a.blocked {
		outcome = destinationValidationBlocked
	}
	stats := a.reporter.Stats()
	logger.Info("Destination validation issued proposal lane attestations", "destination_validation_outcome", outcome, "destination_validation_lanes", a.lanes, "destination_validation_http_calls", stats.HTTPCalls, "destination_validation_cache_hits", stats.CacheHits)
}

func (c *ServingController) validateSelection(ctx context.Context, destinations *activationValidation, target ServingTarget, profileKey string, selection ServingSelection) (PreparedSelection, error) {
	prepared, err := ReadPreparedSelection(ctx, c.store, target, profileKey, selection)
	if err != nil {
		return PreparedSelection{}, err
	}
	if err := c.store.VerifyServingArtifact(ctx, prepared.Candidate.Provenance.BuildAttestation); err != nil {
		return PreparedSelection{}, fmt.Errorf("verify destination build attestation: %w", err)
	}
	if err := c.store.VerifyServingArtifact(ctx, prepared.Binding.Attestation); err != nil {
		return PreparedSelection{}, fmt.Errorf("verify physical revision attestation: %w", err)
	}
	if err := destinations.validate(ctx, prepared); err != nil {
		return PreparedSelection{}, err
	}
	return prepared, nil
}

func validateServingArtifactRef(ref ObjectRef, root string, kind ServingKind) error {
	if err := ValidateServingRef(ref, root, kind); err != nil {
		return err
	}
	if !isServingArtifactURI(ref.URI, root) {
		return fmt.Errorf("%w: %s %s is stored outside the artifacts/ layout", ErrUnsupportedServingSchema, kind, ref.SHA256)
	}
	return nil
}

func readServingFamily(ctx context.Context, store ServingStore, kind ServingKind, ref ObjectRef) (ServingManifest, []byte, error) {
	if err := validateServingArtifactRef(ref, store.RootURI(), kind); err != nil {
		return nil, nil, err
	}
	manifest, payload, err := store.ReadServingObject(ctx, kind, ref)
	if err != nil {
		return nil, nil, err
	}
	if err := manifest.Validate(store.RootURI()); err != nil {
		return nil, nil, err
	}
	return manifest, payload, nil
}

func v4WorkerBinding(code CandidateCodeV4) LaneBinding {
	return LaneBinding{
		Project: code.Project, Region: code.Region,
		Router: code.Router, Attestation: code.Attestation,
	}
}

func classifierCandidateCompositionV5(
	candidate CandidateV3,
	release ClassifierReleaseManifestV1,
	classifierBinding ClassifierServiceBinding,
	strategyPolicies map[router.Strategy]PolicyObject,
	policyReference PolicyObject,
	releaseID string,
) (CandidateComposition, error) {
	if !slices.Contains(candidate.Requirements.SupportedAPIMajors, release.APIMajor) {
		return CandidateComposition{}, errors.New("router candidate does not support classifier API major")
	}
	primary, exists := release.Variants[routerpolicy.ClassifierVariantPrimary]
	if !exists {
		return CandidateComposition{}, errors.New("classifier release has no primary variant")
	}
	variantPolicies := make(map[router.Strategy]routerpolicy.ClassifierArtifact)
	for strategy, variantID := range map[router.Strategy]routerpolicy.ClassifierVariantID{
		router.StrategyHMMBeta: routerpolicy.ClassifierVariantHMMBeta,
		router.StrategyHMMQwen: routerpolicy.ClassifierVariantQwen,
	} {
		variant, found := release.Variants[variantID]
		if !found {
			if _, policyPinned := strategyPolicies[strategy]; policyPinned {
				return CandidateComposition{}, fmt.Errorf("classifier release is missing %s strategy variant", strategy)
			}
			continue
		}
		if !slices.Contains(classifierBinding.EnabledVariants, variantID) {
			if _, policyPinned := strategyPolicies[strategy]; policyPinned {
				return CandidateComposition{}, fmt.Errorf("classifier selection disables %s strategy variant", strategy)
			}
			continue
		}
		variantPolicies[strategy] = routerpolicy.ClassifierArtifact{ArtifactID: variant.ArtifactID, PackageSHA256: variant.ArtifactSHA256}
	}
	for strategy := range strategyPolicies {
		if _, found := variantPolicies[strategy]; !found {
			return CandidateComposition{}, fmt.Errorf("strategy policy %s has no enabled classifier variant", strategy)
		}
	}
	return CandidateComposition{
		RouterImageDigest: candidate.RouterImageDigest,
		Policy:            policyReference,
		StrategyPolicies:  maps.Clone(strategyPolicies),
		Classifier: ClassifierComponent{
			Identity: ClassifierIdentity{
				ArtifactID: primary.ArtifactID, PackageSHA256: primary.ArtifactSHA256,
				ImageDigest: release.RuntimeImageDigest, WireSchema: release.WireSchema,
				ClassOrder: slices.Clone(release.Taxonomy.ClassOrder), TaxonomySHA256: release.Taxonomy.SHA256,
				Variants: variantPolicies,
			},
			AuxiliaryModels: maps.Clone(primary.AuxiliaryModels),
		},
		Requirements: ServingRequirements{
			RuntimeContract:      candidate.Requirements.RuntimeContract,
			PolicySchema:         candidate.Requirements.PolicySchema,
			ClassifierWireSchema: release.WireSchema,
			TaxonomySHA256:       release.Taxonomy.SHA256,
		},
		Provenance:                 candidate.Provenance,
		ClassifierReleaseSHA256:    releaseID,
		ClassifierServiceURL:       classifierBinding.ServiceURL,
		ClassifierAudience:         classifierBinding.Audience,
		EnabledClassifierVariants:  slices.Clone(classifierBinding.EnabledVariants),
		SupportedAPIMajors:         slices.Clone(candidate.Requirements.SupportedAPIMajors),
		ClassifierReleaseV5:        &release,
		ClassifierServiceBindingV4: &classifierBinding,
	}, nil
}

func readCandidate(ctx context.Context, store ServingStore, ref ObjectRef) (CandidateComposition, error) {
	candidate, err := readServing[*CandidateV3](ctx, store, ServingCandidate, ref)
	if err != nil {
		return CandidateComposition{}, err
	}
	return CandidateComposition{
		RouterImageDigest: candidate.RouterImageDigest,
		Requirements: ServingRequirements{
			RuntimeContract: candidate.Requirements.RuntimeContract,
			PolicySchema:    candidate.Requirements.PolicySchema,
		},
		Provenance:         candidate.Provenance,
		SupportedAPIMajors: slices.Clone(candidate.Requirements.SupportedAPIMajors),
	}, nil
}

func readLane(ctx context.Context, store ServingStore, target ServingTarget, profileKey string, selection ServingSelection) (ServingLane, PolicyObject, error) {
	set, err := readServing[*SelectionSetV4](ctx, store, ServingSelectionSet, selection.Binding)
	if err != nil {
		return ServingLane{}, PolicyObject{}, err
	}
	if set.Target != target {
		return ServingLane{}, PolicyObject{}, errors.New("selection set belongs to another target")
	}
	policy, exists := set.PolicyFor(profileKey)
	if !exists || set.Code.Candidate != selection.Release {
		return ServingLane{}, PolicyObject{}, errors.New("selection set has no lane for the selected candidate and profile")
	}
	candidate, err := readServing[*CandidateV3](ctx, store, ServingCandidate, set.Code.Candidate)
	if err != nil {
		return ServingLane{}, PolicyObject{}, fmt.Errorf("read v3 candidate: %w", err)
	}
	release, err := readServing[*ClassifierReleaseManifestV1](ctx, store, ServingClassifierReleases, set.Classifier.Release)
	if err != nil {
		return ServingLane{}, PolicyObject{}, fmt.Errorf("read classifier release: %w", err)
	}
	lane := ServingLane{
		Candidate:                set.Code.Candidate,
		LaneBinding:              v4WorkerBinding(set.Code),
		classifierServiceBinding: &set.Classifier,
		classifierReleaseV5:      release,
		v3Candidate:              candidate,
		v4StrategyPolicies:       maps.Clone(set.StrategyPolicies),
	}
	return lane, policy, nil
}

func ReadPreparedSelection(ctx context.Context, store ServingStore, target ServingTarget, profileKey string, selection ServingSelection) (PreparedSelection, error) {
	if err := selection.validate(store.RootURI(), profileKey != ""); err != nil {
		return PreparedSelection{}, err
	}
	lane, policyReference, err := readLane(ctx, store, target, profileKey, selection)
	if err != nil {
		return PreparedSelection{}, err
	}
	candidate, err := classifierCandidateCompositionV5(
		*lane.v3Candidate, *lane.classifierReleaseV5, *lane.classifierServiceBinding,
		lane.v4StrategyPolicies, policyReference, lane.classifierServiceBinding.Release.SHA256,
	)
	if err != nil {
		return PreparedSelection{}, fmt.Errorf("compose v4 classifier selection: %w", err)
	}
	classifierRuntimeBinding, err := readClassifierRuntimeBinding(ctx, store, target, lane.classifierServiceBinding.Release.SHA256, lane.classifierReleaseV5.RuntimeImageDigest)
	if err != nil {
		return PreparedSelection{}, err
	}
	if lane.Router.ImageDigest != candidate.RouterImageDigest {
		return PreparedSelection{}, errors.New("worker binding differs from candidate Router image")
	}
	policy, err := store.ReadServingPolicy(ctx, ObjectRef{URI: policyReference.URI, SHA256: policyReference.SHA256, Generation: policyReference.Generation})
	if err != nil {
		return PreparedSelection{}, fmt.Errorf("read policy %s for target %s profile %q: %w", policyReference.SHA256, target, profileKey, err)
	}
	if policy.SchemaVersion != candidate.Requirements.PolicySchema || !slices.Equal(policy.ClassOrder, candidate.Classifier.Identity.ClassOrder) {
		return PreparedSelection{}, errors.New("compiled policy does not match classifier schema/taxonomy")
	}
	strategyPolicies, err := loadStrategyPolicies(ctx, store, candidate)
	if err != nil {
		return PreparedSelection{}, err
	}
	return PreparedSelection{
		Selection: selection, ProfileKey: profileKey, Target: target, Candidate: candidate,
		Binding: lane.LaneBinding, ClassifierReleaseV5: lane.classifierReleaseV5, ClassifierServiceBinding: lane.classifierServiceBinding,
		ClassifierRuntimeBinding: classifierRuntimeBinding,
		Policy:                   policy, PolicyReference: policyReference, StrategyPolicies: strategyPolicies,
	}, nil
}

func readClassifierRuntimeBinding(ctx context.Context, store ServingStore, target ServingTarget, releaseSHA256, releaseImageDigest string) (*ResolvedClassifierRuntimeBinding, error) {
	environment, err := target.Environment()
	if err != nil {
		return nil, err
	}
	resolved, err := store.ReadClassifierRuntimeBinding(ctx, environment, releaseSHA256)
	if err != nil {
		return nil, fmt.Errorf("resolve classifier runtime binding for release %s in %s: %w", releaseSHA256, environment, err)
	}
	if resolved.Binding.ReleaseSHA256 != releaseSHA256 || resolved.Binding.Environment != environment || resolved.Binding.ImageDigest != releaseImageDigest || !ValidDigest(resolved.Ref.SHA256) || resolved.Ref.Generation <= 0 {
		return nil, errors.New("classifier runtime binding differs from the selected release or environment")
	}
	return &resolved, nil
}
