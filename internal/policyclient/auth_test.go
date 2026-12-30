package policyclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"cloud.google.com/go/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router/policy"
)

type staticTokenProvider struct{}

func (staticTokenProvider) Token(context.Context) (*auth.Token, error) {
	return &auth.Token{Value: "test-id-token", Type: "Bearer"}, nil
}

func TestGoogleIDTokenMetadataExpiry(t *testing.T) {
	// The metadata SDK caches environment detection process-wide.
	if os.Getenv("POLICYCLIENT_METADATA_TEST") == "" {
		executable, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestGoogleIDTokenMetadataExpiry$")
		cmd.Env = []string{"POLICYCLIENT_METADATA_TEST=1", "HOME=" + t.TempDir()}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	const audience = "https://classifier.example"
	expires := time.Now().Add(20 * time.Minute).Unix()
	payload := fmt.Sprintf(`{"aud":%q,"exp":%d}`, audience, expires)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/computeMetadata/v1/instance/service-accounts/default/identity", r.URL.Path)
		assert.Equal(t, audience, r.URL.Query().Get("audience"))
		w.Header().Set("Metadata-Flavor", "Google")
		_, _ = fmt.Fprintf(w, "e30.%s.synthetic", base64.RawURLEncoding.EncodeToString([]byte(payload)))
	}))
	defer server.Close()
	t.Setenv("GCE_METADATA_HOST", server.Listener.Addr().String())

	creds, err := newGoogleIDTokenCredentials(audience)
	require.NoError(t, err)
	token, err := creds.Token(t.Context())
	require.NoError(t, err)
	require.Equal(t, expires, token.Expiry.Unix())
}

func TestGoogleIDTokenClientAuthenticatesEveryEndpoint(t *testing.T) {
	paths := make([]string, 0, 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "Bearer test-id-token", request.Header.Get("Authorization"))
		paths = append(paths, request.URL.Path)
		switch request.URL.Path {
		case "/capabilities":
			_ = json.NewEncoder(w).Encode(policy.Capabilities{SchemaVersion: policy.SchemaVersionV1})
		case "/route":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version":     policy.SchemaVersionV1,
				"selected_roster_id": "model-a",
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer server.Close()

	httpClient, err := newGoogleIDTokenHTTPClient(
		&auth.Credentials{TokenProvider: staticTokenProvider{}},
		time.Second,
	)
	require.NoError(t, err)
	client := New(server.URL, httpClient, time.Second)

	require.NoError(t, client.CheckHealth(context.Background()))
	_, err = client.Capabilities(context.Background())
	require.NoError(t, err)
	_, err = client.Decide(context.Background(), policy.Query{
		Candidates: []policy.Candidate{{RosterID: "model-a"}},
	})
	require.NoError(t, err)
	require.NoError(t, client.ReportOutcome(context.Background(), map[string]any{"route_id": "route-1"}))
	require.NoError(t, client.ReportFeedback(context.Background(), map[string]any{"route_id": "route-1"}))

	assert.Equal(t, []string{"/readyz", "/capabilities", "/route", "/outcome", "/feedback"}, paths)
}

func TestNewGoogleIDTokenRejectsEmptySidecarURL(t *testing.T) {
	client, err := NewGoogleIDToken(" ", time.Second)

	require.Error(t, err)
	assert.Nil(t, client)
	assert.Contains(t, err.Error(), "sidecar URL is empty")
}

func TestGoogleIDTokenURLsUseOriginAsAudience(t *testing.T) {
	baseURL, audience, err := googleIDTokenURLs(" https://service.run.app/policy/ ")

	require.NoError(t, err)
	assert.Equal(t, "https://service.run.app/policy", baseURL)
	assert.Equal(t, "https://service.run.app", audience)
}

func TestGoogleIDTokenURLsStripRevisionTagFromAudience(t *testing.T) {
	baseURL, audience, err := googleIDTokenURLs(
		"https://rp-de037e12e3ae---router-hmm-sidecar-3kzfceqzxa-uc.a.run.app/",
	)

	require.NoError(t, err)
	assert.Equal(t, "https://rp-de037e12e3ae---router-hmm-sidecar-3kzfceqzxa-uc.a.run.app", baseURL)
	assert.Equal(t, "https://router-hmm-sidecar-3kzfceqzxa-uc.a.run.app", audience)
}

func TestGoogleIDTokenURLsKeepHostWithoutTag(t *testing.T) {
	for _, host := range []string{
		"router-hmm-sidecar-3kzfceqzxa-uc.a.run.app",
		"---router-hmm-sidecar.a.run.app",
		"localhost:8080",
	} {
		_, audience, err := googleIDTokenURLs("https://" + host + "/readyz")

		require.NoError(t, err)
		assert.Equal(t, "https://"+host, audience)
	}
}

func TestGoogleIDTokenClientDoesNotFollowRedirects(t *testing.T) {
	redirected := false
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirected = true
	}))
	defer destination.Close()

	source := httptest.NewServer(http.RedirectHandler(destination.URL, http.StatusTemporaryRedirect))
	defer source.Close()

	httpClient, err := newGoogleIDTokenHTTPClient(
		&auth.Credentials{TokenProvider: staticTokenProvider{}},
		time.Second,
	)
	require.NoError(t, err)

	request, buildErr := http.NewRequestWithContext(t.Context(), http.MethodGet, source.URL, nil)
	require.NoError(t, buildErr)
	response, err := httpClient.Do(request)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	assert.Equal(t, http.StatusTemporaryRedirect, response.StatusCode)
	assert.False(t, redirected)
}

