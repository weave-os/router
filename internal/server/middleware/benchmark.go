package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/version"
)

type benchmarkKey struct{}

const benchmarkForwardedHeader = "X-Weave-Benchmark-Forwarded"

func WithBenchmarkPin(next http.Handler, cfg *ServingAdmissionConfig, svc *auth.Service) http.Handler {
	if cfg == nil || cfg.Identity.Target != policyregistry.TargetInternal {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/benchmark/")
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		id, path, _ := strings.Cut(rest, "/")
		if !benchmarkPath(r.Method, id, path) || r.URL.RawPath != "" || r.Header.Get(policyregistry.TestPlanGrantHeader) != "" {
			http.NotFound(w, r)
			return
		}
		if path != "v1/version" && !authenticateBenchmark(w, r, svc) {
			return
		}
		pin, err := policyregistry.ReadBenchmarkPin(r.Context(), cfg.Store, id, time.Now())
		if err != nil {
			http.Error(w, "benchmark activation unavailable", http.StatusServiceUnavailable)
			return
		}
		candidate := pin.SelectionSet.Code
		if cfg.Identity.Project != candidate.Project || cfg.Identity.Region != candidate.Region {
			http.Error(w, "benchmark location mismatch", http.StatusServiceUnavailable)
			return
		}
		if cfg.Identity.Revision != candidate.Router.Name {
			if id == "current" || r.Header.Get(benchmarkForwardedHeader) != "" || !forwardBenchmark(w, r, candidate.Router, http.DefaultTransport) {
				http.Error(w, "benchmark worker unavailable", http.StatusServiceUnavailable)
			}
			return
		}
		if err := cfg.Identity.ValidateBinding(pin.SelectionSet.Target, policyregistry.LaneBinding{Project: candidate.Project, Region: candidate.Region, Router: candidate.Router}); err != nil {
			http.Error(w, "benchmark worker mismatch", http.StatusServiceUnavailable)
			return
		}
		if path == "v1/version" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"commit": version.Commit, "policy_release_id": pin.Activation.ID, "policy_sha256": pin.SelectionSet.DefaultPolicy.SHA256, "selection_set_sha256": pin.Activation.SelectionSet.SHA256})
			return
		}
		r.Header.Del(benchmarkForwardedHeader)
		r.URL.Path = "/" + path
		r.RequestURI = r.URL.RequestURI()
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), benchmarkKey{}, pin)))
	})
}

func authenticateBenchmark(w http.ResponseWriter, r *http.Request, svc *auth.Service) bool {
	_, _, _, err := svc.VerifyPlatformAPIKey(r.Context(), auth.RoutingTokenFromHeaders(r.Header))
	if err == nil {
		return true
	}
	if isAuthFailure(err) {
		http.Error(w, "benchmark authentication failed", http.StatusUnauthorized)
	} else {
		http.Error(w, "benchmark authentication unavailable", http.StatusServiceUnavailable)
	}
	return false
}

func benchmarkPath(method, id, path string) bool {
	if id == "current" {
		return method == http.MethodGet && path == "v1/version"
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return false
	}
	switch method {
	case http.MethodGet:
		return path == "v1/version" || path == "v1/models" || path == "v1/router/hmm-roster"
	case http.MethodPost:
		return path == "v1/messages" || path == "v1/messages/count_tokens" || path == "v1/responses" || path == "v1/chat/completions"
	}
	return false
}

func forwardBenchmark(w http.ResponseWriter, r *http.Request, worker policyregistry.RevisionBinding, transport http.RoundTripper) bool {
	destination, err := url.Parse(worker.URL)
	if err != nil || destination.Scheme != "https" || destination.User != nil || destination.Path != "" || destination.RawQuery != "" || destination.Fragment != "" {
		return false
	}
	tag, service, ok := strings.Cut(destination.Host, "---")
	if !ok || !strings.HasPrefix(tag, "proposal-") || strings.Contains(tag, ".") || !strings.HasPrefix(service, "router-worker-internal-") || !strings.HasSuffix(service, ".run.app") || worker.Audience != "https://"+service {
		return false
	}
	proxy := httputil.ReverseProxy{Rewrite: func(request *httputil.ProxyRequest) {
		request.SetURL(destination)
		request.Out.Header.Set(benchmarkForwardedHeader, "1")
	}, Transport: transport, FlushInterval: -1}
	proxy.ServeHTTP(w, r)
	return true
}
