package middleware_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	callerInstallationID = "inst-shared-allowance"
	otherInstallationID  = "inst-other-allowance"
	callerPoolSubjectID  = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	aliceSubjectID       = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	bobSubjectID         = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	keyOwnerSubjectID    = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	outsiderSubjectID    = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
)

// projectedEmails stands in for Weave's member-email projection, keyed by
// installation so an address only resolves where it was projected.
type projectedEmails map[string]map[string]string

func (p projectedEmails) GetSubscriberForEmail(_ context.Context, installationID, email string) (string, error) {
	subjectID, ok := p[installationID][email]
	if !ok {
		return "", sql.ErrNoRows
	}
	return subjectID, nil
}

func (projectedEmails) GetCredentialSubject(_ context.Context, subjectID, _ string) (*auth.CredentialSubject, error) {
	return &auth.CredentialSubject{ID: subjectID, ProjectionComplete: true, AccessEnabled: true}, nil
}

func (p projectedEmails) GetEmailForSubject(_ context.Context, installationID, subjectID string) (string, error) {
	for email, id := range p[installationID] {
		if id == subjectID {
			return email, nil
		}
	}
	return "", sql.ErrNoRows
}

type unavailableEmails struct{ projectedEmails }

func (unavailableEmails) GetSubscriberForEmail(context.Context, string, string) (string, error) {
	return "", errors.New("projection unavailable")
}

func teamEmails() projectedEmails {
	return projectedEmails{
		callerInstallationID: {"alice@example.test": aliceSubjectID, "bob@example.test": bobSubjectID},
		otherInstallationID:  {"outsider@example.test": outsiderSubjectID},
	}
}

type callerAllowanceResult struct {
	status     int
	metered    []entitlement.SubscriberID
	usageReads int
	writes     int
}

func runCallerAllowance(t *testing.T, identities auth.CredentialSubjectLookup, credentialSubjectID, email string) callerAllowanceResult {
	t.Helper()
	gin.SetMode(gin.TestMode)
	const routerToken = "rk_caller_allowance"
	hash, prefix, suffix := auth.APITokenFingerprint(routerToken)
	apiKey := &auth.APIKey{ID: "key-caller-allowance", InstallationID: callerInstallationID, CredentialSubjectID: credentialSubjectID, KeyHash: hash, KeyPrefix: prefix, KeySuffix: suffix}
	installation := &auth.Installation{ID: callerInstallationID, PoolSubjectID: callerPoolSubjectID}
	repo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{hash: {apiKey: apiKey, installation: installation}}}
	svc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithCredentialSubjectLookup(identities)

	var result callerAllowanceResult
	entitlements := &stubEntitlements{current: activeSubscriberEntitlement(), found: true, observe: func(id entitlement.SubscriberID) {
		result.metered = append(result.metered, id)
	}}
	allowances := &stubAllowances{}
	allowance := entitlement.NewService(entitlements, allowances).WithClock(func() time.Time { return allowanceNow })

	engine := gin.New()
	engine.Use(middleware.WithAuth(svc, false), middleware.WithCallerSubscriber(svc), middleware.WithSubscriberAllowance(allowance, credentials.RequestPresentsCoveringSubscription))
	engine.POST("/v1/messages", func(c *gin.Context) { c.Status(http.StatusOK) })

	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	request.Header.Set(middleware.RouterKeyHeader, routerToken)
	if email != "" {
		request.Header.Set("X-Weave-User-Email", email)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	result.status = recorder.Code
	result.usageReads = allowances.usageReads
	result.writes = allowances.writes
	return result
}

// One organization key serves many people: the caller's email picks whose
// included allowance the turn spends.
func TestSharedKeySpendsTheCallersOwnAllowance(t *testing.T) {
	alice := runCallerAllowance(t, teamEmails(), "", "Alice@Example.test")
	bob := runCallerAllowance(t, teamEmails(), "", "bob@example.test")

	require.Equal(t, http.StatusOK, alice.status)
	require.Equal(t, http.StatusOK, bob.status)
	assert.Equal(t, []entitlement.SubscriberID{aliceSubjectID}, alice.metered)
	assert.Equal(t, []entitlement.SubscriberID{bobSubjectID}, bob.metered)
}

// Without a projected caller there is no person to charge, so the turn has no
// included allowance and falls through to credits; the installation pool is
// read only for its plan and spent window, and never spent.
func TestSharedKeyWithoutAProjectedCallerSpendsNoAllowance(t *testing.T) {
	for name, email := range map[string]string{
		"no email":                        "",
		"unprojected email":               "stranger@example.test",
		"email from another installation": "outsider@example.test",
	} {
		t.Run(name, func(t *testing.T) {
			result := runCallerAllowance(t, teamEmails(), "", email)
			require.Equal(t, http.StatusOK, result.status)
			assert.Equal(t, []entitlement.SubscriberID{callerPoolSubjectID}, result.metered)
			assert.LessOrEqual(t, result.usageReads, 1)
			assert.Zero(t, result.writes)
		})
	}
}

// A personal key already names its owner; a teammate's email on it does not
// move the charge.
func TestPersonalKeyKeepsItsOwnersAllowance(t *testing.T) {
	result := runCallerAllowance(t, teamEmails(), keyOwnerSubjectID, "alice@example.test")
	require.Equal(t, http.StatusOK, result.status)
	assert.Equal(t, []entitlement.SubscriberID{keyOwnerSubjectID}, result.metered)
}

// An unreadable projection must not silently bill credits for a person who has
// allowance left.
func TestSharedKeyRefusesWhenTheCallerCannotBeResolved(t *testing.T) {
	result := runCallerAllowance(t, unavailableEmails{}, "", "alice@example.test")
	assert.Equal(t, http.StatusServiceUnavailable, result.status)
	assert.Empty(t, result.metered)
}
