package google

import (
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"golang.org/x/net/http/httpguts"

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
		ModifyResponse: filterCloudCodeResponse,
		Transport:      providerhttp.NewTransport(5*time.Second, 5*time.Second),
		FlushInterval:  -1,
	}}, nil
}

func (u *CloudCodeUpstream) Forward(w http.ResponseWriter, r *http.Request, upstreamPath string) {
	out := r.Clone(r.Context())
	out.URL.Path = upstreamPath
	out.URL.RawPath = ""
	u.proxy.ServeHTTP(w, out)
}

func filterCloudCodeResponse(response *http.Response) error {
	providers.RemoveUpstreamOriginHeaders(response.Header)
	filterCloudCodeTrailers(response.Trailer)
	if response.Body != nil && response.StatusCode != http.StatusSwitchingProtocols {
		response.Body = &cloudCodeTrailerFilter{ReadCloser: response.Body, response: response}
	}
	return nil
}

type cloudCodeTrailerFilter struct {
	io.ReadCloser
	response *http.Response
}

func (body *cloudCodeTrailerFilter) Read(p []byte) (int, error) {
	n, err := body.ReadCloser.Read(p)
	if err == io.EOF {
		filterCloudCodeTrailers(body.response.Trailer)
	}
	return n, err
}

func (body *cloudCodeTrailerFilter) Close() error {
	err := body.ReadCloser.Close()
	filterCloudCodeTrailers(body.response.Trailer)
	return err
}

func filterCloudCodeTrailers(trailers http.Header) {
	providers.RemoveUpstreamOriginHeaders(trailers)
	for name := range trailers {
		_, hopByHop := providers.HopByHopHeaders[http.CanonicalHeaderKey(name)]
		if hopByHop || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidTrailerHeader(name) {
			delete(trailers, name)
		}
	}
}
