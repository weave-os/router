package policyclient

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/auth/credentials"
	"cloud.google.com/go/auth/credentials/idtoken"
	"cloud.google.com/go/auth/credentials/impersonate"
	"cloud.google.com/go/auth/httptransport"
)

const (
	cloudPlatformScope        = "https://www.googleapis.com/auth/cloud-platform"
	externalAccountCredsType  = "external_account"
	impersonationURLJSONField = "service_account_impersonation_url"
	cloudRunTagSeparator      = "---"
)

func NewGoogleIDToken(baseURL string, timeout time.Duration, opts ...Option) (*Client, error) {
	normalizedBaseURL, audience, err := googleIDTokenURLs(baseURL)
	if err != nil {
		return nil, fmt.Errorf("build Google ID-token policy client: %w", err)
	}
	return newGoogleIDTokenClient(normalizedBaseURL, audience, timeout, opts...)
}

func NewGoogleIDTokenForAudience(baseURL, audience string, timeout time.Duration, opts ...Option) (*Client, error) {
	normalizedBaseURL, _, err := googleIDTokenURLs(baseURL)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(audience)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return nil, fmt.Errorf("classifier audience must be an HTTPS service origin")
	}
	return newGoogleIDTokenClient(normalizedBaseURL, audience, timeout, opts...)
}

func newGoogleIDTokenClient(normalizedBaseURL, audience string, timeout time.Duration, opts ...Option) (*Client, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	idTokenCredentials, err := newGoogleIDTokenCredentials(audience)
	if err != nil {
		return nil, fmt.Errorf("build Google ID-token credentials for %q: %w", audience, err)
	}
	httpClient, err := newGoogleIDTokenHTTPClient(idTokenCredentials, timeout)
	if err != nil {
		return nil, fmt.Errorf("build Google ID-token HTTP client for %q: %w", audience, err)
	}
	return New(normalizedBaseURL, httpClient, timeout, opts...), nil
}

func newGoogleIDTokenCredentials(audience string) (*auth.Credentials, error) {
	detected, err := credentials.DetectDefault(&credentials.DetectOptions{Scopes: []string{cloudPlatformScope}})
	if err != nil {
		return nil, err
	}
	federated, err := parseWorkloadIdentityFederation(detected.JSON())
	if err != nil {
		return nil, err
	}
	if federated == nil {
		return idtoken.NewCredentials(&idtoken.Options{Audience: audience})
	}
	sourceCredentials, err := federatedSourceCredentials(federated.sourceCredentialsJSON)
	if err != nil {
		return nil, fmt.Errorf("build federated source credentials: %w", err)
	}
	return impersonate.NewIDTokenCredentials(&impersonate.IDTokenOptions{
		Audience:        audience,
		TargetPrincipal: federated.targetServiceAccount,
		IncludeEmail:    true,
		Credentials:     sourceCredentials,
	})
}

func federatedSourceCredentials(sourceCredentialsJSON []byte) (*auth.Credentials, error) {
	return credentials.NewCredentialsFromJSON(credentials.ExternalAccount, sourceCredentialsJSON, &credentials.DetectOptions{
		Scopes: []string{cloudPlatformScope},
	})
}

type workloadIdentityFederation struct {
	targetServiceAccount  string
	sourceCredentialsJSON []byte
}

func parseWorkloadIdentityFederation(credentialsJSON []byte) (*workloadIdentityFederation, error) {
	if len(credentialsJSON) == 0 {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(credentialsJSON, &fields); err != nil {
		return nil, fmt.Errorf("parse application default credentials: %w", err)
	}
	var credentialsType string
	if raw, ok := fields["type"]; ok {
		if err := json.Unmarshal(raw, &credentialsType); err != nil {
			return nil, fmt.Errorf("parse application default credentials type: %w", err)
		}
	}
	rawImpersonationURL, hasImpersonation := fields[impersonationURLJSONField]
	if credentialsType != externalAccountCredsType || !hasImpersonation {
		return nil, nil
	}
	var impersonationURL string
	if err := json.Unmarshal(rawImpersonationURL, &impersonationURL); err != nil {
		return nil, fmt.Errorf("parse %s: %w", impersonationURLJSONField, err)
	}
	targetServiceAccount, _, _ := strings.Cut(path.Base(impersonationURL), ":")
	if targetServiceAccount == "" || targetServiceAccount == "." || targetServiceAccount == "/" {
		return nil, fmt.Errorf("%s %q does not name a service account", impersonationURLJSONField, impersonationURL)
	}
	delete(fields, impersonationURLJSONField)
	sourceCredentialsJSON, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("rebuild federated source credentials: %w", err)
	}
	return &workloadIdentityFederation{
		targetServiceAccount:  targetServiceAccount,
		sourceCredentialsJSON: sourceCredentialsJSON,
	}, nil
}

func googleIDTokenURLs(baseURL string) (string, string, error) {
	normalized := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if normalized == "" {
		return "", "", fmt.Errorf("sidecar URL is empty")
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return "", "", fmt.Errorf("parse sidecar URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", "", fmt.Errorf("sidecar URL must be an absolute HTTP(S) URL")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", fmt.Errorf("sidecar URL must not contain a query or fragment")
	}
	audience := (&url.URL{Scheme: parsed.Scheme, Host: cloudRunServiceHost(parsed.Host)}).String()
	return normalized, audience, nil
}

func cloudRunServiceHost(host string) string {
	firstLabel, _, _ := strings.Cut(host, ".")
	tag, _, tagged := strings.Cut(firstLabel, cloudRunTagSeparator)
	if !tagged || tag == "" {
		return host
	}
	return strings.TrimPrefix(host, tag+cloudRunTagSeparator)
}

type bearerTransport struct {
	base  http.RoundTripper
	token string
}

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(req)
}

func NewBearer(baseURL, token string, client *http.Client, timeout time.Duration, opts ...Option) *Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	authenticated := http.Client{Timeout: timeout}
	if client != nil {
		authenticated = *client
	}
	base := authenticated.Transport
	if base == nil {
		base = sharedTransport()
	}
	authenticated.Transport = bearerTransport{base: base, token: token}
	authenticated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return New(baseURL, &authenticated, timeout, opts...)
}

func newGoogleIDTokenHTTPClient(idTokenCredentials *auth.Credentials, timeout time.Duration) (*http.Client, error) {
	client := &http.Client{
		Timeout:   timeout,
		Transport: sharedTransport(),
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if err := httptransport.AddAuthorizationMiddleware(client, idTokenCredentials); err != nil {
		return nil, err
	}
	return client, nil
}
