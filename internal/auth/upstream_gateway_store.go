package auth

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	UpstreamGatewayIssuerCacheTTL      = time.Minute
	UpstreamGatewayIssuerMaxStaleness  = 5 * time.Minute
	upstreamGatewayIssuerRetryInterval = 5 * time.Second
)

var upstreamGatewayRSAAlgorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512"}

var (
	ErrUpstreamGatewayIssuersUnavailable = errors.New("auth: upstream gateway issuers unavailable")
	ErrUpstreamGatewayIssuerNotFound     = errors.New("auth: upstream gateway issuer not found")
	ErrUpstreamGatewayPublicKeyNotFound  = errors.New("auth: upstream gateway public key not found")
)

type UpstreamGatewayPublicKeyRecord struct {
	KID string
	PEM string
}

type UpstreamGatewayIssuerRecord struct {
	Issuer                   string
	Audience                 string
	Subjects                 []string
	Algorithms               []string
	MaxLifetime              time.Duration
	Leeway                   time.Duration
	SessionIssuerKID         string
	SessionHeaders           []string
	Surfaces                 []UpstreamGatewaySurface
	Disabled                 bool
	RetiredSessionIssuerKIDs []string
	PublicKeys               []UpstreamGatewayPublicKeyRecord
}

type UpstreamGatewayIssuerStore interface {
	ListUpstreamGatewayIssuers(ctx context.Context) ([]UpstreamGatewayIssuerRecord, error)
	UpsertUpstreamGatewayIssuer(ctx context.Context, record UpstreamGatewayIssuerRecord) error
	DisableUpstreamGatewayIssuer(ctx context.Context, issuer string) error
	DeleteUpstreamGatewayIssuer(ctx context.Context, issuer string) error
	ListRetiredUpstreamGatewaySessionIssuerKIDs(ctx context.Context, retiredAfter time.Time) ([]string, error)
	AddUpstreamGatewayPublicKey(ctx context.Context, issuer string, key UpstreamGatewayPublicKeyRecord) error
	RevokeUpstreamGatewayPublicKey(ctx context.Context, issuer, kid string) error
}

type upstreamGatewayIssuerCache struct {
	store       UpstreamGatewayIssuerStore
	now         func() time.Time
	mu          sync.Mutex
	records     []UpstreamGatewayIssuerRecord
	stored      []storedUpstreamGatewayIssuer
	deletedKIDs []string
	loadedAt    time.Time
	attemptedAt time.Time
}

type storedUpstreamGatewayIssuer struct {
	issuer                   UpstreamGatewayIssuer
	disabled                 bool
	retiredSessionIssuerKIDs []string
}

func (s *Service) WithUpstreamGatewayIssuerStore(store UpstreamGatewayIssuerStore, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	s.upstreamGateway.issuerCache = &upstreamGatewayIssuerCache{store: store, now: now}
	return s
}

func (c *upstreamGatewayIssuerCache) reload(ctx context.Context) ([]UpstreamGatewayIssuerRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.load(ctx, true); err != nil {
		return nil, err
	}
	return c.records, nil
}

func (c *upstreamGatewayIssuerCache) storedIssuers(ctx context.Context) ([]storedUpstreamGatewayIssuer, []string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.load(ctx, false); err != nil {
		return nil, nil, err
	}
	return c.stored, c.deletedKIDs, nil
}

func (c *upstreamGatewayIssuerCache) load(ctx context.Context, force bool) error {
	now := c.now()
	loaded := !c.loadedAt.IsZero()
	fresh := loaded && now.Sub(c.loadedAt) < UpstreamGatewayIssuerCacheTTL
	recentlyFailed := !c.attemptedAt.IsZero() && c.attemptedAt.After(c.loadedAt) && now.Sub(c.attemptedAt) < upstreamGatewayIssuerRetryInterval
	if !force && (fresh || recentlyFailed) {
		return c.checkUsable(now)
	}
	c.attemptedAt = now
	records, err := c.store.ListUpstreamGatewayIssuers(ctx)
	var deletedKIDs []string
	if err == nil {
		deletedKIDs, err = c.store.ListRetiredUpstreamGatewaySessionIssuerKIDs(ctx, now.Add(-SessionTokenMaxLifetime-2*SessionTokenLeeway))
	}
	if err != nil {
		if force {
			return fmt.Errorf("%w: %w", ErrUpstreamGatewayIssuersUnavailable, err)
		}
		return c.checkUsable(now)
	}
	stored := make([]storedUpstreamGatewayIssuer, 0, len(records))
	for _, record := range records {
		stored = append(stored, storedUpstreamGatewayIssuer{issuer: record.issuer(), disabled: record.Disabled, retiredSessionIssuerKIDs: record.RetiredSessionIssuerKIDs})
	}
	c.records = records
	c.stored = stored
	c.deletedKIDs = deletedKIDs
	c.loadedAt = now
	return nil
}

