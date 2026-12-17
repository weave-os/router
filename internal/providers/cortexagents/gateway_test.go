package cortexagents

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type stubTransport struct {
	addr string
	base http.RoundTripper
}

func (s stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	local := req.Clone(req.Context())
	local.URL.Scheme = "http"
	local.URL.Host = s.addr
	return s.base.RoundTrip(local)
}

func NewStubClient(srv *httptest.Server, opts ...Option) *Client {
	c := NewClient("", opts...)
	c.http.Transport = stubTransport{addr: srv.Listener.Addr().String(), base: c.http.Transport}
	return c
}

func TestAgentGatewayAllowlist(t *testing.T) {
	client := NewClient("")
	const account = "acct.snowflakecomputing.com"
	for _, base := range []string{
		"https://" + account,
		"https://" + account + "/api/v2/cortex",
		"https://" + account + ":443/api/v2/cortex/v1",
		"https://" + account + "/api/v2/aigateways/search",
	} {
		if err := client.checkHost(base); err != nil {
			t.Errorf("expected to accept %s: %v", base, err)
		}
	}
	for _, base := range []string{
		"http://" + account,
		"https://" + account + ":8443",
		"https://" + account + "/other",
		"https://" + account + "/api/v2/cortex?format=json",
	} {
		if err := client.checkHost(base); err == nil {
			t.Errorf("expected to reject %s", base)
		}
	}
}

func TestAgentHostOverrideRequiresHTTPS(t *testing.T) {
	client := NewClient("", WithHostSuffix("localhost"))
	if err := client.checkHost("http://localhost:8080"); err == nil {
		t.Fatal("a suffix override must not enable HTTP")
	}
}
