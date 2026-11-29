package server

import (
	"net/http"
	"strings"

	"weave-os/router/internal/requestcontext"
)

var clientAppByBaseURLPathPrefix = map[string]string{
	"/" + requestcontext.ClientAppAntigravity: requestcontext.ClientAppAntigravity,
}

func WithClientPathPrefixes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for prefix, clientApp := range clientAppByBaseURLPathPrefix {
			rest, ok := strings.CutPrefix(r.URL.Path, prefix)
			if !ok || !strings.HasPrefix(rest, "/") {
				continue
			}
			r.URL.Path = rest
			if r.URL.RawPath != "" {
				r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, prefix)
			}
			r.Header.Set("X-App", clientApp)
			break
		}
		next.ServeHTTP(w, r)
	})
}