func (c *upstreamGatewayIssuerCache) checkUsable(now time.Time) error {
	if c.loadedAt.IsZero() || now.Sub(c.loadedAt) >= UpstreamGatewayIssuerMaxStaleness {
		return ErrUpstreamGatewayIssuersUnavailable
	}
	return nil
}

func (v upstreamGatewayVerifier) currentBindings(ctx context.Context) ([]UpstreamGatewayIssuer, []string, error) {
	if v.issuerCache == nil {
		return v.issuers, nil, nil
	}
	stored, deletedKIDs, err := v.issuerCache.storedIssuers(ctx)
	if err != nil {
		return nil, nil, err
	}
	issuers, retiredSessionIssuerKIDs := mergeUpstreamGatewayIssuers(v.issuers, stored)
	return issuers, append(retiredSessionIssuerKIDs, deletedKIDs...), nil
}

func mergeUpstreamGatewayIssuers(static []UpstreamGatewayIssuer, stored []storedUpstreamGatewayIssuer) ([]UpstreamGatewayIssuer, []string) {
	oidcIssuers := make(map[string]struct{}, len(static))
	for _, issuer := range static {
		if issuer.UsesOIDCDiscovery() {
			oidcIssuers[issuer.Issuer] = struct{}{}
		}
	}
	names := make(map[string]struct{}, len(stored))
	merged := make([]UpstreamGatewayIssuer, 0, len(static)+len(stored))
	var retiredSessionIssuerKIDs []string
	for _, entry := range stored {
		retiredSessionIssuerKIDs = append(retiredSessionIssuerKIDs, entry.retiredSessionIssuerKIDs...)
		if _, oidc := oidcIssuers[entry.issuer.Issuer]; oidc && !entry.disabled {
			retiredSessionIssuerKIDs = append(retiredSessionIssuerKIDs, entry.issuer.SessionIssuerKID)
			continue
		}
		names[entry.issuer.Issuer] = struct{}{}
		if entry.disabled {
			retiredSessionIssuerKIDs = append(retiredSessionIssuerKIDs, entry.issuer.SessionIssuerKID)
			continue
		}
		merged = append(merged, entry.issuer)
	}
	for _, issuer := range static {
		if _, shadowed := names[issuer.Issuer]; !shadowed {
			merged = append(merged, issuer)
		} else if issuer.SessionIssuerKID != "" {
			retiredSessionIssuerKIDs = append(retiredSessionIssuerKIDs, issuer.SessionIssuerKID)
		}
	}
	return merged, retiredSessionIssuerKIDs
}

func (r UpstreamGatewayIssuerRecord) issuer() UpstreamGatewayIssuer {
	keys := make([]UpstreamGatewayPublicKey, 0, len(r.PublicKeys))
	for _, record := range r.PublicKeys {
		key, err := parseStoredUpstreamGatewayPublicKey(record.PEM)
		if err == nil && key.KID == record.KID {
			keys = append(keys, key)
		}
	}
	return UpstreamGatewayIssuer{
		Issuer:           r.Issuer,
		PublicKeys:       keys,
		Leeway:           r.Leeway,
		Audience:         r.Audience,
		Subjects:         slices.Clone(r.Subjects),
		Algorithms:       slices.Clone(r.Algorithms),
		MaxLifetime:      r.MaxLifetime,
		SessionIssuerKID: r.SessionIssuerKID,
		SessionHeaders:   slices.Clone(r.SessionHeaders),
		Surfaces:         slices.Clone(r.Surfaces),
		storeManaged:     true,
	}
}

