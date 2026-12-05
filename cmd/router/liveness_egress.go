package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"sync"
	"time"

	"weave-os/router/internal/api/admin"
)

const (
	egressLivenessInterval    = 15 * time.Second
	egressLivenessDialTimeout = 5 * time.Second
	egressLivenessWindow      = 60 * time.Second
)

type egressDialFunc func(ctx context.Context, network, address string) (net.Conn, error)

type egressLiveness struct {
	addresses []string
	dial      egressDialFunc

	mu            sync.Mutex
	lastReachable time.Time
	lastErr       error
}

func newEgressLiveness(origins []string, dial egressDialFunc) *egressLiveness {
	if len(origins) == 0 {
		return nil
	}
	addresses := make([]string, 0, len(origins))
	for _, origin := range origins {
		parsed, err := url.Parse(origin)
		if err != nil {
			continue
		}
		port := parsed.Port()
		if port == "" {
			port = "443"
		}
		addresses = append(addresses, net.JoinHostPort(parsed.Hostname(), port))
	}
	if len(addresses) == 0 {
		return nil
	}
	return &egressLiveness{addresses: addresses, dial: dial, lastReachable: time.Now()}
}

func (p *startupEgressProbe) startLiveness(ctx context.Context, log *slog.Logger) admin.HealthChecker {
	monitor := newEgressLiveness(p.origins, (&net.Dialer{}).DialContext)
	if monitor == nil {
		return nil
	}
	go monitor.run(ctx, log)
	return monitor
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
