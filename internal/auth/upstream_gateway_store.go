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

var upstreamGatewayStoredAlgorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512"}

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
	Issuer           string
	Audience         string
	Subjects         []string
	Algorithms       []string
	MaxLifetime      time.Duration
	Leeway           time.Duration
	SessionIssuerKID string
	SessionHeaders   []string
	Surfaces         []UpstreamGatewaySurface
	Disabled         bool
	PublicKeys       []UpstreamGatewayPublicKeyRecord
}

type UpstreamGatewayIssuerStore interface {
	ListUpstreamGatewayIssuers(ctx context.Context) ([]UpstreamGatewayIssuerRecord, error)
	UpsertUpstreamGatewayIssuer(ctx context.Context, record UpstreamGatewayIssuerRecord) error
	DisableUpstreamGatewayIssuer(ctx context.Context, issuer string) error
	AddUpstreamGatewayPublicKey(ctx context.Context, issuer string, key UpstreamGatewayPublicKeyRecord) error
	RevokeUpstreamGatewayPublicKey(ctx context.Context, issuer, kid string) error
}

type upstreamGatewayIssuerCache struct {
	store       UpstreamGatewayIssuerStore
	now         func() time.Time
	mu          sync.Mutex
	records     []UpstreamGatewayIssuerRecord
	loadedAt    time.Time
	attemptedAt time.Time
}

func (s *Service) WithUpstreamGatewayIssuerStore(store UpstreamGatewayIssuerStore, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	s.upstreamGateway.store = &upstreamGatewayIssuerCache{store: store, now: now}
	return s
}

func (c *upstreamGatewayIssuerCache) snapshot(ctx context.Context, force bool) ([]UpstreamGatewayIssuerRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	loaded := !c.loadedAt.IsZero()
	fresh := loaded && now.Sub(c.loadedAt) < UpstreamGatewayIssuerCacheTTL
	recentlyFailed := !c.attemptedAt.IsZero() && c.attemptedAt.After(c.loadedAt) && now.Sub(c.attemptedAt) < upstreamGatewayIssuerRetryInterval
	if !force && (fresh || recentlyFailed) {
		return c.usable(now)
	}
	c.attemptedAt = now
	records, err := c.store.ListUpstreamGatewayIssuers(ctx)
	if err != nil {
		if force {
			return nil, fmt.Errorf("%w: %w", ErrUpstreamGatewayIssuersUnavailable, err)
		}
		return c.usable(now)
	}
	c.records = records
	c.loadedAt = now
	return records, nil
}

func (c *upstreamGatewayIssuerCache) usable(now time.Time) ([]UpstreamGatewayIssuerRecord, error) {
	if c.loadedAt.IsZero() || now.Sub(c.loadedAt) >= UpstreamGatewayIssuerMaxStaleness {
		return nil, ErrUpstreamGatewayIssuersUnavailable
	}
	return c.records, nil
}

func (c *upstreamGatewayIssuerCache) cached() ([]UpstreamGatewayIssuerRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.usable(c.now()); err != nil {
		return nil, false
	}
	return c.records, true
}

func (v upstreamGatewayVerifier) currentIssuers(ctx context.Context) ([]UpstreamGatewayIssuer, error) {
	if v.store == nil {
		return v.issuers, nil
	}
	records, err := v.store.snapshot(ctx, false)
	if err != nil {
		return nil, err
	}
	return mergeUpstreamGatewayIssuers(v.issuers, records), nil
}

func (v upstreamGatewayVerifier) cachedIssuers() []UpstreamGatewayIssuer {
	if v.store == nil {
		return v.issuers
	}
	records, ok := v.store.cached()
	if !ok {
		return nil
	}
	return mergeUpstreamGatewayIssuers(v.issuers, records)
}

func mergeUpstreamGatewayIssuers(static []UpstreamGatewayIssuer, records []UpstreamGatewayIssuerRecord) []UpstreamGatewayIssuer {
	stored := make(map[string]struct{}, len(records))
	merged := make([]UpstreamGatewayIssuer, 0, len(static)+len(records))
	for _, record := range records {
		stored[record.Issuer] = struct{}{}
		if !record.Disabled {
			merged = append(merged, record.issuer())
		}
	}
	for _, issuer := range static {
		if _, shadowed := stored[issuer.Issuer]; !shadowed {
			merged = append(merged, issuer)
		}
	}
	return merged
}

