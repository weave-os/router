package proxy_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureUserRepo is the minimal auth.UserRepository for these tests; only
// the Upsert methods are exercised.
type captureUserRepo struct {
	emailUpserts        []auth.UpsertUserParams
	accountUpserts      []auth.UpsertUserByAccountUUIDParams
	subjectUpserts      []auth.UpsertUserByCredentialSubjectParams
	unidentifiedUpserts []auth.UpsertUserByUnidentifiedKeyParams
}

type assignedRoutingPolicyRepo struct{ assignmentReads int }

func (*assignedRoutingPolicyRepo) GetPolicy(context.Context, string) (auth.RoutingPolicy, error) {
	return auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1}, nil
}

func (r *assignedRoutingPolicyRepo) HasAssignment(context.Context, string, string, int64) (bool, error) {
	r.assignmentReads++
	return true, nil
}

func (r *captureUserRepo) UpsertByEmail(ctx context.Context, p auth.UpsertUserParams) (*auth.User, error) {
	r.emailUpserts = append(r.emailUpserts, p)
	return &auth.User{ID: "user-from-email"}, nil
}
func (r *captureUserRepo) UpsertByAccountUUID(ctx context.Context, p auth.UpsertUserByAccountUUIDParams) (*auth.User, error) {
	r.accountUpserts = append(r.accountUpserts, p)
	return &auth.User{ID: "user-from-account"}, nil
}
func (r *captureUserRepo) UpsertByCredentialSubject(ctx context.Context, p auth.UpsertUserByCredentialSubjectParams) (*auth.User, error) {
	r.subjectUpserts = append(r.subjectUpserts, p)
	return &auth.User{ID: "user-from-key-owner"}, nil
}

func (r *captureUserRepo) UpsertByUnidentifiedKey(ctx context.Context, p auth.UpsertUserByUnidentifiedKeyParams) (*auth.User, error) {
	r.unidentifiedUpserts = append(r.unidentifiedUpserts, p)
	return &auth.User{ID: "user-from-unidentified-key"}, nil
}
func (r *captureUserRepo) Get(ctx context.Context, id string) (*auth.User, error) {
	return nil, errors.New("not used")
}
func (r *captureUserRepo) ListForInstallation(ctx context.Context, _ string) ([]*auth.User, error) {
	return nil, errors.New("not used")
}

// newTestAuthSvc wires a Service with only what ResolveAndStashUser touches.
func newTestAuthSvc(users auth.UserRepository) *auth.Service {
	return auth.NewService(nil, nil, nil, users, nil, auth.NoOpUserCache{}, nil)
}

func TestParseClaudeCodeMetadata_PullsEmail(t *testing.T) {
	raw := `{"device_id":"dev-1","account_uuid":"acct-1","session_id":"sess-1","email":"User@Example.com"}`
	got := requestcontext.ParseClaudeCodeMetadata(raw)

	assert.Equal(t, "dev-1", got.DeviceID)
	assert.Equal(t, "acct-1", got.AccountID)
	assert.Equal(t, "sess-1", got.SessionID)
	// Email preserved verbatim; normalization is the caller's job.
	assert.Equal(t, "User@Example.com", got.Email)
}

func TestParseClaudeCodeMetadata_EmptyAndMalformed(t *testing.T) {
	assert.Equal(t, requestcontext.ClaudeCodeMetadata{}, requestcontext.ParseClaudeCodeMetadata(""))
	assert.Equal(t, requestcontext.ClaudeCodeMetadata{}, requestcontext.ParseClaudeCodeMetadata("not-json"))
}

func TestNormalizeEmail_Valid(t *testing.T) {
	assert.Equal(t, "steven@workweave.ai", requestcontext.NormalizeEmail("  Steven@Workweave.AI  "))
	assert.Equal(t, "a@b.co", requestcontext.NormalizeEmail("a@b.co"))
}

func TestNormalizeEmail_RejectsEmptyAndWhitespace(t *testing.T) {
	assert.Empty(t, requestcontext.NormalizeEmail("   "))
	assert.Empty(t, requestcontext.NormalizeEmail(""))
}

