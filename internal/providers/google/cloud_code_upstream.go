package google

import (
	"net/http"
	"net/http/httputil"
	"net/url"
)

const CloudCodeBaseURL = "https://cloudcode-pa.googleapis.com"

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
			upstreamPath := r.In.URL.Path
			r.Out.URL = &url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path + upstreamPath, RawQuery: r.In.URL.RawQuery}
			r.Out.Host = target.Host
			r.Out.Header = http.Header{}
			for _, name := range cloudCodeForwardedHeaders {
				if value := r.In.Header.Get(name); value != "" {
					r.Out.Header.Set(name, value)
				}
			}
		},
		FlushInterval: -1,
	}}, nil
}

func (u *CloudCodeUpstream) Forward(w http.ResponseWriter, r *http.Request, upstreamPath string) {
	out := r.Clone(r.Context())
	out.URL.Path = upstreamPath
	out.URL.RawPath = ""
	u.proxy.ServeHTTP(w, out)
}
