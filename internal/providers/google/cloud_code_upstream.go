package google

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"weave-os/router/internal/providers"
	providerhttp "weave-os/router/internal/providers/httputil"
)

const CloudCodeBaseURL = "https://daily-cloudcode-pa.googleapis.com"

var cloudCodeForwardedHeaders = []string{"Authorization", "Content-Type", "Accept", "User-Agent"}

type CloudCodeUpstream struct {
	proxy *httputil.ReverseProxy
}

func NewCloudCodeUpstream(baseURL string) (*CloudCodeUpstream, error) {
	target, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	return &CloudCodeUpstream{proxy: &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = &url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path + r.In.URL.Path, RawQuery: r.In.URL.RawQuery}
			r.Out.Host = target.Host
			r.Out.Header = http.Header{}
			for _, name := range cloudCodeForwardedHeaders {
				if value := r.In.Header.Get(name); value != "" {
					r.Out.Header.Set(name, value)
				}
			}
		},
		ModifyResponse: func(response *http.Response) error {
			providers.RemoveUpstreamOriginHeaders(response.Header)
			return nil
		},
		Transport:     providerhttp.NewTransport(5*time.Second, 5*time.Second),
		FlushInterval: -1,
	}}, nil
}

func (u *CloudCodeUpstream) Forward(w http.ResponseWriter, r *http.Request, upstreamPath string) {
	out := r.Clone(r.Context())
	out.URL.Path = upstreamPath
	out.URL.RawPath = ""
	u.proxy.ServeHTTP(w, out)
}
