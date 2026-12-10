package policyclient

import (
	"net/http"
	"sync"
	"time"
)

const (
	sharedTransportMaxIdleConns        = 256
	sharedTransportMaxIdleConnsPerHost = 64
	sharedTransportIdleConnTimeout     = 90 * time.Second
)

var sharedTransport = sync.OnceValue(func() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	pooled := base.Clone()
	pooled.MaxIdleConns = sharedTransportMaxIdleConns
	pooled.MaxIdleConnsPerHost = sharedTransportMaxIdleConnsPerHost
	pooled.IdleConnTimeout = sharedTransportIdleConnTimeout
	pooled.ForceAttemptHTTP2 = true
	return pooled
})

func withSharedTransport(client *http.Client) *http.Client {
	if client == nil || client.Transport != nil {
		return client
	}
	pooled := *client
	pooled.Transport = sharedTransport()
	return &pooled
}