func (r UpstreamGatewayIssuerRecord) issuer() UpstreamGatewayIssuer {
	keys := make([]UpstreamGatewayPublicKey, 0, len(r.PublicKeys))
	for _, stored := range r.PublicKeys {
		key, err := parseStoredUpstreamGatewayPublicKey(stored.PEM)
		if err == nil && key.KID == stored.KID {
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
		staticKeys:       true,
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

func (s *Service) requireUpstreamGatewayIssuerStore() (*upstreamGatewayIssuerCache, error) {
	if s.upstreamGateway.store == nil {
		return nil, fmt.Errorf("%w: no issuer store is configured", ErrUpstreamGatewayIssuersUnavailable)
	}
	return s.upstreamGateway.store, nil
}

func (s *Service) ListUpstreamGatewayIssuers(ctx context.Context) ([]UpstreamGatewayIssuerRecord, error) {
	cache, err := s.requireUpstreamGatewayIssuerStore()
	if err != nil {
		return nil, err
	}
	return cache.snapshot(ctx, true)
}

func (s *Service) UpsertUpstreamGatewayIssuer(ctx context.Context, record UpstreamGatewayIssuerRecord) error {
	cache, err := s.requireUpstreamGatewayIssuerStore()
	if err != nil {
		return err
	}
	record, err = validateUpstreamGatewayIssuerRecord(record)
	if err != nil {
		return err
	}
	records, err := cache.snapshot(ctx, true)
	if err != nil {
		return err
	}
	for _, issuer := range mergeUpstreamGatewayIssuers(s.upstreamGateway.issuers, records) {
		if issuer.Issuer != record.Issuer && issuer.SessionIssuerKID == record.SessionIssuerKID {
			return fmt.Errorf("%w: session issuer is already bound to gateway issuer %q", ErrInvalidUpstreamGatewayIssuer, issuer.Issuer)
		}
	}
	return s.writeUpstreamGatewayIssuers(ctx, cache, cache.store.UpsertUpstreamGatewayIssuer(ctx, record))
}

func (s *Service) DisableUpstreamGatewayIssuer(ctx context.Context, issuer string) error {
	cache, err := s.requireUpstreamGatewayIssuerStore()
	if err != nil {
		return err
	}
	return s.writeUpstreamGatewayIssuers(ctx, cache, cache.store.DisableUpstreamGatewayIssuer(ctx, issuer))
}

func (s *Service) AddUpstreamGatewayPublicKey(ctx context.Context, issuer, publicKeyPEM string) (string, error) {
	cache, err := s.requireUpstreamGatewayIssuerStore()
	if err != nil {
		return "", err
	}
	key, err := parseStoredUpstreamGatewayPublicKey(publicKeyPEM)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidUpstreamGatewayIssuer, err)
	}
	record := UpstreamGatewayPublicKeyRecord{KID: key.KID, PEM: strings.TrimSpace(publicKeyPEM) + "\n"}
	if err := s.writeUpstreamGatewayIssuers(ctx, cache, cache.store.AddUpstreamGatewayPublicKey(ctx, issuer, record)); err != nil {
		return "", err
	}
	return key.KID, nil
}

func (s *Service) RevokeUpstreamGatewayPublicKey(ctx context.Context, issuer, kid string) error {
	cache, err := s.requireUpstreamGatewayIssuerStore()
	if err != nil {
		return err
	}
	return s.writeUpstreamGatewayIssuers(ctx, cache, cache.store.RevokeUpstreamGatewayPublicKey(ctx, issuer, kid))
}

func (s *Service) writeUpstreamGatewayIssuers(ctx context.Context, cache *upstreamGatewayIssuerCache, writeErr error) error {
	if writeErr != nil {
		return writeErr
	}
	_, err := cache.snapshot(ctx, true)
	return err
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
		if !slices.Contains(upstreamGatewayStoredAlgorithms, alg) {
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
