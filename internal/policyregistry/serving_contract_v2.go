package policyregistry

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

const (
	ServingCandidate    ServingKind = "candidate"
	ServingSelectionSet ServingKind = "selection_set"
	ServingProposal     ServingKind = "proposal"
)

const ServingProposalV2 ServingSchema = "router_serving_proposal_v2"

const ServingArtifactsNamespace = "artifacts/"

var ErrUnsupportedServingSchema = errors.New("unsupported serving manifest schema")

type ClassifierComponent struct {
	Identity        ClassifierIdentity   `json:"identity"`
	Package         ObjectRef            `json:"package"`
	AuxiliaryModels map[string]ObjectRef `json:"auxiliary_models"`
	Configuration   ObjectRef            `json:"configuration"`
}

type CandidateComposition struct {
	RouterImageDigest          string                           `json:"router_image_digest"`
	Policy                     PolicyObject                     `json:"selection_policy"`
	StrategyPolicies           map[router.Strategy]PolicyObject `json:"strategy_policies,omitempty"`
	Classifier                 ClassifierComponent              `json:"classifier"`
	Requirements               ServingRequirements              `json:"requirements"`
	Provenance                 ServingProvenance                `json:"provenance"`
	ClassifierReleaseSHA256    string                           `json:"-"`
	ClassifierServiceURL       string                           `json:"-"`
	ClassifierAudience         string                           `json:"-"`
	EnabledClassifierVariants  []policy.ClassifierVariantID     `json:"-"`
	SupportedAPIMajors         []policy.ClassifierAPIMajor      `json:"-"`
	ClassifierReleaseV5        *ClassifierReleaseManifestV1     `json:"-"`
	ClassifierServiceBindingV4 *ClassifierServiceBinding        `json:"-"`
}

type LaneBinding struct {
	Project     string          `json:"project"`
	Region      string          `json:"region"`
	Router      RevisionBinding `json:"router"`
	Classifier  RevisionBinding `json:"classifier"`
	Attestation ObjectRef       `json:"attestation"`
}

type ServingLane struct {
	Candidate ObjectRef `json:"candidate"`
	LaneBinding
	classifierServiceBinding *ClassifierServiceBinding        `json:"-"`
	classifierReleaseV5      *ClassifierReleaseManifestV1     `json:"-"`
	v3Candidate              *CandidateV3                     `json:"-"`
	v4StrategyPolicies       map[router.Strategy]PolicyObject `json:"-"`
}

type DeploymentProposalV2 struct {
	SchemaVersion        ServingSchema `json:"schema_version"`
	Target               ServingTarget `json:"target"`
	PreviousSelectionSet *ObjectRef    `json:"previous_selection_set,omitempty"`
	SelectionSet         ObjectRef     `json:"selection_set"`
	SourceCandidate      ObjectRef     `json:"source_candidate"`
	Scope                ChangeScope   `json:"scope"`
	ProfileKey           string        `json:"profile_key,omitempty"`
	Actor                string        `json:"actor"`
	Reason               string        `json:"reason"`
	RequestID            string        `json:"request_id"`
	CreatedAt            time.Time     `json:"created_at"`
	Evidence             []ObjectRef   `json:"evidence"`
	WithdrawActivations  []string      `json:"withdraw_activations"`
}

func (c ClassifierComponent) Equal(other ClassifierComponent) bool {
	return c.Identity.Equal(other.Identity) && c.Package == other.Package && c.Configuration == other.Configuration && maps.Equal(c.AuxiliaryModels, other.AuxiliaryModels)
}

func (p ServingProvenance) validate() error {
	if !sourceRevisionPattern.MatchString(p.RouterRevision) || !sourceRevisionPattern.MatchString(p.WeaveRevision) {
		return errors.New("serving provenance requires exact router and Weave source revisions")
	}
	return ValidateArtifactRef(p.BuildAttestation)
}

func (c CandidateComposition) Equal(other CandidateComposition) bool {
	return c.RouterImageDigest == other.RouterImageDigest && c.Policy == other.Policy && maps.Equal(c.StrategyPolicies, other.StrategyPolicies) && c.Requirements == other.Requirements && c.Provenance == other.Provenance && c.Classifier.Equal(other.Classifier) && c.ClassifierReleaseSHA256 == other.ClassifierReleaseSHA256 && c.ClassifierServiceURL == other.ClassifierServiceURL && c.ClassifierAudience == other.ClassifierAudience && slices.Equal(c.EnabledClassifierVariants, other.EnabledClassifierVariants) && slices.Equal(c.SupportedAPIMajors, other.SupportedAPIMajors)
}

