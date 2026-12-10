package httputil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"weave-os/router/internal/providers"
)

var ErrRestrictedDestination = errors.New("upstream destination is not publicly routable")

const modelDiscoveryPrivateOriginsEnv = "ROUTER_MODEL_DISCOVERY_PRIVATE_ORIGINS"

type modelDiscoveryResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

type modelDiscoveryPolicy struct {
	privateOrigins map[string]struct{}
	resolver       modelDiscoveryResolver
	dialContext    func(context.Context, string, string) (net.Conn, error)
}

type modelDiscoveryPrivateOriginKey struct{}

type ModelDiscoveryOption func(*modelDiscoveryPolicy)

func WithModelDiscoveryResolver(resolver modelDiscoveryResolver) ModelDiscoveryOption {
	return func(policy *modelDiscoveryPolicy) { policy.resolver = resolver }
}

func WithModelDiscoveryDialer(dialContext func(context.Context, string, string) (net.Conn, error)) ModelDiscoveryOption {
	return func(policy *modelDiscoveryPolicy) { policy.dialContext = dialContext }
}

func NewDefaultModelDiscoveryClient() *http.Client {
	client, err := NewModelDiscoveryClient("")
	if err != nil {
		panic(err)
	}
	return client
}

func NewModelDiscoveryClient(privateOrigins string, opts ...ModelDiscoveryOption) (*http.Client, error) {
	allowedOrigins, err := parseModelDiscoveryPrivateOrigins(privateOrigins)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	policy := &modelDiscoveryPolicy{
		privateOrigins: allowedOrigins,
		resolver:       net.DefaultResolver,
		dialContext:    dialer.DialContext,
	}
	for _, opt := range opts {
		opt(policy)
	}
	transport := newTransport(10*time.Second, 10*time.Second, DefaultResponseHeaderTimeout, true)
	transport.DialContext = policy.dial
	transport.Proxy = nil
	return NewClient(&modelDiscoveryRoundTripper{transport: transport, privateOrigins: allowedOrigins}), nil
}

type modelDiscoveryRoundTripper struct {
	transport      http.RoundTripper
	privateOrigins map[string]struct{}
}

func (t *modelDiscoveryRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	origin, err := canonicalDiscoveryOrigin(request.URL)
	if err != nil {
		return nil, providers.ErrModelDiscoveryDestination
	}
	_, privateAllowed := t.privateOrigins[origin]
	ctx := context.WithValue(request.Context(), modelDiscoveryPrivateOriginKey{}, privateAllowed)
	return t.transport.RoundTrip(request.Clone(ctx))
}

func (p *modelDiscoveryPolicy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, providers.ErrModelDiscoveryDestination
	}
	addresses, err := p.resolve(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, providers.ErrModelDiscoveryTransport
	}
	privateAllowed, _ := ctx.Value(modelDiscoveryPrivateOriginKey{}).(bool)
	for _, address := range addresses {
		if !privateAllowed && !isPublicAddr(address) {
			return nil, providers.ErrModelDiscoveryDestination
		}
	}
	for _, address := range addresses {
		connection, dialErr := p.dialContext(ctx, network, net.JoinHostPort(address.Unmap().String(), port))
		if dialErr == nil {
			return connection, nil
		}
	}
	return nil, providers.ErrModelDiscoveryTransport
}

func (p *modelDiscoveryPolicy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address}, nil
	}
	return p.resolver.LookupNetIP(ctx, "ip", host)
}

var embeddedTargetTransitionPrefixes = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("0:ffff::/96"),
}

var ipv4SpecialPurposePrefixes = []netip.Prefix{
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("192.88.99.0/24"),
}

var ipv6SpecialPurposePrefixes = []netip.Prefix{
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("5f00::/16"),
	netip.MustParsePrefix("fec0::/10"),
}

var globallyReachableSpecialPurposeOverrides = []netip.Prefix{
	netip.MustParsePrefix("192.0.0.9/32"),
	netip.MustParsePrefix("192.0.0.10/32"),
}

func isPublicAddr(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsValid() || address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() ||
		address.IsLinkLocalMulticast() || address.IsMulticast() || address.IsUnspecified() {
		return false
	}
	if address.Is4() {
		bytes := address.As4()
		if bytes[0] == 0 || (bytes[0] == 100 && bytes[1] >= 64 && bytes[1] <= 127) || bytes[0] >= 240 {
			return false
		}
		if inAnyPrefix(globallyReachableSpecialPurposeOverrides, address) {
			return true
		}
		return !inAnyPrefix(ipv4SpecialPurposePrefixes, address)
	}
	return !inAnyPrefix(embeddedTargetTransitionPrefixes, address) && !inAnyPrefix(ipv6SpecialPurposePrefixes, address)
}

func inAnyPrefix(prefixes []netip.Prefix, address netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func parseModelDiscoveryPrivateOrigins(raw string) (map[string]struct{}, error) {
	origins := make(map[string]struct{})
	for _, configuredOrigin := range strings.Split(raw, ",") {
		configuredOrigin = strings.TrimSpace(configuredOrigin)
		if configuredOrigin == "" {
			continue
		}
		parsed, err := url.Parse(configuredOrigin)
		if err != nil || strings.ContainsAny(configuredOrigin, "?#") || parsed.Path != "" || parsed.RawPath != "" {
			return nil, fmt.Errorf("invalid %s entry", modelDiscoveryPrivateOriginsEnv)
		}
		origin, err := canonicalDiscoveryOrigin(parsed)
		if err != nil {
			return nil, fmt.Errorf("invalid %s entry", modelDiscoveryPrivateOriginsEnv)
		}
		origins[origin] = struct{}{}
	}
	return origins, nil
}

func canonicalDiscoveryOrigin(parsed *url.URL) (string, error) {
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Opaque != "" || parsed.Fragment != "" {
		return "", providers.ErrModelDiscoveryDestination
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.ContainsAny(host, "%*") {
		return "", providers.ErrModelDiscoveryDestination
	}
	port := parsed.Port()
	if strings.HasSuffix(parsed.Host, ":") {
		return "", providers.ErrModelDiscoveryDestination
	}
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	} else {
		portNumber, conversionErr := strconv.Atoi(port)
		if conversionErr != nil || portNumber < 1 || portNumber > 65535 {
			return "", providers.ErrModelDiscoveryDestination
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port), nil
}

var publicDestinationsOnly = false

func ParsePublicDestinationsOnly(restrictOverride, deploymentMode string) bool {
	if v := strings.TrimSpace(restrictOverride); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return strings.EqualFold(strings.TrimSpace(deploymentMode), "managed")
}

func restrictDestination(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q", ErrRestrictedDestination, address)
	}
	ip := net.ParseIP(host)
	if ip == nil || !isPublicIP(ip) {
		return fmt.Errorf("%w: %s", ErrRestrictedDestination, host)
	}
	return nil
}

func isPublicIP(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	return isPublicAddr(address)
}
