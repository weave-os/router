package server

import (
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
)

const antigravityPathPrefix = "/" + requestcontext.ClientAppAntigravity

// antigravityCarrierPrefix carries the antigravity segment under /v1beta: the
// hosted edge forwards /v1beta/* to the router backend but /antigravity/* to
// the web app, where the CLI's generateContent request 404s as HTML (#3057).
// The installer writes carrier endpoints; the bare prefix stays for launchers
// written before the carrier existed.
const antigravityCarrierPrefix = "/v1beta" + antigravityPathPrefix

var antigravityPathPrefixes = []string{antigravityCarrierPrefix, antigravityPathPrefix}

func WithClientPathPrefixes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, header := range []string{requestcontext.CloudCodeAuthorizationHeader, requestcontext.CloudCodeProjectHeader} {
			r.Header.Del(header)
		}
		for _, prefix := range antigravityPathPrefixes {
			rest, ok := strings.CutPrefix(r.URL.Path, prefix)
			if !ok || !strings.HasPrefix(rest, "/") {
				continue
			}
			r.URL.Path = rest
			if r.URL.RawPath != "" {
				r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, prefix)
			}
			r.Header.Set("X-App", requestcontext.ClientAppAntigravity)
			moveAntigravityPathKeyToHeader(r)
			r.URL.Path = cloudCodeRoutePath(r.URL.Path)
			r.RequestURI = r.URL.RequestURI()
			break
		}
		next.ServeHTTP(w, r)
	})
}

func moveAntigravityPathKeyToHeader(r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/k/")
	if !ok {
		return
	}
	key, path, _ := strings.Cut(rest, "/")
	if key == "" {
		return
	}
	r.URL.Path = "/" + path
	r.URL.RawPath = ""
	r.Header.Set(auth.RouterKeyHeader, key)
}

func cloudCodeRoutePath(path string) string {
	if method, ok := strings.CutPrefix(path, "/v1internal:"); ok && method != "" && !strings.Contains(method, "/") {
		return "/v1internal/rpc/" + method
	}
	return path
}