func TestInternalTestIdentitySkipsAssignedUserRouting(t *testing.T) {
	ctx := requestcontext.WithInternalTestIdentity(context.Background(), requestcontext.InternalTestIdentity{SubjectID: "internal-subject", SessionID: "fresh-session"})
	routingPolicies := &assignedRoutingPolicyRepo{}
	authService := auth.NewService(nil, nil, nil, nil, nil, nil, nil).WithRoutingPolicies(routingPolicies, nil)
	assignedContext, err := authService.WithRoutingPolicy(ctx, "installation")
	require.NoError(t, err)
	resolvedContext, err := auth.ResolveRoutingAssignment(assignedContext, authService, &auth.Installation{ID: "installation"}, requestcontext.CallerFrom(assignedContext))
	require.NoError(t, err)
	require.Same(t, assignedContext, resolvedContext)
	require.Zero(t, routingPolicies.assignmentReads)
}

func TestNormalizeEmail_RejectsBadShape(t *testing.T) {
	assert.Empty(t, requestcontext.NormalizeEmail("not-an-email"))
	assert.Empty(t, requestcontext.NormalizeEmail("@example.com"))
	assert.Empty(t, requestcontext.NormalizeEmail("alice@"))
	assert.Empty(t, requestcontext.NormalizeEmail("a@b@c"))
}

func TestNormalizeEmail_RejectsOverLength(t *testing.T) {
	local := strings.Repeat("a", requestcontext.MaxEmailLen-len("@x.co"))
	atCap := local + "@x.co"
	require.Len(t, atCap, requestcontext.MaxEmailLen)
	assert.Equal(t, atCap, requestcontext.NormalizeEmail(atCap))

	overCap := strings.Repeat("a", requestcontext.MaxEmailLen-len("@x.co")+1) + "@x.co"
	require.Greater(t, len(overCap), requestcontext.MaxEmailLen)
	assert.Empty(t, requestcontext.NormalizeEmail(overCap))
}

func TestNormalizeDisplayName_TrimsAndPassesUnicode(t *testing.T) {
	assert.Equal(t, "Alice Liddell", requestcontext.NormalizeDisplayName("  Alice Liddell  "))
	assert.Equal(t, "Renée Fleming", requestcontext.NormalizeDisplayName("Renée Fleming"))
	assert.Empty(t, requestcontext.NormalizeDisplayName(""))
	assert.Empty(t, requestcontext.NormalizeDisplayName("   "))
}

func TestNormalizeDisplayName_DecodesLatin1Bytes(t *testing.T) {
	assert.Equal(t, "Ásta Þórsdóttir", requestcontext.NormalizeDisplayName("\xc1sta \xde\xf3rsd\xf3ttir"))
}

func TestNormalizeDisplayName_StripsControlBytes(t *testing.T) {
	// CR/LF + control bytes must be dropped so the value can't break log
	// lines or smuggle extra HTTP headers. Surrounding visible chars stay.
	out := requestcontext.NormalizeDisplayName("Alice\r\nMallory")
	assert.NotContains(t, out, "\r")
	assert.NotContains(t, out, "\n")
	assert.Equal(t, "AliceMallory", out)
	assert.Equal(t, "Alice", requestcontext.NormalizeDisplayName("Alice\x00\x07"))
	assert.Equal(t, "AliceBob", requestcontext.NormalizeDisplayName("Alice\u0085\u009bBob\x7f"))
}

func TestNormalizeDisplayName_RejectsOverLength(t *testing.T) {
	atCap := strings.Repeat("a", requestcontext.MaxDisplayNameLen)
	require.Len(t, atCap, requestcontext.MaxDisplayNameLen)
	assert.Equal(t, atCap, requestcontext.NormalizeDisplayName(atCap))

	overCap := strings.Repeat("a", requestcontext.MaxDisplayNameLen+1)
	require.Greater(t, len(overCap), requestcontext.MaxDisplayNameLen)
	assert.Empty(t, requestcontext.NormalizeDisplayName(overCap))
}

func TestNormalizeClientIdentifier_PassesThroughShortValues(t *testing.T) {
	assert.Equal(t, "dev-abc123", requestcontext.NormalizeClientIdentifier("dev-abc123"))
	assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000",
		requestcontext.NormalizeClientIdentifier("550e8400-e29b-41d4-a716-446655440000"))
	assert.Empty(t, requestcontext.NormalizeClientIdentifier(""))
}

