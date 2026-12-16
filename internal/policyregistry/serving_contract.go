package policyregistry

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"weave-os/router/internal/router/rosterdata"
)

type ServingTarget string

const (
	TargetStaging  ServingTarget = "staging"
	TargetStable   ServingTarget = "prod/stable"
	TargetInternal ServingTarget = "prod/weave-internal"
	TargetBeta     ServingTarget = "prod/beta"
)

func (t ServingTarget) Environment() (Environment, error) {
	switch t {
	case TargetStaging:
		return EnvironmentStaging, nil
	case TargetStable, TargetInternal, TargetBeta:
		return EnvironmentProd, nil
	default:
		return "", fmt.Errorf("unsupported managed target %q", t)
	}
}

type ServingKind string

const ServingClassifierReleases ServingKind = "classifier_releases"

type ServingSchema string

const (
	ServingControlStateV1      ServingSchema = "router_serving_control_state_v1"
	ServingClassifierReleaseV1 ServingSchema = "router_classifier_release_v1"
	ServingCandidateV3         ServingSchema = "router_serving_candidate_v3"
	ServingSelectionSetV4      ServingSchema = "router_serving_selection_set_v4"
)

type ChangeScope string

const (
	ChangeFull       ChangeScope = "full"
	ChangeRouter     ChangeScope = "router"
	ChangeRoster     ChangeScope = "roster"
	ChangeClassifier ChangeScope = "classifier"
	ChangeProfile    ChangeScope = "profile"
	ChangeCustom     ChangeScope = "custom"
	ChangeRollback   ChangeScope = "rollback"
)

type ServingRequirements struct {
	RuntimeContract      ServingSchema            `json:"runtime_contract"`
	PolicySchema         rosterdata.SchemaVersion `json:"policy_schema"`
	ClassifierWireSchema string                   `json:"classifier_wire_schema"`
	TaxonomySHA256       string                   `json:"taxonomy_sha256"`
}

const ManagedRuntimeContractV1 ServingSchema = "router_managed_runtime_v1"

type ServingProvenance struct {
	RouterRevision   string    `json:"router_revision"`
	WeaveRevision    string    `json:"weave_revision"`
	BuildAttestation ObjectRef `json:"build_attestation"`
}

type RevisionBinding struct {
	Name          string    `json:"name"`
	URL           string    `json:"url"`
	Audience      string    `json:"audience"`
	ImageDigest   string    `json:"image_digest"`
	Configuration ObjectRef `json:"configuration"`
}

type ServingSelection struct {
	Release ObjectRef  `json:"release"`
	Binding ObjectRef  `json:"binding"`
	Profile *ObjectRef `json:"profile,omitempty"`
}

func validateServingPolicy(policy PolicyObject, root string) error {
	if policy.SchemaVersion != rosterdata.SchemaVersionPolicyV1 || !ValidDigest(policy.SHA256) || policy.Generation <= 0 || !withinRegistry(policy.URI, root, "router_policy/v1/policies/sha256/"+policy.SHA256+".json") {
		return errors.New("invalid exact compiled policy reference")
	}
	return nil
}

func ValidateArtifactRef(ref ObjectRef) error {
	if !ValidDigest(ref.SHA256) || ref.Generation <= 0 {
		return errors.New("artifact reference requires a digest and positive storage generation")
	}
	parsed, err := url.Parse(ref.URI)
	if err != nil || parsed.Scheme != "gs" || parsed.Host == "" || parsed.Path == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("artifact reference must be a credential-free GCS object URI")
	}
	_, _, err = ParseGCSObjectURI(ref.URI)
	return err
}

const (
	retiredSelectionSetHistoryNamespace = "router_serving/v1/selection_sets/sha256/"
	retiredProposalHistoryNamespace     = "router_serving/v1/proposals/sha256/"
)

func ServingNamespaces(kind ServingKind) ([]string, error) {
	switch kind {
	case ServingClassifierReleases, ServingCandidate:
		return []string{ServingArtifactsNamespace}, nil
	case ServingSelectionSet:
		return []string{ServingArtifactsNamespace, retiredSelectionSetHistoryNamespace}, nil
	case ServingProposal:
		return []string{ServingArtifactsNamespace, retiredProposalHistoryNamespace}, nil
	default:
		return nil, fmt.Errorf("unsupported serving object kind %q", kind)
	}
}

func ValidateServingRef(ref ObjectRef, root string, kind ServingKind) error {
	_, err := ServingRefNamespace(ref, root, kind)
	return err
}