func parseStoredUpstreamGatewayPublicKey(raw string) (UpstreamGatewayPublicKey, error) {
	key, err := parseUpstreamGatewayPublicKey(raw)
	if err != nil {
		return UpstreamGatewayPublicKey{}, err
	}
	if _, ok := key.Key.(*rsa.PublicKey); !ok {
		return UpstreamGatewayPublicKey{}, fmt.Errorf("public key must be RSA")
	}
	return key, nil
}

func (s *Service) requireIssuerCache() (*upstreamGatewayIssuerCache, error) {
	if s.upstreamGateway.issuerCache == nil {
		return nil, fmt.Errorf("%w: no issuer store is configured", ErrUpstreamGatewayIssuersUnavailable)
	}
	return s.upstreamGateway.issuerCache, nil
}

func (s *Service) ListUpstreamGatewayIssuers(ctx context.Context) ([]UpstreamGatewayIssuerRecord, error) {
	cache, err := s.requireIssuerCache()
	if err != nil {
		return nil, err
	}
	return cache.reload(ctx)
}

func (s *Service) UpsertUpstreamGatewayIssuer(ctx context.Context, record UpstreamGatewayIssuerRecord) error {
	cache, err := s.requireIssuerCache()
	if err != nil {
		return err
	}
	record, err = validateUpstreamGatewayIssuerRecord(record)
	if err != nil {
		return err
	}
	if err := s.rejectOIDCIssuer(record.Issuer); err != nil {
		return err
	}
	if _, err := s.sessionIssuer(ctx, record.SessionIssuerKID, false); errors.Is(err, ErrInvalidToken) {
		return fmt.Errorf("%w: session issuer %q is not registered", ErrInvalidUpstreamGatewayIssuer, record.SessionIssuerKID)
	} else if err != nil {
		return err
	}
	if _, err := cache.reload(ctx); err != nil {
		return err
	}
	issuers, _, err := s.upstreamGateway.currentBindings(ctx)
	if err != nil {
		return err
	}
	for _, issuer := range issuers {
		if issuer.Issuer != record.Issuer && issuer.SessionIssuerKID == record.SessionIssuerKID {
			return fmt.Errorf("%w: session issuer is already bound to gateway issuer %q", ErrInvalidUpstreamGatewayIssuer, issuer.Issuer)
		}
	}
	return s.reloadIssuersAfterWrite(ctx, cache, cache.store.UpsertUpstreamGatewayIssuer(ctx, record))
}

func (s *Service) DisableUpstreamGatewayIssuer(ctx context.Context, issuer string) error {
	cache, err := s.requireIssuerCache()
	if err != nil {
		return err
	}
	if err := s.rejectOIDCIssuer(issuer); err != nil {
		return err
	}
	return s.reloadIssuersAfterWrite(ctx, cache, cache.store.DisableUpstreamGatewayIssuer(ctx, issuer))
}

func (s *Service) DeleteUpstreamGatewayIssuer(ctx context.Context, issuer string) error {
	cache, err := s.requireIssuerCache()
	if err != nil {
		return err
	}
	issuer = strings.TrimSpace(issuer)
	if err := s.rejectRestoredSessionBindingConflict(ctx, cache, issuer); err != nil {
		return err
	}
	return s.reloadIssuersAfterWrite(ctx, cache, cache.store.DeleteUpstreamGatewayIssuer(ctx, issuer))
}

func (s *Service) rejectRestoredSessionBindingConflict(ctx context.Context, cache *upstreamGatewayIssuerCache, issuer string) error {
	if _, err := cache.reload(ctx); err != nil {
		return err
	}
	bound, _, err := s.upstreamGateway.currentBindings(ctx)
	if err != nil {
		return err
	}
	for _, restored := range s.upstreamGateway.issuers {
		if restored.Issuer != issuer || restored.SessionIssuerKID == "" {
			continue
		}
		for _, other := range bound {
			if other.Issuer != issuer && other.SessionIssuerKID == restored.SessionIssuerKID {
				return fmt.Errorf("%w: deleting would restore an env issuer whose session issuer is bound to gateway issuer %q", ErrInvalidUpstreamGatewayIssuer, other.Issuer)
			}
		}
	}
	return nil
}

