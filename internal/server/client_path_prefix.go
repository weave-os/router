package server

import (
	"net/http"
	"strings"

	"weave-os/router/internal/requestcontext"
)

const antigravityPathPrefix = "/" + requestcontext.ClientAppAntigravity

func WithClientPathPrefixes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, antigravityPathPrefix); ok && strings.HasPrefix(rest, "/") {
			r.URL.Path = rest
			if r.URL.RawPath != "" {
				r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, antigravityPathPrefix)
			}
			r.Header.Set("X-App", requestcontext.ClientAppAntigravity)
		}
		next.ServeHTTP(w, r)
	})
}