func TestNormalizeClientIdentifier_RejectsOverLength(t *testing.T) {
	atCap := strings.Repeat("a", requestcontext.MaxClientIdentifierLen)
	require.Len(t, atCap, requestcontext.MaxClientIdentifierLen)
	assert.Equal(t, atCap, requestcontext.NormalizeClientIdentifier(atCap))

	overCap := strings.Repeat("a", requestcontext.MaxClientIdentifierLen+1)
	require.Greater(t, len(overCap), requestcontext.MaxClientIdentifierLen)
	assert.Empty(t, requestcontext.NormalizeClientIdentifier(overCap))
}

func TestResolveUserFromContext_AccountUUIDOnlyReachesUpsert(t *testing.T) {
	// Regression: an earlier guard returned early on id.Email == "", making
	// the account_uuid-only upsert path (Claude CLI v2.1.x) unreachable.
	repo := &captureUserRepo{}
	svc := newTestAuthSvc(repo)
	inst := &auth.Installation{ID: "inst-1"}

	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{
		AccountID: "2c2aace8-82e9-4cb1-8d1f-2f822da43177",
	})
	ctx = auth.ResolveUserFromContext(ctx, svc, inst, nil, requestcontext.CallerFrom(ctx))

	assert.Empty(t, repo.emailUpserts, "no email signal: must not hit the email-keyed upsert")
	require.Len(t, repo.accountUpserts, 1, "account_uuid alone must still reach UpsertByAccountUUID")
	assert.Equal(t, "2c2aace8-82e9-4cb1-8d1f-2f822da43177", repo.accountUpserts[0].ClaudeAccountUUID)
	assert.Equal(t, "user-from-account", auth.UserIDFrom(ctx))
}

func TestResolveUserFromContext_EmailOnlyReachesEmailUpsert(t *testing.T) {
	repo := &captureUserRepo{}
	svc := newTestAuthSvc(repo)
	inst := &auth.Installation{ID: "inst-1"}

	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{
		Email: "alice@example.com",
	})
	ctx = auth.ResolveUserFromContext(ctx, svc, inst, nil, requestcontext.CallerFrom(ctx))

	require.Len(t, repo.emailUpserts, 1)
	assert.Empty(t, repo.accountUpserts)
	assert.Equal(t, "alice@example.com", repo.emailUpserts[0].Email)
	assert.Equal(t, "user-from-email", auth.UserIDFrom(ctx))
}

func TestNormalizeClientApp(t *testing.T) {
	cases := []struct {
		name      string
		xApp      string
		userAgent string
		want      string
	}{
		{"explicit header wins", "codex", "claude-cli/2.0.1", requestcontext.ClientAppCodex},
		{"explicit header lowercased", "Claude-Code", "", requestcontext.ClientAppClaudeCode},
		{"cli alias canonicalizes to claude-code", "cli", "", requestcontext.ClientAppClaudeCode},
		{"cli-bg alias canonicalizes to claude-code", "cli-bg", "", requestcontext.ClientAppClaudeCode},
		{"explicit header trimmed", "  cursor  ", "", requestcontext.ClientAppCursor},
		{"oversized header falls through to UA", strings.Repeat("a", requestcontext.MaxClientAppLen+1), "claude-cli/2.0.1", requestcontext.ClientAppClaudeCode},
		{"UA claude-cli", "", "claude-cli/2.0.1 (cli, win32)", requestcontext.ClientAppClaudeCode},
		{"UA codex_cli_rs", "", "codex_cli_rs/0.39.0 (darwin)", requestcontext.ClientAppCodex},
		{"UA cursor", "", "Cursor/0.42.1 (darwin x64)", requestcontext.ClientAppCursor},
		{"omp anthropic transport stamps x-app cli", "cli", "omp/19.4.10", requestcontext.ClientAppOmp},
		{"omp background requests stamp x-app cli-bg", "cli-bg", "omp/19.4.10", requestcontext.ClientAppOmp},
		{"omp extension sends its own x-app", "omp", "Bun/1.3.0", requestcontext.ClientAppOmp},
		{"UA omp without x-app", "", "omp/19.4.10", requestcontext.ClientAppOmp},
		{"cli alias with a non-omp UA stays claude-code", "cli", "claude-cli/2.0.1 (external, cli)", requestcontext.ClientAppClaudeCode},
		{"UA gemini-cli", "", "gemini-cli/1.0.0 (linux)", requestcontext.ClientAppGeminiCLI},
		{"UA unknown returns empty", "", "curl/8.4.0", ""},
		{"both empty returns empty", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := requestcontext.NormalizeClientApp(tc.xApp, tc.userAgent)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestClientIdentityFromHeaders_EvalPrefixKeepsHarness(t *testing.T) {
	t.Run("eval prefix resolves to the imitated harness", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-App", "Weave-Eval-Codex")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, requestcontext.ClientAppCodex, got.ClientApp)
		assert.True(t, got.Eval)
		assert.Equal(t, "weave-eval-codex", got.TelemetryClientApp())
	})
	t.Run("eval prefix on claude-code alias", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-App", "weave-eval-cli")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, requestcontext.ClientAppClaudeCode, got.ClientApp)
		assert.True(t, got.Eval)
		assert.Equal(t, "weave-eval-claude-code", got.TelemetryClientApp())
	})
	t.Run("production client is untagged", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-App", "codex")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, requestcontext.ClientAppCodex, got.ClientApp)
		assert.False(t, got.Eval)
		assert.Equal(t, requestcontext.ClientAppCodex, got.TelemetryClientApp())
	})
	t.Run("oversized eval header falls through to UA", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-App", "weave-eval-"+strings.Repeat("a", requestcontext.MaxClientAppLen))
		h.Set("User-Agent", "codex_cli_rs/0.39.0 (darwin)")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, requestcontext.ClientAppCodex, got.ClientApp)
		assert.False(t, got.Eval)
	})
	t.Run("bare prefix carries no harness", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-App", "weave-eval-")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Empty(t, got.ClientApp)
		assert.True(t, got.Eval)
		assert.Empty(t, got.TelemetryClientApp())
	})
}

