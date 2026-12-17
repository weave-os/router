package middleware_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubBillingRepo is the minimum surface of billing.Repo needed to drive
// middleware.WithBalanceCheck through every branch. Each scenario flips
// the two fields; the debit and existence methods are unused here.
type stubBillingRepo struct {
	balance     int64
	override    bool
	balanceErr  error
	overrideErr error
	// Per-key spend-cap fields, exercised by WithAPIKeySpendCap.
	spendMicros int64
	capMicros   *int64
	spendFound  bool
	spendErr    error
	// Org monthly spend-cap fields, exercised by WithOrgMonthlySpendCap.
	// mu guards orgMonthSpent/orgMonthReserved so concurrent reservations
	// serialize the way the real single-statement claim does.
	mu               sync.Mutex
	orgMonthClaims   map[uuid.UUID]int64
	orgMonthSpent    int64
	orgMonthLimit    *int64
	orgMonthErr      error
	orgMonthReserved int64
	orgMonthBucket   time.Time
	balanceOrgIDs    []string
	orgMonthOrgIDs   []string
}

func (r *stubBillingRepo) GetBalance(_ context.Context, organizationID string) (int64, error) {
	r.balanceOrgIDs = append(r.balanceOrgIDs, organizationID)
	return r.balance, r.balanceErr
}
func (r *stubBillingRepo) HasActiveOverride(_ context.Context, _ string) (bool, error) {
	return r.override, r.overrideErr
}
func (r *stubBillingRepo) DebitInference(_ context.Context, _ billing.DebitParams) (int64, error) {
	return 0, nil
}
func (r *stubBillingRepo) GetAPIKeySpend(_ context.Context, _ string) (int64, *int64, bool, error) {
	return r.spendMicros, r.capMicros, r.spendFound, r.spendErr
}
func (r *stubBillingRepo) GetUserMonthlySpendAndLimit(_ context.Context, _, _ string) (int64, *int64, int64, error) {
	return 0, nil, 0, nil
}
func (r *stubBillingRepo) GetOrgMonthlySpendAndLimit(_ context.Context, organizationID string) (int64, *int64, error) {
	r.orgMonthOrgIDs = append(r.orgMonthOrgIDs, organizationID)
	return r.orgMonthSpent, r.orgMonthLimit, r.orgMonthErr
}