func ServingRefNamespace(ref ObjectRef, root string, kind ServingKind) (string, error) {
	namespaces, err := ServingNamespaces(kind)
	if err != nil {
		return "", err
	}
	if err := ValidateArtifactRef(ref); err != nil {
		return "", err
	}
	for _, namespace := range namespaces {
		if withinRegistry(ref.URI, root, namespace+ref.SHA256+".json") {
			return namespace, nil
		}
	}
	return "", errors.New("serving reference is outside its exact content-addressed namespace")
}

func validImageDigest(digest string) bool {
	return strings.HasPrefix(digest, "sha256:") && ValidDigest(strings.TrimPrefix(digest, "sha256:"))
}

var sourceRevisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func validateProfileKey(key string) error {
	parsed, err := uuid.Parse(key)
	if err != nil || parsed == uuid.Nil || parsed.String() != key {
		return errors.New("profile key must be a canonical nonzero opaque UUID")
	}
	return nil
}

func (r RevisionBinding) validate() error {
	audience, err := url.Parse(r.Audience)
	if err != nil || audience.Scheme != "https" || audience.Host == "" || audience.Path != "" || audience.RawQuery != "" || audience.Fragment != "" || audience.User != nil {
		return errors.New("binding requires an explicit credential-free IAM service audience")
	}
	parsed, err := url.Parse(r.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil || strings.TrimSpace(r.Name) == "" || !validImageDigest(r.ImageDigest) {
		return errors.New("binding requires a named immutable HTTPS revision and image digest")
	}
	return ValidateArtifactRef(r.Configuration)
}

func (s ServingSelection) validate(root string, profile bool) error {
	if profile != (s.Profile != nil) {
		return errors.New("only named profile selections must carry an exact profile revision")
	}
	if err := ValidateServingRef(s.Release, root, ServingCandidate); err != nil {
		return err
	}
	if !isServingArtifactURI(s.Binding.URI, root) {
		return errors.New("selection must name an artifacts/ selection set")
	}
	if err := ValidateServingRef(s.Binding, root, ServingSelectionSet); err != nil {
		return err
	}
	if s.Profile != nil && *s.Profile != s.Binding {
		return errors.New("lane profile revision must be the selection set that embeds the lane")
	}
	return nil
}

func validateProposalScope(scope ChangeScope, profileKey string) error {
	switch scope {
	case ChangeFull, ChangeRouter, ChangeRoster, ChangeClassifier, ChangeCustom, ChangeRollback:
		if profileKey != "" {
			return errors.New("only profile scope accepts a profile key")
		}
		return nil
	case ChangeProfile:
		return validateProfileKey(profileKey)
	default:
		return fmt.Errorf("unknown deployment scope %q", scope)
	}
}

func validateProposalEvidence(evidence []ObjectRef) error {
	if len(evidence) == 0 {
		return errors.New("proposal requires compatibility and target-local validation evidence")
	}
	for _, ref := range evidence {
		if err := ValidateArtifactRef(ref); err != nil {
			return err
		}
	}
	return nil
}

func validateWithdrawals(activationIDs []string) error {
	seen := make(map[string]struct{}, len(activationIDs))
	for _, activationID := range activationIDs {
		if _, err := uuid.Parse(activationID); err != nil {
			return errors.New("withdrawal requires exact activation UUIDs")
		}
		if _, exists := seen[activationID]; exists {
			return errors.New("duplicate activation withdrawal")
		}
		seen[activationID] = struct{}{}
	}
	return nil
}

type ServingManifest interface {
	Validate(string) error
}

func DecodeServingManifest(payload []byte, root string, kind ServingKind) (ServingManifest, error) {
	var manifest ServingManifest
	switch kind {
	case ServingClassifierReleases:
		manifest = &ClassifierReleaseManifestV1{}
	case ServingCandidate, ServingSelectionSet, ServingProposal:
		schema, err := servingSchemaOf(payload)
		if err != nil {
			return nil, err
		}
		if manifest, err = servingFamilyManifest(kind, schema); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported serving kind %q", kind)
	}
	if err := StrictDecode(payload, manifest); err != nil {
		return nil, err
	}
	if err := manifest.Validate(root); err != nil {
		return nil, err
	}
	return manifest, nil
}

func DecodeServingObject(payload []byte, root string, kind ServingKind, ref ObjectRef) (ServingManifest, error) {
	if err := ValidateServingRef(ref, root, kind); err != nil {
		return nil, err
	}
	manifest, err := DecodeServingManifest(payload, root, kind)
	if err != nil {
		return nil, err
	}
	if !isServingArtifactURI(ref.URI, root) {
		return nil, errors.New("serving object schema does not belong to its storage layout")
	}
	return manifest, nil
}