func (s *Service) AddUpstreamGatewayPublicKey(ctx context.Context, issuer, publicKeyPEM string) (string, error) {
	cache, err := s.requireIssuerCache()
	if err != nil {
		return "", err
	}
	if err := s.rejectOIDCIssuer(issuer); err != nil {
		return "", err
	}
	key, err := parseStoredUpstreamGatewayPublicKey(publicKeyPEM)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidUpstreamGatewayIssuer, err)
	}
	record := UpstreamGatewayPublicKeyRecord{KID: key.KID, PEM: strings.TrimSpace(publicKeyPEM) + "\n"}
	if err := s.reloadIssuersAfterWrite(ctx, cache, cache.store.AddUpstreamGatewayPublicKey(ctx, issuer, record)); err != nil {
		return "", err
	}
	return key.KID, nil
}

func (s *Service) RevokeUpstreamGatewayPublicKey(ctx context.Context, issuer, kid string) error {
	cache, err := s.requireIssuerCache()
	if err != nil {
		return err
	}
	if err := s.rejectOIDCIssuer(issuer); err != nil {
		return err
	}
	return s.reloadIssuersAfterWrite(ctx, cache, cache.store.RevokeUpstreamGatewayPublicKey(ctx, issuer, kid))
}

func (s *Service) rejectOIDCIssuer(issuerURL string) error {
	issuerURL = strings.TrimSpace(issuerURL)
	for _, issuer := range s.upstreamGateway.issuers {
		if issuer.Issuer == issuerURL && issuer.UsesOIDCDiscovery() {
			return fmt.Errorf("%w: issuer %q uses OIDC discovery", ErrInvalidUpstreamGatewayIssuer, issuerURL)
		}
	}
	return nil
}

func (s *Service) reloadIssuersAfterWrite(ctx context.Context, cache *upstreamGatewayIssuerCache, writeErr error) error {
	if writeErr != nil {
		return writeErr
	}
	if _, err := cache.reload(ctx); err != nil {
		cache.invalidate()
		return err
	}
	return nil
}

func (c *upstreamGatewayIssuerCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = nil
	c.stored = nil
	c.deletedKIDs = nil
	c.loadedAt = time.Time{}
}

func validateUpstreamGatewayIssuerRecord(record UpstreamGatewayIssuerRecord) (UpstreamGatewayIssuerRecord, error) {
	invalid := func(format string, args ...any) (UpstreamGatewayIssuerRecord, error) {
		return UpstreamGatewayIssuerRecord{}, fmt.Errorf("%w: "+format, append([]any{ErrInvalidUpstreamGatewayIssuer}, args...)...)
	}
	record.Issuer = strings.TrimSpace(record.Issuer)
	switch {
	case record.Issuer == "":
		return invalid("issuer is required")
	case strings.TrimSpace(record.Audience) == "":
		return invalid("issuer %q needs an audience", record.Issuer)
	case len(record.Subjects) == 0 || slices.Contains(record.Subjects, ""):
		return invalid("issuer %q needs non-empty allowed subjects", record.Issuer)
	case strings.TrimSpace(record.SessionIssuerKID) == "":
		return invalid("issuer %q needs a session issuer", record.Issuer)
	case record.MaxLifetime <= 0:
		return invalid("issuer %q max lifetime must be positive", record.Issuer)
	case record.Leeway <= 0 || record.Leeway > MaxUpstreamGatewayLeeway:
		return invalid("issuer %q leeway must be positive and at most %s", record.Issuer, MaxUpstreamGatewayLeeway)
	case len(record.Algorithms) == 0:
		return invalid("issuer %q needs at least one algorithm", record.Issuer)
	}
	for _, alg := range record.Algorithms {
		if !slices.Contains(upstreamGatewayRSAAlgorithms, alg) {
			return invalid("issuer %q algorithm %q is not an RSA signature algorithm", record.Issuer, alg)
		}
	}
	for _, name := range record.SessionHeaders {
		if !validHeaderName(name) {
			return invalid("issuer %q session header %q is not a valid header name", record.Issuer, name)
		}
	}
	if len(record.Surfaces) == 0 {
		record.Surfaces = slices.Clone(DefaultUpstreamGatewaySurfaces)
	}
	for _, surface := range record.Surfaces {
		if !slices.Contains(upstreamGatewaySurfaces, surface) {
			return invalid("issuer %q surface %q is not one of route, messages", record.Issuer, surface)
		}
	}
	record.Disabled = false
	record.PublicKeys = nil
	return record, nil
}