// ReserveOrgMonthlySpend mirrors the atomic admission rule: under the lock it
// claims the whole bound, or refuses when the remaining headroom cannot fund it
// while another reservation is outstanding. Only a lone claim may clamp into
// headroom smaller than the bound.
func (r *stubBillingRepo) ReserveOrgMonthlySpend(_ context.Context, _ string, boundMicros int64) (billing.OrgMonthlySpendReservationRow, error) {
	if r.orgMonthErr != nil {
		return billing.OrgMonthlySpendReservationRow{}, r.orgMonthErr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.orgMonthLimit == nil {
		return billing.OrgMonthlySpendReservationRow{HasCap: false}, nil
	}
	limit := *r.orgMonthLimit
	bucket := r.orgMonthBucket
	if bucket.IsZero() {
		bucket = time.Date(time.Now().UTC().Year(), time.Now().UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	remaining := limit - r.orgMonthSpent - r.orgMonthReserved
	if remaining <= 0 || (remaining < boundMicros && r.orgMonthReserved > 0) {
		return billing.OrgMonthlySpendReservationRow{HasCap: true, SpentMicros: r.orgMonthSpent, ReservedMicros: r.orgMonthReserved, LimitUsdMicros: r.orgMonthLimit, Bucket: bucket}, nil
	}
	claimed := min(boundMicros, remaining)
	if claimed <= 0 {
		claimed = 1
	}
	r.orgMonthReserved += claimed
	reservationID := uuid.New()
	if r.orgMonthClaims == nil {
		r.orgMonthClaims = map[uuid.UUID]int64{}
	}
	r.orgMonthClaims[reservationID] = claimed
	return billing.OrgMonthlySpendReservationRow{HasCap: true, Reserved: true, ClaimedMicros: claimed, SpentMicros: r.orgMonthSpent, ReservedMicros: r.orgMonthReserved, LimitUsdMicros: r.orgMonthLimit, Bucket: bucket, ReservationID: reservationID}, nil
}

func (r *stubBillingRepo) ReleaseOrgMonthlySpend(_ context.Context, reservationID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	amountMicros, held := r.orgMonthClaims[reservationID]
	if !held {
		return nil
	}
	delete(r.orgMonthClaims, reservationID)
	r.orgMonthReserved -= amountMicros
	if r.orgMonthReserved < 0 {
		r.orgMonthReserved = 0
	}
	return nil
}
func (r *stubBillingRepo) BillingTablesExist(_ context.Context) (bool, error) {
	return true, nil
}
func (r *stubBillingRepo) GetAutopayConfig(_ context.Context, _ billing.Owner) (bool, int64, error) {
	return false, 0, nil
}

func withInstallation(c *gin.Context, externalID string) {
	c.Set("router_installation", &auth.Installation{
		ID:                          "00000000-0000-0000-0000-000000000001",
		ExternalID:                  externalID,
		WeaveCreditInferenceEnabled: true,
	})
}

func withUsageBypassInstallation(c *gin.Context, externalID string) {
	c.Set("router_installation", &auth.Installation{
		ID:                          "00000000-0000-0000-0000-000000000001",
		ExternalID:                  externalID,
		UsageBypassEnabled:          true,
		WeaveCreditInferenceEnabled: true,
	})
}

func runMiddleware(t *testing.T, repo billing.Repo, threshold int64) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	engine.GET("/v1/messages", func(c *gin.Context) {
		// Synthetic auth: pre-stash the installation the way WithAuth would.
		withInstallation(c, "org_x")
		middleware.WithBalanceCheck(svc, threshold, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil)
	engine.ServeHTTP(w, req)
	return w, reached
}

// runMiddlewareWith drives WithBalanceCheck on routePath (the gin route the
// exemption's route-scoping keys off) with a caller-supplied installation setter
// and an optional Authorization header. authHeader is set verbatim when non-empty.
func runMiddlewareWith(t *testing.T, repo billing.Repo, setInstall func(*gin.Context), authHeader string) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	engine.GET("/v1/messages", func(c *gin.Context) {
		setInstall(c)
		middleware.WithBalanceCheck(svc, 0, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	engine.ServeHTTP(w, req)
	return w, reached
}

func TestWithBalanceCheck_402WhenBelowThreshold(t *testing.T) {
	repo := &stubBillingRepo{balance: 999_999} // just under $1
	w, reached := runMiddleware(t, repo, 1_000_000)
	assert.False(t, reached, "handler must not be reached when balance is below threshold")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)

	var envelope struct {
		Error struct {
			Code             string `json:"code"`
			TopUpURL         string `json:"top_up_url"`
			BalanceUSDMicros int64  `json:"balance_usd_micros"`
			Message          string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	body := envelope.Error
	assert.Equal(t, "insufficient_credits", body.Code)
	assert.Equal(t, middleware.TopUpURL, body.TopUpURL)
	assert.Equal(t, int64(999_999), body.BalanceUSDMicros, "402 body echoes the actual balance for client UX")
	assert.NotEmpty(t, body.Message)
}

func TestWithBalanceCheck_402WhenBalanceRowMissing(t *testing.T) {
	repo := &stubBillingRepo{balanceErr: billing.ErrBalanceRowMissing}
	w, reached := runMiddleware(t, repo, 1_000_000)
	assert.False(t, reached)
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

func TestWithBalanceCheck_PassesWhenAboveThreshold(t *testing.T) {
	repo := &stubBillingRepo{balance: 50_000_000} // $50
	_, reached := runMiddleware(t, repo, 1_000_000)
	assert.True(t, reached, "request must reach handler when balance is healthy")
}

func TestWithBalanceCheck_FlagsOrganizationPrepaidAdmission(t *testing.T) {
	for _, test := range []struct {
		name string
		repo *stubBillingRepo
		want bool
	}{
		{name: "funded balance", repo: &stubBillingRepo{balance: 50_000_000}, want: true},
		{name: "billing override", repo: &stubBillingRepo{override: true}, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			svc := billing.NewService(test.repo)
			engine := gin.New()
			var admitted bool
			engine.GET("/probe", func(c *gin.Context) {
				withInstallation(c, "org_x")
				middleware.WithBalanceCheck(svc, 1_000_000, credentials.RequestHasCustomerFunding)(c)
				if c.IsAborted() {
					return
				}
				admitted = billing.OrganizationPrepaidFromContext(c.Request.Context())
				c.Status(http.StatusOK)
			})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/probe", nil))
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, test.want, admitted)
		})
	}
}

func TestWithBalanceCheck_OverrideShortCircuitsAndFlagsContext(t *testing.T) {
	// Override path must (a) reach the handler, (b) plant the override
	// flag on the request context so the proxy's debit hook records a
	// delta=0 ledger row downstream.
	repo := &stubBillingRepo{override: true}
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	var hasOverride bool
	engine.GET("/probe", func(c *gin.Context) {
		withInstallation(c, "org_internal")
		middleware.WithBalanceCheck(svc, 1_000_000, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		hasOverride = billing.HasOverrideFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/probe", nil)
	engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, hasOverride, "override flag must reach the request context")
}

func TestWithBalanceCheck_FailClosedOnRepoError(t *testing.T) {
	// A transient DB error reading the balance must fail closed. In a
	// prepaid credit system, letting the request through with an unknown
	// balance creates an unbilled-usage window where platform spend is
	// incurred but no debit is possible. 503 prompts the client to retry
	// rather than silently spend against an unknown balance.
	repo := &stubBillingRepo{balanceErr: errors.New("conn refused")}
	w, reached := runMiddleware(t, repo, 1_000_000)
	assert.False(t, reached, "infra error must not allow request through")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	body := envelope.Error
	assert.Equal(t, "billing_unavailable", body.Code)
	assert.NotEmpty(t, body.Message)
}

func TestWithBalanceCheck_AllowsZeroThreshold(t *testing.T) {
	// minBalanceMicros=0 means "only 402 when the balance is actually
	// at or below zero". A small positive balance must pass through.
	repo := &stubBillingRepo{balance: 1}
	_, reached := runMiddleware(t, repo, 0)
	assert.True(t, reached, "positive balance must pass when threshold is zero")
}

func TestWithBalanceCheck_BlocksAtZeroWhenThresholdIsZero(t *testing.T) {
	// At threshold=0, balance=0 still trips the ≤ check and returns 402.
	repo := &stubBillingRepo{balance: 0}
	w, reached := runMiddleware(t, repo, 0)
	assert.False(t, reached)
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

func TestWithBalanceCheck_ProductionThresholdBlocksAtZeroAndAdmitsOneMicro(t *testing.T) {
	w, reached := runMiddleware(t, &stubBillingRepo{balance: 0}, billing.MinBalanceMicros)
	assert.False(t, reached, "a zero balance must be refused at the production threshold")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)

	_, reached = runMiddleware(t, &stubBillingRepo{balance: 1}, billing.MinBalanceMicros)
	assert.True(t, reached, "a one-micro balance must pass the production threshold")
}

func TestWithBalanceCheck_SkipsWhenInstallationMissing(t *testing.T) {
	// Synthetic / unauthed request — should never happen because WithAuth
	// runs first, but the middleware must not panic. Pass-through.
	gin.SetMode(gin.TestMode)
	repo := &stubBillingRepo{}
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	engine.GET("/probe", func(c *gin.Context) {
		// Note: no withInstallation() call.
		middleware.WithBalanceCheck(svc, 1_000_000, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/probe", nil)
	engine.ServeHTTP(w, req)
	assert.True(t, reached)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithBalanceCheck_ExemptsSubscriptionRequest(t *testing.T) {
	// A $0 balance must still pass when the request carries a Claude subscription
	// bearer — that turn is served on the caller's own plan and debits $0, so
	// prepaid credits don't apply.
	repo := &stubBillingRepo{balance: 0}
	setInstall := func(c *gin.Context) { withInstallation(c, "org_sub") }
	w, reached := runMiddlewareWith(t, repo, setInstall, "Bearer sk-ant-oat-abc123")
	assert.True(t, reached, "subscription request must pass even at zero balance")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithBalanceCheck_402sWithoutSubscriptionCredential(t *testing.T) {
	// NO subscription credential, NO usage-bypass gate — the turn routes to
	// a paid model, so a depleted balance must still 402.
	repo := &stubBillingRepo{balance: 0}
	setInstall := func(c *gin.Context) { withInstallation(c, "org_sub") }
	w, reached := runMiddlewareWith(t, repo, setInstall, "")
	assert.False(t, reached, "no subscription credential means the paid path is gated")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

func TestWithBalanceCheck_ExemptsSubscriptionRegardlessOfUsageBypass(t *testing.T) {
	// Subscription bearer present, but the org has NOT enabled the usage-bypass
	// gate. The exemption now depends only on the presence of a covering
	// subscription credential — not on UsageBypassEnabled, which controls the
	// routing bypass lane, not the billing gate. A subscription-turn is always
	// free for the org, so a depleted prepaid balance must NOT 402 it.
	repo := &stubBillingRepo{balance: 0}
	setInstall := func(c *gin.Context) { withInstallation(c, "org_prepaid") }
	w, reached := runMiddlewareWith(t, repo, setInstall, "Bearer sk-ant-oat-abc123")
	assert.True(t, reached, "a subscription request must pass regardless of usage-bypass config")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithBalanceCheck_ExemptsSubscriptionWhenBalanceRowMissing(t *testing.T) {
	// The original 402 bug: a subscription org that never had a balance row.
	// Its turns are free, so a missing row must exempt, not 402.
	repo := &stubBillingRepo{balanceErr: billing.ErrBalanceRowMissing}
	setInstall := func(c *gin.Context) { withUsageBypassInstallation(c, "org_sub") }
	w, reached := runMiddlewareWith(t, repo, setInstall, "Bearer sk-ant-oat-abc123")
	assert.True(t, reached, "subscription request with no balance row must pass")
	assert.Equal(t, http.StatusOK, w.Code)
}

// runMiddlewarePrep drives WithBalanceCheck with a caller-supplied prep hook
// that runs before the middleware (to stash installation + request-context
// values the way WithAuth would), returning the recorder, whether the handler
// was reached, and whether the override context flag was planted.
func runMiddlewarePrep(t *testing.T, repo billing.Repo, routePath string, prep func(*gin.Context)) (*httptest.ResponseRecorder, bool, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	hasOverride := false
	engine.GET(routePath, func(c *gin.Context) {
		prep(c)
		middleware.WithBalanceCheck(svc, 0, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		hasOverride = billing.HasOverrideFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, routePath, nil)
	engine.ServeHTTP(w, req)
	return w, reached, hasOverride
}

// stashAnthropicSub plants a Claude OAuth value on the request context.
func stashAnthropicSub(c *gin.Context, value string) {
	ctx := context.WithValue(c.Request.Context(), credentials.AnthropicSubscriptionContextKey{}, value)
	c.Request = c.Request.WithContext(ctx)
}

// stashCodexSub plants a dedicated Codex subscription (JWT + account id) on the
// request context the way WithAuth does. Both are required for a usable Codex sub.
func stashCodexSub(c *gin.Context, token, accountID string) {
	ctx := context.WithValue(c.Request.Context(), credentials.OpenAISubscriptionContextKey{}, token)
	ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, accountID)
	c.Request = c.Request.WithContext(ctx)
}

func TestWithBalanceCheck_402sJunkAnthropicOAuth(t *testing.T) {
	// A junk OAuth value is never injected as a
	// subscription (injection requires sk-ant-oat), so the gate must NOT treat
	// it as one — otherwise a bypass org routes paid turns on deployment keys at
	// $0. Detection validates the credential, not a bare presence check.
	repo := &stubBillingRepo{balance: 0}
	prep := func(c *gin.Context) {
		withUsageBypassInstallation(c, "org_sub")
		stashAnthropicSub(c, "not-a-real-token")
	}
	w, reached, _ := runMiddlewarePrep(t, repo, "/v1/messages", prep)
	assert.False(t, reached, "junk OAuth value must not exempt the gate")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

func TestWithBalanceCheck_ExemptsValidAnthropicOAuth(t *testing.T) {
	// A valid sk-ant-oat token on the authenticated request must exempt,
	// mirroring credential injection's acceptance.
	repo := &stubBillingRepo{balance: 0}
	prep := func(c *gin.Context) {
		withUsageBypassInstallation(c, "org_sub")
		stashAnthropicSub(c, "sk-ant-oat01-valid-token")
	}
	w, reached, _ := runMiddlewarePrep(t, repo, "/v1/messages", prep)
	assert.True(t, reached, "a valid subscription must exempt the gate")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithBalanceCheck_OverrideFlagSetEvenForSubscriptionRequest(t *testing.T) {
	// An override org that also presents a subscription credential must still get
	// the override context flag (so the debit hook writes delta=0 for ALL turns),
	// not be short-circuited by the subscription exemption before CheckBalance.
	repo := &stubBillingRepo{override: true}
	prep := func(c *gin.Context) {
		withUsageBypassInstallation(c, "org_override")
		stashAnthropicSub(c, "sk-ant-oat01-valid-token")
	}
	w, reached, hasOverride := runMiddlewarePrep(t, repo, "/v1/messages", prep)
	assert.True(t, reached, "override org must reach the handler")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, hasOverride, "override flag must be planted even when a subscription is present")
}

func TestWithBalanceCheck_ExemptsCodexSubscriptionOnOpenAIRoute(t *testing.T) {
	// A Codex subscription covers the OpenAI chat/responses APIs, so a bypass
	// org presenting one on /v1/responses at $0 balance must be exempt.
	repo := &stubBillingRepo{balance: 0}
	prep := func(c *gin.Context) {
		withUsageBypassInstallation(c, "org_codex")
		stashCodexSub(c, "eyJhbGciOi.codex.jwt", "acct-abc-123")
	}
	w, reached, _ := runMiddlewarePrep(t, repo, "/v1/responses", prep)
	assert.True(t, reached, "a Codex subscription must exempt an OpenAI-route request")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithBalanceCheck_402sCodexSubscriptionOnAnthropicRoute(t *testing.T) {
	// The greptile P1: a Codex subscription can't serve /v1/messages, so the turn
	// would route to a paid Anthropic model. The exemption is route-scoped, so a
	// Codex sub on the Anthropic route must NOT exempt — a depleted balance 402s.
	repo := &stubBillingRepo{balance: 0}
	prep := func(c *gin.Context) {
		withUsageBypassInstallation(c, "org_codex")
		stashCodexSub(c, "eyJhbGciOi.codex.jwt", "acct-abc-123")
	}
	w, reached, _ := runMiddlewarePrep(t, repo, "/v1/messages", prep)
	assert.False(t, reached, "a Codex sub must not exempt an Anthropic-route request")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

func TestWithBalanceCheck_SubscriptionOnlyAtDepletedBalance(t *testing.T) {
	// At the prepaid threshold, a subscription-covered request is NOT 402'd: it
	// passes through flagged subscription-only so the proxy serves it on the
	// caller's own subscription (or refuses a would-be-paid turn), never on a
	// paid model.
	repo := &stubBillingRepo{balance: 0}
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	subOnly := false
	engine.GET("/v1/messages", func(c *gin.Context) {
		withInstallation(c, "org_sub")
		c.Request.Header.Set("Authorization", "Bearer sk-ant-oat-abc123")
		middleware.WithBalanceCheck(svc, 0, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		subOnly = billing.SubscriptionOnlyFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
	assert.True(t, reached, "subscription request at the prepaid threshold must pass through")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, subOnly, "at the prepaid threshold the request must be flagged subscription-only")
}

func TestWithBalanceCheck_DepletedBalanceOwesNoByokFeeAtZeroRate(t *testing.T) {
	// A depleted organization cannot pay a BYOK fee: with a fee rate above zero
	// the customer's key may not serve the turn, while at the default zero rate
	// a $0 or negative balance leaves it free to serve.
	for name, tc := range map[string]struct {
		balance int64
		feeRate float64
		owed    bool
	}{
		"zero_balance_zero_fee":     {balance: 0},
		"negative_balance_zero_fee": {balance: -500},
		"zero_balance_fee_charged":  {balance: 0, feeRate: 0.05, owed: true},
	} {
		t.Run(name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			svc := billing.NewService(&stubBillingRepo{balance: tc.balance}).WithByokFeeRate(tc.feeRate)
			engine := gin.New()
			var reason billing.SubscriptionOnlyReason
			owed := false
			engine.GET("/v1/messages", func(c *gin.Context) {
				withInstallation(c, "org_sub")
				c.Request.Header.Set("Authorization", "Bearer sk-ant-oat-abc123")
				middleware.WithBalanceCheck(svc, 0, credentials.RequestHasCustomerFunding)(c)
				if c.IsAborted() {
					return
				}
				reason, _ = billing.SubscriptionOnlyReasonFromContext(c.Request.Context())
				owed = billing.ByokFeeUnpayable(c.Request.Context())
				c.Status(http.StatusOK)
			})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, billing.SubscriptionOnlyCreditsDepleted, reason)
			assert.Equal(t, tc.owed, owed)
		})
	}
}

func TestWithBalanceCheck_SubscriptionOnlyWhenBalanceRowMissing(t *testing.T) {
	// A missing balance row is equivalent to depleted prepaid credits for a
	// subscription-covered request: allow the caller's own subscription, but do
	// not permit paid failover.
	repo := &stubBillingRepo{balanceErr: billing.ErrBalanceRowMissing}
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	subOnly := false
	engine.GET("/v1/messages", func(c *gin.Context) {
		withInstallation(c, "org_sub")
		c.Request.Header.Set("Authorization", "Bearer sk-ant-oat-abc123")
		middleware.WithBalanceCheck(svc, 0, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		subOnly = billing.SubscriptionOnlyFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
	assert.True(t, reached, "subscription request with no balance row must pass through")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, subOnly, "missing balance row must force subscription-only serving")
}

func TestWithBalanceCheck_NonSubscriptionStill402sBelowZero(t *testing.T) {
	// The subscription-only pass-through is scoped to subscription-covered
	// requests. A regular prepaid org (no subscription credential) below zero
	// must still 402.
	repo := &stubBillingRepo{balance: -1}
	setInstall := func(c *gin.Context) { withInstallation(c, "org_sub") }
	w, reached := runMiddlewareWith(t, repo, setInstall, "")
	assert.False(t, reached, "a non-subscription request below zero must still gate")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

// stashSubscriberCoverage plants the Max/Boost coverage WithSubscriberAllowance
// attaches upstream of the org billing gates.
func stashSubscriberCoverage(c *gin.Context) {
	coverage := entitlement.Coverage{
		SubscriberID:       "11111111-1111-1111-1111-111111111111",
		EntitlementVersion: 1,
		Plan:               entitlement.PlanMax,
	}
	c.Request = c.Request.WithContext(entitlement.WithCoverage(c.Request.Context(), coverage))
}

func TestWithBalanceCheck_ExemptsSubscriberAllowanceCoveredRequest(t *testing.T) {
	// A covered turn debits 0 on the org balance and settles against the
	// subscriber's allowance, so a depleted org balance must not 402 it.
	repo := &stubBillingRepo{balance: 0}
	w, reached, _ := runMiddlewarePrep(t, repo, "/v1/messages", func(c *gin.Context) {
		withInstallation(c, "org_subscriber")
		stashSubscriberCoverage(c)
	})
	assert.True(t, reached, "an allowance-covered turn is not gated on org prepaid credits")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithBalanceCheck_MarksWeaveCreditsDenied(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		gin.SetMode(gin.TestMode)
		svc := billing.NewService(&stubBillingRepo{balance: 50_000_000})
		engine := gin.New()
		var denied bool
		engine.GET("/probe", func(c *gin.Context) {
			c.Set("router_installation", &auth.Installation{ID: "00000000-0000-0000-0000-000000000001", ExternalID: "org_x", WeaveCreditInferenceEnabled: allowed})
			middleware.WithBalanceCheck(svc, 1_000_000, credentials.RequestHasCustomerFunding)(c)
			denied = billing.WeaveCreditsDeniedFromContext(c.Request.Context())
			c.Status(http.StatusOK)
		})
		engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/probe", nil))
		assert.Equal(t, !allowed, denied, "allowed=%v", allowed)
	}
}

func TestWithBalanceCheck_CreditsDisabledIgnoresBalance(t *testing.T) {
	cases := map[string]*stubBillingRepo{
		"depleted":    {balance: -1},
		"row missing": {balanceErr: billing.ErrBalanceRowMissing},
		"read error":  {balanceErr: errors.New("db down")},
		"override":    {balance: -1, override: true},
	}
	for name, repo := range cases {
		t.Run(name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			svc := billing.NewService(repo)
			engine := gin.New()
			var reached, subOnly, denied, override bool
			engine.GET("/v1/messages", func(c *gin.Context) {
				c.Set("router_installation", &auth.Installation{ID: "00000000-0000-0000-0000-000000000001", ExternalID: "org_keys_only"})
				middleware.WithBalanceCheck(svc, 0, credentials.RequestHasCustomerFunding)(c)
				if c.IsAborted() {
					return
				}
				reached = true
				subOnly = billing.SubscriptionOnlyFromContext(c.Request.Context())
				denied = billing.WeaveCreditsDeniedFromContext(c.Request.Context())
				override = billing.HasOverrideFromContext(c.Request.Context())
				c.Status(http.StatusOK)
			})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
			assert.Equal(t, repo.override, override, "an override still exempts monthly spend caps")
			assert.True(t, reached, "a credits-disabled installation must not be gated on its balance")
			assert.Equal(t, http.StatusOK, w.Code)
			assert.False(t, subOnly, "customer keys must stay usable")
			assert.True(t, denied)
		})
	}
}

// runBalanceWithKeys runs WithBalanceCheck at a zero balance for a key-only
// caller and reports the subscription-only reason the proxy would see.
func runBalanceWithKeys(t *testing.T, feeRate float64, keys []*auth.ExternalAPIKey) (*httptest.ResponseRecorder, billing.SubscriptionOnlyReason, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	var reason billing.SubscriptionOnlyReason
	reached := false
	engine.GET("/v1/messages", func(c *gin.Context) {
		withInstallation(c, "org_keys")
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), credentials.ExternalAPIKeysContextKey{}, keys))
		middleware.WithBalanceCheck(billing.NewService(&stubBillingRepo{balance: 0}).WithByokFeeRate(feeRate), 0, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		reason, _ = billing.SubscriptionOnlyReasonFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
	return w, reason, reached
}

func TestWithBalanceCheck_AdmitsKeyOnlyCallerAsUnfunded(t *testing.T) {
	w, reason, reached := runBalanceWithKeys(t, 0, []*auth.ExternalAPIKey{{ID: "k", Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-byok")}})
	assert.True(t, reached, "a usable provider key can serve the turn, so admission must not 402 it")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, billing.SubscriptionOnlyCreditsDepleted, reason, "the proxy must see the turn as unfunded so only the customer's key serves it")
}

func TestWithBalanceCheck_UnusableKeyStill402s(t *testing.T) {
	w, _, reached := runBalanceWithKeys(t, 0, []*auth.ExternalAPIKey{{ID: "k", Provider: providers.ProviderAnthropic, CredentialError: errors.New("decrypt failed")}})
	assert.False(t, reached)
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}

func TestWithBalanceCheck_KeyOnlyCallerOwingAByokFee402s(t *testing.T) {
	// A depleted organization cannot pay a BYOK fee, so a key-only caller has
	// nothing that can fund the turn and is refused at admission.
	w, _, reached := runBalanceWithKeys(t, 0.05, []*auth.ExternalAPIKey{{ID: "k", Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-byok")}})
	assert.False(t, reached)
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
}
