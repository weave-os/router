package otel

import (
	"context"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"

	"weave-os/router/internal/telemetry"
)

type exportTransport func(*http.Request) (*http.Response, error)

func (f exportTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer func() { _ = req.Body.Close() }()
	return f(req)
}

func managedExportConfig() EmitterConfig {
	return EmitterConfig{
		Endpoint:      "https://app.workweave.ai/api/ingest",
		Headers:       map[string]string{"x-router-token": "synthetic"},
		ResourceAttrs: map[string]string{"router.deployment_mode": "managed"},
		Workers:       1,
		FlushInterval: time.Minute,
		ExportTimeout: 100 * time.Millisecond,
	}
}

func TestManagedReportingTimeoutRetriesOnlyKeyedSpans(t *testing.T) {
	cfg := managedExportConfig()
	em, err := NewEmitter(cfg)
	require.NoError(t, err)
	var posts [][]byte
	em.client.Transport = exportTransport(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		posts = append(posts, body)
		if len(posts) == 1 {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	b := em.NewBuffer()
	attrs := telemetry.NewAttrBuilder(2).String("external_id", "synthetic").String("request_id", "example").Build()
	for _, name := range []string{"router.decision", "router.feedback", "router.upstream", "router.onboarding"} {
		b.Record(telemetry.Span{Name: name, Attrs: attrs})
	}
	b.Record(telemetry.Span{Name: "router.upstream", Attrs: attrs[:1]})
	b.Record(telemetry.Span{Name: "router.decision", Attrs: attrs[1:]})
	b.Flush()
	require.NoError(t, em.Shutdown(t.Context()))
	require.Len(t, posts, 2)
	var first, retry coltracepb.ExportTraceServiceRequest
	require.NoError(t, proto.Unmarshal(posts[0], &first))
	require.NoError(t, proto.Unmarshal(posts[1], &retry))
	scope := first.ResourceSpans[0].ScopeSpans[0]
	require.Len(t, scope.Spans, 6)
	scope.Spans = append(scope.Spans[:1], scope.Spans[2])
	require.True(t, proto.Equal(&first, &retry))
}

func TestCancelDuringReportingBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := managedExportConfig()
		cfg.BatchSize = 1
		em, err := NewEmitter(cfg)
		require.NoError(t, err)
		var posts int
		em.client.Transport = exportTransport(func(req *http.Request) (*http.Response, error) {
			posts++
			return nil, context.DeadlineExceeded
		})
		b := em.NewBuffer()
		b.Record(telemetry.Span{
			Name:  "router.upstream",
			Attrs: telemetry.NewAttrBuilder(2).String("external_id", "synthetic").String("request_id", "example").Build(),
		})
		b.Flush()
		synctest.Wait()
		em.cancelExport()
		require.NoError(t, em.Shutdown(t.Context()))
		require.Equal(t, 1, posts)
	})
}

func TestReportingRetryBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*EmitterConfig)
		status    int
		logOnly   bool
		spanName  string
		wantPosts int
	}{
		{name: "repeated timeouts", wantPosts: 2},
		{name: "usage bypass", spanName: "router.usage_bypass", wantPosts: 2},
		{name: "unrelated batch", spanName: "router.feedback", wantPosts: 1},
		{name: "staging", configure: func(c *EmitterConfig) { c.Endpoint = "https://staging-01.workweave.ai/api/ingest/" }, wantPosts: 2},
		{name: "accepted", status: http.StatusOK, wantPosts: 1},
		{name: "rejected", status: http.StatusBadRequest, wantPosts: 1},
		{name: "redirect", status: http.StatusTemporaryRedirect, wantPosts: 1},
		{name: "logs", logOnly: true, wantPosts: 1},
		{name: "custom collector", configure: func(c *EmitterConfig) { c.Endpoint = "https://example.org/api/ingest" }, wantPosts: 1},
		{name: "missing router auth", configure: func(c *EmitterConfig) { c.Headers = nil }, wantPosts: 1},
		{name: "self hosted", configure: func(c *EmitterConfig) { c.ResourceAttrs["router.deployment_mode"] = "self-hosted" }, wantPosts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := managedExportConfig()
			if tc.configure != nil {
				tc.configure(&cfg)
			}
			em, err := NewEmitter(cfg)
			require.NoError(t, err)
			var posts int
			em.client.Transport = exportTransport(func(req *http.Request) (*http.Response, error) {
				posts++
				if tc.status == 0 {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Location": {"https://example.org/other"}},
					Body:       http.NoBody,
				}, nil
			})
			if tc.logOnly {
				em.EnqueueLog(&logsv1.LogRecord{})
			} else {
				b := em.NewBuffer()
				attrs := telemetry.NewAttrBuilder(2).String("external_id", "synthetic").String("request_id", "example").Build()
				name := tc.spanName
				if name == "" {
					name = "router.upstream"
				}
				b.Record(telemetry.Span{Name: name, Attrs: attrs})
				b.Flush()
			}
			require.NoError(t, em.Shutdown(t.Context()))
			require.Equal(t, tc.wantPosts, posts)
		})
	}
}
