package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"weave-os/router/internal/observability"
)

type AttributionKind string

const (
	AttributionPerson   AttributionKind = "person"
	AttributionPipeline AttributionKind = "pipeline"
	AttributionProject  AttributionKind = "project"
)

var ErrInvalidAttribution = errors.New("invalid API key attribution: person requires no label; pipeline and project require a label of 1 to 64 characters")

type APIKeyAttribution struct {
	Kind  AttributionKind
	Label string
}

// APIKeyAttributionRepository is the management write port. The previous value
// must come from the same locked row as the update, for an accurate audit log.
type APIKeyAttributionRepository interface {
	UpdateAttribution(ctx context.Context, installationID, id string, value APIKeyAttribution) (*APIKey, APIKeyAttribution, error)
}

func (a APIKeyAttribution) validate(scope APIKeyScope) (APIKeyAttribution, error) {
	a.Label = strings.TrimSpace(a.Label)
	switch a.Kind {
	case AttributionPerson:
		if a.Label == "" {
			return a, nil
		}
	case AttributionPipeline, AttributionProject:
		if scope == ScopeRouting && a.Label != "" && utf8.RuneCountInString(a.Label) <= 64 && !strings.ContainsRune(a.Label, 0) {
			return a, nil
		}
	}
	return APIKeyAttribution{}, ErrInvalidAttribution
}

func (s *Service) SetAPIKeyAttribution(ctx context.Context, installationID, id string, value APIKeyAttribution) (*APIKey, error) {
	value, err := value.validate(ScopeRouting)
	if err != nil {
		return nil, err
	}
	repo, ok := s.apiKeys.(APIKeyAttributionRepository)
	if !ok {
		return nil, errors.New("API key attribution repository unavailable")
	}
	key, previous, err := repo.UpdateAttribution(ctx, installationID, id, value)
	if err != nil {
		return nil, err
	}
	observability.FromContext(ctx).Info("API key attribution updated", "installation_id", installationID, "key_id", key.ID,
		"old_kind", previous.Kind, "old_label", previous.Label, "new_kind", value.Kind, "new_label", value.Label, "noop", previous == value)
	return key, nil
}

func (s *Service) IssueAPIKey(ctx context.Context, installationID string, name *string, createdBy *string) (*APIKey, string, error) {
	return s.IssueScopedAPIKey(ctx, installationID, ScopeRouting, name, createdBy)
}

func (s *Service) IssueScopedAPIKey(ctx context.Context, installationID string, scope APIKeyScope, name *string, createdBy *string) (*APIKey, string, error) {
	return s.IssueScopedAPIKeyWithAttribution(ctx, installationID, scope, name, createdBy, APIKeyAttribution{})
}

func (s *Service) IssueScopedAPIKeyWithAttribution(ctx context.Context, installationID string, scope APIKeyScope, name, createdBy *string, attribution APIKeyAttribution) (*APIKey, string, error) {
	if !scope.UserIssuable() {
		return nil, "", fmt.Errorf("%w: %q", ErrInvalidKeyScope, scope)
	}
	scope = scope.Normalized()
	if attribution.Kind == "" {
		attribution.Kind = AttributionPerson
	}
	attribution, err := attribution.validate(scope)
	if err != nil {
		return nil, "", err
	}
	rawToken := GenerateID(scope.TokenPrefix())
	keyHash, keyPrefix, keySuffix := APITokenFingerprint(rawToken)
	externalID := GenerateID("kid")
	key, err := s.apiKeys.Create(ctx, CreateAPIKeyParams{
		InstallationID: installationID,
		ExternalID:     externalID,
		Name:           name,
		KeyPrefix:      keyPrefix,
		KeyHash:        keyHash,
		KeySuffix:      keySuffix,
		Scope:          scope,
		CreatedBy:      createdBy,
		Attribution:    attribution,
	})
	if err != nil {
		return nil, "", err
	}
	return key, rawToken, nil
}
