package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"

	"github.com/cenkalti/backoff/v5"
	"golang.org/x/sync/errgroup"
)

const startupEgressTimeout = 10 * time.Second

type startupTransportWarmer interface {
	WarmTransport(context.Context, string) (bool, error)
}

type startupEgressProbe struct {
	origins       []string
	dialAddresses []string
	client        *http.Client
}

func newStartupEgressProbe(rawOrigins string) (*startupEgressProbe, error) {
	probe := &startupEgressProbe{}
	if strings.TrimSpace(rawOrigins) == "" {
		return probe, nil
	}
	upstream := upstreamHTTPConfigFromEnv()
	var proxy egressProxyFunc
	if !upstream.PublicDestinationsOnly {
		proxy = upstream.Proxy
	}
	var parsedOrigins []*url.URL
	for _, origin := range strings.Split(rawOrigins, ",") {
		parsed, err := url.Parse(strings.TrimSpace(origin))
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
			return nil, fmt.Errorf("startup egress entry %d must be an HTTPS origin without credentials, path, query or fragment", len(probe.origins)+1)
		}
		probe.origins = append(probe.origins, parsed.Scheme+"://"+parsed.Host)
		parsedOrigins = append(parsedOrigins, parsed)
	}
	dialAddresses, err := egressDialAddresses(parsedOrigins, proxy)
	if err != nil {
		return nil, err
	}
	probe.dialAddresses = dialAddresses
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("http.DefaultTransport is %T, not *http.Transport", http.DefaultTransport)
	}
	transport := defaultTransport.Clone()
	transport.Proxy = nil
	transport.DisableKeepAlives = true
	probe.client = &http.Client{Transport: transport, Timeout: 5 * time.Second}
	return probe, nil
}

func (p *startupEgressProbe) prepare(ctx context.Context, log *slog.Logger, clients map[string]providers.Client, enabled map[string]struct{}, initializedOrigins map[string]struct{}) admin.HealthChecker {
	if err := p.wait(ctx, log, clients, enabled, initializedOrigins); err != nil {
		log.Warn("Startup connection preparation failed; continuing boot", "err", err)
	}
	monitor := newEgressLiveness(p.dialAddresses, (&net.Dialer{}).DialContext)
	if monitor == nil {
		if len(p.origins) > 0 {
			log.Warn("Egress liveness is off because an upstream proxy carries every startup egress origin")
		}
		return nil
	}
	go monitor.run(ctx, log)
	return monitor
}

func (p *startupEgressProbe) wait(ctx context.Context, log *slog.Logger, clients map[string]providers.Client, enabled map[string]struct{}, initializedOrigins map[string]struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, startupEgressTimeout)
	defer cancel()
	if p.client != nil {
		defer p.client.CloseIdleConnections()
	}
	workers, ctx := errgroup.WithContext(ctx)
	workers.SetLimit(4)
	for provider := range enabled {
		warmer, ok := clients[provider].(startupTransportWarmer)
		if !ok {
			return fmt.Errorf("provider %s has no startup transport initializer", provider)
		}
		workers.Go(func() error {
			return retryStartupTransport(ctx, log, provider, func(ctx context.Context) error { _, err := warmer.WarmTransport(ctx, ""); return err })
		})
	}
	for _, origin := range p.origins {
		if _, initialized := initializedOrigins[origin]; initialized {
			continue
		}
		workers.Go(func() error {
			return retryStartupTransport(ctx, log, origin, func(ctx context.Context) error {
				matchedOrigin := false
				for _, client := range clients {
					warmer, ok := client.(startupTransportWarmer)
					if !ok {
						continue
					}
					warmed, err := warmer.WarmTransport(ctx, origin)
					if err != nil {
						return err
					}
					matchedOrigin = matchedOrigin || warmed
				}
				if !matchedOrigin {
					_, err := httputil.WarmTransport(ctx, origin, origin, p.client)
					return err
				}
				return nil
			})
		})
	}
	return workers.Wait()
}

func retryStartupTransport(ctx context.Context, log *slog.Logger, dependency string, warm func(context.Context) error) error {
	started := time.Now()
	retry := backoff.NewExponentialBackOff()
	retry.MaxInterval = 5 * time.Second
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return struct{}{}, warm(attemptCtx)
	}, backoff.WithBackOff(retry), backoff.WithMaxElapsedTime(0), backoff.WithNotify(func(err error, delay time.Duration) {
		log.Warn("Startup transport is not ready; retrying", "dependency", dependency, "retry_after", delay, "err", err)
	}))
	if err != nil {
		return fmt.Errorf("initialize startup transport %s: %w", dependency, err)
	}
	log.Info("Startup transport initialized", "dependency", dependency, "elapsed", time.Since(started))
	return nil
}
