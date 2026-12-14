package providers

import (
	"net/http"
	"strings"
)

var HopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

var upstreamOriginHeaders = map[string]struct{}{
	"Set-Cookie":                {},
	"Set-Cookie2":               {},
	"Strict-Transport-Security": {},
	"Openai-Organization":       {},
	"Openai-Project":            {},
	"Anthropic-Organization-Id": {},
	"Server":                    {},
	"Via":                       {},
	"Cf-Ray":                    {},
}

func relayedToClient(canon string) bool {
	if _, upstreamOnly := upstreamOriginHeaders[canon]; upstreamOnly {
		return false
	}
	return !strings.HasPrefix(canon, "Access-Control-")
}

func RemoveUpstreamOriginHeaders(headers http.Header) {
	for name := range headers {
		if !relayedToClient(http.CanonicalHeaderKey(name)) {
			delete(headers, name)
		}
	}
}

func CopyUpstreamHeaders(w http.ResponseWriter, resp *http.Response) {
	dynamicHop := make(map[string]struct{})
	for _, v := range resp.Header.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				dynamicHop[http.CanonicalHeaderKey(name)] = struct{}{}
			}
		}
	}
	for k, vs := range resp.Header {
		canon := http.CanonicalHeaderKey(k)
		if _, hop := HopByHopHeaders[canon]; hop {
			continue
		}
		if _, hop := dynamicHop[canon]; hop {
			continue
		}
		if !relayedToClient(canon) {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
}
