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
	for _, test := range []struct {
		proxy egressProxyFunc
		want  string
	}{
		{proxy: proxyTo("http://proxy.internal:3128"), want: "proxy.internal:3128"},
		{proxy: proxyTo("http://proxy.internal"), want: "proxy.internal:80"},
		{proxy: proxyTo("socks5h://proxy.internal"), want: "proxy.internal:1080"},
		{proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, want: "api.example.com:443"},
		{proxy: nil, want: "api.example.com:443"},
	} {
		address, err := egressDialAddress(origin, test.proxy)
		require.NoError(t, err)
		assert.Equal(t, test.want, address)
	}
	_, err := egressDialAddress(origin, func(*http.Request) (*url.URL, error) { return nil, errors.New("invalid proxy address") })
	require.ErrorContains(t, err, "invalid proxy address")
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
