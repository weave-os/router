package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func failingEgressDial(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("dial tcp: i/o timeout")
}

func succeedingEgressDial(context.Context, string, string) (net.Conn, error) {
	client, server := net.Pipe()
	_ = server.Close()
	return client, nil
}

func TestEgressLivenessAddressesDefaultToHTTPSPort(t *testing.T) {
	probe, err := newStartupEgressProbe("https://api.example.com, https://proxy.example.com:8443")
	require.NoError(t, err)
	assert.Equal(t, []string{"api.example.com:443", "proxy.example.com:8443"}, probe.dialAddresses)
	assert.Nil(t, newEgressLiveness(nil, failingEgressDial))
}

func TestEgressLivenessDialsTheConfiguredProxy(t *testing.T) {
	origin := &url.URL{Scheme: "https", Host: "api.example.com"}
	proxyTo := func(raw string) egressProxyFunc {
		return func(*http.Request) (*url.URL, error) { return url.Parse(raw) }
	}
	assert.Equal(t, "proxy.internal:3128", egressDialAddress(origin, proxyTo("http://proxy.internal:3128")))
	assert.Equal(t, "proxy.internal:80", egressDialAddress(origin, proxyTo("http://proxy.internal")))
	assert.Equal(t, "api.example.com:443", egressDialAddress(origin, func(*http.Request) (*url.URL, error) { return nil, nil }))
	assert.Equal(t, "api.example.com:443", egressDialAddress(origin, nil))
}

func TestEgressLivenessFailsAfterEveryOriginStaysUnreachable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		monitor := newEgressLiveness([]string{"a.example.com:443", "b.example.com:443"}, failingEgressDial)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go monitor.run(ctx, slog.Default())

		time.Sleep(egressLivenessWindow - time.Second)
		synctest.Wait()
		require.NoError(t, monitor.CheckHealth(t.Context()))

		time.Sleep(egressLivenessInterval + time.Second)
		synctest.Wait()
		err := monitor.CheckHealth(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "i/o timeout")
	})
}

func TestEgressLivenessStaysHealthyWhileAnyOriginIsReachable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		monitor := newEgressLiveness([]string{"down.example.com:443", "up.example.com:443"}, func(ctx context.Context, network, address string) (net.Conn, error) {
			if address == "up.example.com:443" {
				return succeedingEgressDial(ctx, network, address)
			}
			return failingEgressDial(ctx, network, address)
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go monitor.run(ctx, slog.Default())

		time.Sleep(3 * egressLivenessWindow)
		synctest.Wait()
		require.NoError(t, monitor.CheckHealth(t.Context()))
	})
}

func TestEgressLivenessRecoversWhenAnOriginBecomesReachable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reachable atomic.Bool
		monitor := newEgressLiveness([]string{"api.example.com:443"}, func(ctx context.Context, network, address string) (net.Conn, error) {
			if reachable.Load() {
				return succeedingEgressDial(ctx, network, address)
			}
			return failingEgressDial(ctx, network, address)
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go monitor.run(ctx, slog.Default())

		time.Sleep(2 * egressLivenessWindow)
		synctest.Wait()
		require.Error(t, monitor.CheckHealth(t.Context()))

		reachable.Store(true)
		time.Sleep(egressLivenessInterval + time.Second)
		synctest.Wait()
		require.NoError(t, monitor.CheckHealth(t.Context()))
	})
}

func TestEgressLivenessBoundsEachDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		monitor := newEgressLiveness([]string{"api.example.com:443"}, func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		started := time.Now()
		err := monitor.dialAny(t.Context())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, egressLivenessDialTimeout, time.Since(started))
	})
}