func TestResolveUserFromContext_BothMissingIsNoOp(t *testing.T) {
	repo := &captureUserRepo{}
	svc := newTestAuthSvc(repo)
	inst := &auth.Installation{ID: "inst-1"}

	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{})
	ctx = auth.ResolveUserFromContext(ctx, svc, inst, nil, requestcontext.CallerFrom(ctx))

	assert.Empty(t, repo.emailUpserts)
	assert.Empty(t, repo.accountUpserts)
	assert.Empty(t, auth.UserIDFrom(ctx))
}

func TestClientIdentityFromHeaders_SessionIDSources(t *testing.T) {
	claude := "4dbee464-ebf7-437f-9f20-db5a6f7fe3b4"
	codex := "01a03b54-9459-7373-a349-88a59b825211"
	opencode := "ses_f1fb9de93ffeDvaA1651V3ntUj"

	t.Run("claude code header", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-Claude-Code-Session-Id", claude)
		assert.Equal(t, claude, requestcontext.ClientIdentityFromHeaders(h).SessionID)
	})
	t.Run("codex Session-Id", func(t *testing.T) {
		h := http.Header{}
		h.Set("Session-Id", codex)
		h.Set("Thread-Id", codex)
		h.Set("X-App", "codex")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, codex, got.SessionID)
		assert.Equal(t, requestcontext.ClientAppCodex, got.ClientApp)
	})
	t.Run("codex Thread-Id fallback", func(t *testing.T) {
		h := http.Header{}
		h.Set("Thread-Id", codex)
		assert.Equal(t, codex, requestcontext.ClientIdentityFromHeaders(h).SessionID)
	})
	t.Run("opencode X-OpenCode-Session", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-OpenCode-Session", opencode)
		h.Set("X-App", "opencode")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, opencode, got.SessionID)
		assert.Equal(t, requestcontext.ClientAppOpencode, got.ClientApp)
	})
	t.Run("opencode subagent reports parent session", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-OpenCode-Session", "ses_child")
		h.Set("X-Parent-Session-Id", opencode)
		h.Set("X-App", "opencode")
		got := requestcontext.ClientIdentityFromHeaders(h)
		assert.Equal(t, opencode, got.SessionID)
		assert.True(t, got.OpenCodeSubagent)
	})
	t.Run("opencode parent session is not a subagent", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-OpenCode-Session", opencode)
		h.Set("X-App", "opencode")
		assert.False(t, requestcontext.ClientIdentityFromHeaders(h).OpenCodeSubagent)
		h.Del("X-OpenCode-Session")
		h.Set("X-Parent-Session-Id", opencode)
		assert.False(t, requestcontext.ClientIdentityFromHeaders(h).OpenCodeSubagent, "a parent id without a child session is not a subagent")
	})
	t.Run("opencode subagent headers ignored for other clients", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-OpenCode-Session", "ses_child")
		h.Set("X-Parent-Session-Id", opencode)
		h.Set("X-App", "codex")
		assert.False(t, requestcontext.ClientIdentityFromHeaders(h).OpenCodeSubagent)
	})
	t.Run("opencode detected from User-Agent", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-OpenCode-Session", opencode)
		h.Set("User-Agent", "opencode/latest/2.0.18/cli")
		assert.Equal(t, opencode, requestcontext.ClientIdentityFromHeaders(h).SessionID)
	})
	t.Run("X-OpenCode-Session ignored for other clients", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-OpenCode-Session", opencode)
		h.Set("X-App", "codex")
		assert.Empty(t, requestcontext.ClientIdentityFromHeaders(h).SessionID)
	})
	t.Run("claude header wins over Session-Id", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-Claude-Code-Session-Id", claude)
		h.Set("Session-Id", codex)
		assert.Equal(t, claude, requestcontext.ClientIdentityFromHeaders(h).SessionID)
	})
	t.Run("no session headers", func(t *testing.T) {
		assert.Empty(t, requestcontext.ClientIdentityFromHeaders(http.Header{}).SessionID)
	})
}

