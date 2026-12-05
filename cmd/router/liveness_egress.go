package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	egressLivenessInterval    = 15 * time.Second
	egressLivenessDialTimeout = 5 * time.Second
	egressLivenessWindow      = 60 * time.Second
)

type egressDialFunc func(ctx context.Context, network, address string) (net.Conn, error)

type egressProxyFunc func(*http.Request) (*url.URL, error)

var egressDialer = &net.Dialer{}

func upstreamEgressProxy() egressProxyFunc {
	upstream := upstreamHTTPConfigFromEnv()
	if upstream.PublicDestinationsOnly {
		return nil
	}
	return upstream.Proxy
}

func egressDialAddress(origin *url.URL, proxy egressProxyFunc) string {
	target := origin
	if proxy != nil {
		if proxyURL, err := proxy(&http.Request{URL: origin}); err == nil && proxyURL != nil {
			target = proxyURL
		}
	}
	port := target.Port()
	switch {
	case port != "":
	case target.Scheme == "http":
		port = "80"
	case target.Scheme == "socks5":
		port = "1080"
	default:
		port = "443"
	}
	return net.JoinHostPort(target.Hostname(), port)
}

type egressLiveness struct {
	addresses []string
	dial      egressDialFunc

	mu            sync.Mutex
	lastReachable time.Time
	lastErr       error
}

func newEgressLiveness(addresses []string, dial egressDialFunc) *egressLiveness {
	if len(addresses) == 0 {
		return nil
	}
	return &egressLiveness{addresses: addresses, dial: dial, lastReachable: time.Now()}
}

func (m *egressLiveness) run(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(egressLivenessInterval)
	defer ticker.Stop()
	for {
		m.record(log, m.dialAny(ctx))
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *egressLiveness) record(log *slog.Logger, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case err == nil && m.lastErr != nil:
		log.Info("Outbound connections recovered")
	case err != nil && m.lastErr == nil:
		log.Warn("Outbound connection to every egress origin failed", "err", err)
	}
	m.lastErr = err
	if err == nil {
		m.lastReachable = time.Now()
	}
}

func (m *egressLiveness) dialAny(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, egressLivenessDialTimeout)
	defer cancel()
	results := make(chan error, len(m.addresses))
	for _, address := range m.addresses {
		go func() {
			conn, err := m.dial(ctx, "tcp", address)
			if err == nil {
				_ = conn.Close()
			}
			results <- err
		}()
	}
	failures := make([]error, 0, len(m.addresses))
	for range m.addresses {
		err := <-results
		if err == nil {
			return nil
		}
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func (m *egressLiveness) CheckHealth(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	unreachableFor := time.Since(m.lastReachable)
	if m.lastErr == nil || unreachableFor < egressLivenessWindow {
		return nil
	}
	return fmt.Errorf("no egress origin accepted a connection for %s: %w", unreachableFor.Round(time.Second), m.lastErr)
}
