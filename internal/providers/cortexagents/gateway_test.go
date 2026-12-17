package cortexagents

import (
	"strings"
	"testing"
)

func WithLoopbackStub(host string) Option {
	return func(c *Client) {
		switch strings.ToLower(host) {
		case "127.0.0.1", "localhost":
			WithHostSuffix(host)(c)
			c.testLoopbackHost = c.hostSuffix
		default:
			panic("expected a loopback stub")
		}
	}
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
