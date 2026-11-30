package server

import (
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
)

const antigravityPathPrefix = "/" + requestcontext.ClientAppAntigravity

func WithClientPathPrefixes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, header := range []string{requestcontext.CloudCodeAuthorizationHeader, requestcontext.CloudCodeProjectHeader, requestcontext.CloudCodeModelHeader} {
			r.Header.Del(header)
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, antigravityPathPrefix); ok && strings.HasPrefix(rest, "/") {
			r.URL.Path = rest
			if r.URL.RawPath != "" {
				r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, antigravityPathPrefix)
			}
			r.Header.Set("X-App", requestcontext.ClientAppAntigravity)
			moveAntigravityPathKeyToHeader(r)
			r.URL.Path = cloudCodeRoutePath(r.URL.Path)
			r.RequestURI = r.URL.RequestURI()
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
