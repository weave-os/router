package internalauth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
)

type Caller struct {
	Name  string
	Scope Scope
}

type Scope struct {
	Admin          bool
	InstallationID string
	SubscriberID   string
	OrganizationID string
}

func (s Scope) AllowsInstallation(id string) bool {
	if id == "" {
		return false
	}
	if s.Admin {
		return true
	}
	parsed, err := uuid.Parse(id)
	return err == nil && s.InstallationID == parsed.String()
}

func (s Scope) AllowsSubscriber(id string) bool {
	if id == "" {
		return false
	}
	if s.Admin {
		return true
	}
	parsed, err := uuid.Parse(id)
	return err == nil && s.SubscriberID == parsed.String()
}

func (s Scope) AllowsOrganization(id string) bool {
	if id == "" {
		return false
	}
	return s.Admin || s.OrganizationID == id
}

var ErrTenantScopeRejected = errors.New("internalauth: caller is not authorized for this tenant")

func AuthorizeInstallation(ctx context.Context, installationID string) error {
	caller, ok := CallerFromContext(ctx)
	if !ok || caller.Scope.AllowsInstallation(installationID) {
		return nil
	}
	return ErrTenantScopeRejected
}

func AuthorizeSubscriber(ctx context.Context, subscriberID string) error {
	caller, ok := CallerFromContext(ctx)
	if !ok || caller.Scope.AllowsSubscriber(subscriberID) {
		return nil
	}
	return ErrTenantScopeRejected
}

func AuthorizeOrganization(ctx context.Context, organizationID string) error {
	caller, ok := CallerFromContext(ctx)
	if !ok || caller.Scope.AllowsOrganization(organizationID) {
		return nil
	}
	return ErrTenantScopeRejected
}

type callerContextKey struct{}

func WithCaller(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, callerContextKey{}, caller)
}

func CallerFromContext(ctx context.Context) (Caller, bool) {
	caller, ok := ctx.Value(callerContextKey{}).(Caller)
	return caller, ok
}

type FieldSource int

const (
	FieldParam FieldSource = iota
	FieldQuery
	FieldJSON
)

type Field struct {
	Name   string
	Source FieldSource
	Key    string
}

func InstallationParam(key string) Field {
	return Field{Name: "installation_id", Source: FieldParam, Key: key}
}
func InstallationQuery(key string) Field {
	return Field{Name: "installation_id", Source: FieldQuery, Key: key}
}
func InstallationJSON(key string) Field {
	return Field{Name: "installation_id", Source: FieldJSON, Key: key}
}
func SubscriberParam(key string) Field {
	return Field{Name: "subscriber_id", Source: FieldParam, Key: key}
}
func SubscriberJSON(key string) Field {
	return Field{Name: "subscriber_id", Source: FieldJSON, Key: key}
}
func OrganizationQuery(key string) Field {
	return Field{Name: "organization_id", Source: FieldQuery, Key: key}
}

type credential struct {
	name    string
	token   string
	subject string
	scope   Scope
}

type Config struct {
	credentials []credential
}

type wireCredential struct {
	Name           string `json:"name"`
	Token          string `json:"token"`
	InstallationID string `json:"installation_id"`
	SubscriberID   string `json:"subscriber_id"`
	OrganizationID string `json:"organization_id"`
}

type wireConfig struct {
	Scoped []wireCredential `json:"scoped"`
	Admin  []wireCredential `json:"admin"`
}

type configBuilder struct {
	cfg  Config
	seen map[string]string
}

func (b *configBuilder) add(name, token, subject string, scope Scope) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("internal caller %q has an empty token", name)
	}
	if previous, exists := b.seen[token]; exists {
		return fmt.Errorf("internal token is configured for both %q and %q", previous, name)
	}
	b.seen[token] = name
	b.cfg.credentials = append(b.cfg.credentials, credential{name: name, token: token, subject: subject, scope: scope})
	return nil
}