func TestParseWorkloadIdentityFederationSplitsTargetFromFederatedSource(t *testing.T) {
	credentialsJSON := []byte(`{
		"type": "external_account",
		"audience": "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/github",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url": "https://sts.googleapis.com/v1/token",
		"service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/ci-sa-01@workweave-root.iam.gserviceaccount.com:generateAccessToken",
		"credential_source": {"file": "/tmp/oidc-token"}
	}`)

	federated, err := parseWorkloadIdentityFederation(credentialsJSON)

	require.NoError(t, err)
	require.NotNil(t, federated)
	assert.Equal(t, "ci-sa-01@workweave-root.iam.gserviceaccount.com", federated.targetServiceAccount)
	var source map[string]any
	require.NoError(t, json.Unmarshal(federated.sourceCredentialsJSON, &source))
	assert.NotContains(t, source, "service_account_impersonation_url")
	assert.Equal(t, "external_account", source["type"])
	assert.Equal(t, "https://sts.googleapis.com/v1/token", source["token_url"])
	assert.Equal(t, map[string]any{"file": "/tmp/oidc-token"}, source["credential_source"])
}

func TestParseWorkloadIdentityFederationIgnoresOtherCredentialTypes(t *testing.T) {
	for name, credentialsJSON := range map[string][]byte{
		"metadata server":                 nil,
		"service account key":             []byte(`{"type":"service_account","client_email":"sa@example.iam.gserviceaccount.com"}`),
		"authorized user":                 []byte(`{"type":"authorized_user","client_id":"id"}`),
		"external account without target": []byte(`{"type":"external_account","token_url":"https://sts.googleapis.com/v1/token"}`),
		"impersonated service account":    []byte(`{"type":"impersonated_service_account","service_account_impersonation_url":"https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/sa@x.iam.gserviceaccount.com:generateAccessToken"}`),
	} {
		t.Run(name, func(t *testing.T) {
			federated, err := parseWorkloadIdentityFederation(credentialsJSON)

			require.NoError(t, err)
			assert.Nil(t, federated)
		})
	}
}

func TestParseWorkloadIdentityFederationRejectsUnparseableTarget(t *testing.T) {
	federated, err := parseWorkloadIdentityFederation([]byte(`{"type":"external_account","service_account_impersonation_url":""}`))

	require.Error(t, err)
	assert.Nil(t, federated)
	assert.Contains(t, err.Error(), "does not name a service account")
}

func TestNewGoogleIDTokenCredentialsBuildsImpersonatedProviderFromFederationFile(t *testing.T) {
	dir := t.TempDir()
	subjectTokenPath := filepath.Join(dir, "oidc-token")
	require.NoError(t, os.WriteFile(subjectTokenPath, []byte("subject-token"), 0o600))
	credentialsPath := filepath.Join(dir, "wif.json")
	require.NoError(t, os.WriteFile(credentialsPath, []byte(`{
		"type": "external_account",
		"audience": "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/github",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url": "https://sts.googleapis.com/v1/token",
		"service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/ci-sa-01@workweave-root.iam.gserviceaccount.com:generateAccessToken",
		"credential_source": {"file": "`+subjectTokenPath+`"}
	}`), 0o600))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", credentialsPath)

	idTokenCredentials, err := newGoogleIDTokenCredentials("https://rp-abc---sidecar-uc.a.run.app")

	require.NoError(t, err)
	require.NotNil(t, idTokenCredentials)
	assert.Empty(t, idTokenCredentials.JSON(), "impersonated ID-token credentials must not re-load the federation file")
}

func TestFederatedSourceCredentialsAcceptsOnlyExternalAccount(t *testing.T) {
	externalAccount := []byte(`{
		"type": "external_account",
		"audience": "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/ci",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url": "https://sts.googleapis.com/v1/token",
		"credential_source": {"file": "/tmp/oidc-token"}
	}`)
	sourceCredentials, err := federatedSourceCredentials(externalAccount)
	require.NoError(t, err)
	require.NotNil(t, sourceCredentials)

	for name, credentialsJSON := range map[string][]byte{
		"service account key":              []byte(`{"type":"service_account","client_email":"sa@example.iam.gserviceaccount.com","private_key":"x"}`),
		"authorized user":                  []byte(`{"type":"authorized_user","client_id":"id","client_secret":"secret","refresh_token":"token"}`),
		"impersonated service account":     []byte(`{"type":"impersonated_service_account","service_account_impersonation_url":"https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/sa@example.iam.gserviceaccount.com:generateAccessToken","source_credentials":{"type":"authorized_user"}}`),
		"external account authorized user": []byte(`{"type":"external_account_authorized_user","token_url":"https://sts.googleapis.com/v1/oauthtoken"}`),
		"gdch service account":             []byte(`{"type":"gdch_service_account","project":"p"}`),
		"client credentials without type":  []byte(`{"installed":{"client_id":"id","client_secret":"secret"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			sourceCredentials, err := federatedSourceCredentials(credentialsJSON)

			require.Error(t, err)
			assert.Nil(t, sourceCredentials)
			assert.Contains(t, err.Error(), `expected type "external_account"`)
		})
	}
}