func (p DeploymentProposalV2) Validate(root string) error {
	if p.SchemaVersion != ServingProposalV2 || strings.TrimSpace(p.Actor) == "" || strings.TrimSpace(p.Reason) == "" || p.CreatedAt.IsZero() {
		return errors.New("invalid proposal schema or audit identity")
	}
	if err := ValidateServingRequestID(p.RequestID); err != nil {
		return fmt.Errorf("proposal %w", err)
	}
	if _, err := p.Target.Environment(); err != nil {
		return err
	}
	if err := validateProposalScope(p.Scope, p.ProfileKey); err != nil {
		return err
	}
	if p.Scope == ChangeRollback && p.PreviousSelectionSet == nil {
		return errors.New("exact rollback requires an existing target activation")
	}
	if p.PreviousSelectionSet != nil {
		if err := ValidateServingRef(*p.PreviousSelectionSet, root, ServingSelectionSet); err != nil {
			return err
		}
	}
	if err := ValidateServingRef(p.SelectionSet, root, ServingSelectionSet); err != nil {
		return err
	}
	if err := ValidateServingRef(p.SourceCandidate, root, ServingCandidate); err != nil {
		return err
	}
	if err := validateProposalEvidence(p.Evidence); err != nil {
		return err
	}
	return validateWithdrawals(p.WithdrawActivations)
}

type ProposalView struct {
	Target               ServingTarget
	PreviousSelectionSet *ObjectRef
	SelectionSet         ObjectRef
	SourceCandidate      ObjectRef
	Scope                ChangeScope
	ProfileKey           string
	Actor                string
	Reason               string
	RequestID            string
	CreatedAt            time.Time
	Evidence             []ObjectRef
	WithdrawActivations  []string
	ExpectedGeneration   *int64
}

type ProposalManifest interface {
	ServingManifest
	View() ProposalView
}

func (p DeploymentProposalV2) View() ProposalView {
	return ProposalView{Target: p.Target, PreviousSelectionSet: p.PreviousSelectionSet, SelectionSet: p.SelectionSet, SourceCandidate: p.SourceCandidate, Scope: p.Scope, ProfileKey: p.ProfileKey, Actor: p.Actor, Reason: p.Reason, RequestID: p.RequestID, CreatedAt: p.CreatedAt, Evidence: p.Evidence, WithdrawActivations: p.WithdrawActivations}
}

type SelectionSetView struct {
	Target   ServingTarget
	Default  ServingSelection
	Profiles map[string]ServingSelection
}

func (v SelectionSetView) validate(root string) error {
	if v.Profiles == nil {
		return errors.New("selection set requires an explicit profile map")
	}
	if _, err := v.Target.Environment(); err != nil {
		return err
	}
	if err := v.Default.validate(root, false); err != nil {
		return err
	}
	for key, selection := range v.Profiles {
		if err := validateProfileKey(key); err != nil {
			return err
		}
		if err := selection.validate(root, true); err != nil {
			return fmt.Errorf("profile %q: %w", key, err)
		}
	}
	return nil
}

func (v SelectionSetView) selection(profileKey string) (ServingSelection, bool) {
	if profileKey == "" {
		return v.Default, true
	}
	selection, exists := v.Profiles[profileKey]
	return selection, exists
}

func servingSchemaOf(payload []byte) (ServingSchema, error) {
	var header struct {
		SchemaVersion ServingSchema `json:"schema_version"`
	}
	if err := json.Unmarshal(payload, &header); err != nil {
		return "", fmt.Errorf("read serving manifest schema: %w", err)
	}
	if header.SchemaVersion == "" {
		return "", errors.New("serving manifest declares no schema_version")
	}
	return header.SchemaVersion, nil
}

func servingFamilyManifest(kind ServingKind, schema ServingSchema) (ServingManifest, error) {
	switch {
	case kind == ServingCandidate && schema == ServingCandidateV3:
		return &CandidateV3{}, nil
	case kind == ServingSelectionSet && schema == ServingSelectionSetV4:
		return &SelectionSetV4{}, nil
	case kind == ServingProposal && schema == ServingProposalV2:
		return &DeploymentProposalV2{}, nil
	default:
		return nil, fmt.Errorf("%w: schema %q is not a supported %s manifest", ErrUnsupportedServingSchema, schema, kind)
	}
}

func ValidatePublishableServingKind(kind ServingKind) error {
	switch kind {
	case ServingCandidate, ServingSelectionSet, ServingProposal, ServingClassifierReleases:
		return nil
	default:
		return fmt.Errorf("unsupported serving object kind %q", kind)
	}
}

func DecodePublishableServingManifest(payload []byte, root string, kind ServingKind) (ServingManifest, error) {
	if err := ValidatePublishableServingKind(kind); err != nil {
		return nil, err
	}
	return DecodeServingManifest(payload, root, kind)
}

func isServingArtifactURI(uri, root string) bool {
	return strings.HasPrefix(uri, strings.TrimRight(root, "/")+"/"+ServingArtifactsNamespace)
}