func decodeWire(raw string) (wireConfig, error) {
	var wire wireConfig
	if strings.TrimSpace(raw) == "" {
		return wire, nil
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return wireConfig{}, errors.New("ROUTER_INTERNAL_CALLERS must be a JSON object")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return wireConfig{}, fmt.Errorf("ROUTER_INTERNAL_CALLERS is not valid JSON: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return wireConfig{}, errors.New("ROUTER_INTERNAL_CALLERS must contain exactly one JSON document")
	}
	return wire, nil
}

func Parse(raw, adminToken, legacyToken, legacyInstallationID string) (Config, error) {
	wire, err := decodeWire(raw)
	if err != nil {
		return Config{}, err
	}
	builder := &configBuilder{seen: make(map[string]string)}
	if err := builder.addAdminToken(adminToken); err != nil {
		return Config{}, err
	}
	if err := builder.addScoped(wire.Scoped); err != nil {
		return Config{}, err
	}
	if err := builder.addAdmin(wire.Admin); err != nil {
		return Config{}, err
	}
	if err := builder.addLegacy(legacyToken, legacyInstallationID); err != nil {
		return Config{}, err
	}
	return builder.cfg, nil
}

func (b *configBuilder) addScoped(entries []wireCredential) error {
	for i, entry := range entries {
		name := entry.Name
		if name == "" {
			name = fmt.Sprintf("scoped-%d", i)
		}
		scope, err := scopedScope(entry)
		if err != nil {
			return fmt.Errorf("internal caller %q: %w", name, err)
		}
		if err := b.add(name, entry.Token, name, scope); err != nil {
			return err
		}
	}
	return nil
}

func (b *configBuilder) addAdmin(entries []wireCredential) error {
	for i, entry := range entries {
		name := entry.Name
		if name == "" {
			name = fmt.Sprintf("admin-%d", i)
		}
		if entry.InstallationID != "" || entry.SubscriberID != "" || entry.OrganizationID != "" {
			return fmt.Errorf("administrative internal caller %q must not carry tenant identifiers", name)
		}
		if err := b.add(name, entry.Token, name, Scope{Admin: true}); err != nil {
			return err
		}
	}
	return nil
}

func (b *configBuilder) addAdminToken(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	const name = "internal-admin-token"
	return b.add(name, token, name, Scope{Admin: true})
}

func (b *configBuilder) addLegacy(token, installationID string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	installationID = strings.TrimSpace(installationID)
	if installationID == "" {
		return errors.New("ROUTER_INTERNAL_SERVICE_TOKEN requires ROUTER_INTERNAL_SCOPE_INSTALLATION_ID: an unscoped shared token is not accepted")
	}
	parsed, err := uuid.Parse(installationID)
	if err != nil {
		return fmt.Errorf("ROUTER_INTERNAL_SCOPE_INSTALLATION_ID is not a UUID: %w", err)
	}
	const name = "legacy-internal-service-token"
	return b.add(name, token, name, Scope{InstallationID: parsed.String()})
}

func scopedScope(entry wireCredential) (Scope, error) {
	scope := Scope{}
	if id := strings.TrimSpace(entry.InstallationID); id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return Scope{}, fmt.Errorf("installation_id must be a UUID: %w", err)
		}
		scope.InstallationID = parsed.String()
	}
	if id := strings.TrimSpace(entry.SubscriberID); id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return Scope{}, fmt.Errorf("subscriber_id must be a UUID: %w", err)
		}
		scope.SubscriberID = parsed.String()
	}
	if org := strings.TrimSpace(entry.OrganizationID); org != "" {
		scope.OrganizationID = org
	}
	if scope.InstallationID == "" && scope.SubscriberID == "" && scope.OrganizationID == "" {
		return Scope{}, errors.New("scoped caller must bind at least one tenant identifier")
	}
	return scope, nil
}

func (c Config) Enabled() bool { return len(c.credentials) > 0 }

func (c Config) Authenticate(presented string) (Caller, bool) {
	presented = strings.TrimSpace(presented)
	if presented == "" {
		return Caller{}, false
	}
	var found int
	var match = -1
	for i, cred := range c.credentials {
		equal := subtle.ConstantTimeCompare([]byte(presented), []byte(cred.token))
		found |= equal
		mask := -equal
		match = (match &^ mask) | (i & mask)
	}
	if found != 1 || match < 0 || match >= len(c.credentials) {
		return Caller{}, false
	}
	cred := c.credentials[match]
	return Caller{Name: cred.subject, Scope: cred.scope}, true
}