func TestResolveUserFromContext_NoClientIdentityAttributesToPersonalKeyOwner(t *testing.T) {
	repo := &captureUserRepo{}
	svc := newTestAuthSvc(repo)
	inst := &auth.Installation{ID: "inst-1"}
	key := &auth.APIKey{ID: "key-1", InstallationID: "inst-1", CredentialSubjectID: "61f77e74-0000-4000-8000-000000000001"}

	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{DisplayName: "Alice Liddell"})
	ctx = auth.ResolveUserFromContext(ctx, svc, inst, key, requestcontext.CallerFrom(ctx))

	assert.Empty(t, repo.emailUpserts)
	assert.Empty(t, repo.accountUpserts)
	require.Len(t, repo.subjectUpserts, 1)
	assert.Equal(t, "inst-1", repo.subjectUpserts[0].InstallationID)
	assert.Equal(t, "61f77e74-0000-4000-8000-000000000001", repo.subjectUpserts[0].CredentialSubjectID)
	require.NotNil(t, repo.subjectUpserts[0].DisplayName)
	assert.Equal(t, "Alice Liddell", *repo.subjectUpserts[0].DisplayName)
	assert.Equal(t, "user-from-key-owner", auth.UserIDFrom(ctx))
}

func TestResolveUserFromContext_NoClientIdentityOnSharedKeyAttributesToPerKeyUser(t *testing.T) {
	repo := &captureUserRepo{}
	svc := newTestAuthSvc(repo)
	inst := &auth.Installation{ID: "inst-1"}
	key := &auth.APIKey{ID: "61f77e74-0000-4000-8000-0000000000aa", InstallationID: "inst-1"}

	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{})
	ctx = auth.ResolveUserFromContext(ctx, svc, inst, key, requestcontext.CallerFrom(ctx))

	assert.Empty(t, repo.subjectUpserts)
	require.Len(t, repo.unidentifiedUpserts, 1)
	assert.Equal(t, "inst-1", repo.unidentifiedUpserts[0].InstallationID)
	assert.Equal(t, "61f77e74-0000-4000-8000-0000000000aa", repo.unidentifiedUpserts[0].SharedKeyID)
	assert.Equal(t, "user-from-unidentified-key", auth.UserIDFrom(ctx))
}

func TestResolveUserFromContext_ClientIdentityBeatsPersonalKeyOwner(t *testing.T) {
	repo := &captureUserRepo{}
	svc := newTestAuthSvc(repo)
	inst := &auth.Installation{ID: "inst-1"}
	key := &auth.APIKey{ID: "key-1", InstallationID: "inst-1", CredentialSubjectID: "61f77e74-0000-4000-8000-000000000001"}

	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{Email: "alice@example.com"})
	ctx = auth.ResolveUserFromContext(ctx, svc, inst, key, requestcontext.CallerFrom(ctx))

	require.Len(t, repo.emailUpserts, 1)
	assert.Empty(t, repo.subjectUpserts)
	assert.Equal(t, "user-from-email", auth.UserIDFrom(ctx))
}
