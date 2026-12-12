package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"weave-os/router/internal/router/catalog"
)

func (c *SessionClaims) UnmarshalJSON(data []byte) error {
	type wireClaims SessionClaims
	var decoded wireClaims
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.AllowedModels != nil && !hasExactModelScopeClaim(data) {
		return ErrInvalidToken
	}
	*c = SessionClaims(decoded)
	return nil
}

func hasExactModelScopeClaim(data []byte) bool {
	const name = "https://weave.ai/allowed_models"
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	found := false
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return false
		}
		if strings.EqualFold(key, name) {
			if found || key != name {
				return false
			}
			found = true
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return false
		}
	}
	return found
}

func delegatedModelScope(claim json.RawMessage) (map[string]struct{}, error) {
	if claim == nil {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal(claim, &ids); err != nil || len(ids) == 0 {
		return nil, ErrInvalidToken
	}
	allowed := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		model, ok := catalog.ByID(id)
		if !ok || model.ID != id || catalog.CurrentModelID(id) != id {
			return nil, ErrInvalidToken
		}
		if _, duplicate := allowed[id]; duplicate {
			return nil, ErrInvalidToken
		}
		allowed[id] = struct{}{}
	}
	return allowed, nil
}

func DelegatedModelScopeFrom(ctx context.Context) map[string]struct{} {
	if session := DelegatedSessionFrom(ctx); session != nil {
		return session.AllowedModels
	}
	return nil
}

func DelegatedModelAllowed(ctx context.Context, id string) bool {
	allowed := DelegatedModelScopeFrom(ctx)
	_, present := allowed[id]
	return allowed == nil || present
}
