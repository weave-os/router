package dispatch_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type headerSnapshotClient struct {
	header http.Header
	seen   []string
}

func (c *headerSnapshotClient) Proxy(context.Context, router.Decision, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	c.seen = append(c.seen, c.header.Get(requestcontext.HeaderRouterToolChoiceDowngraded))
	return nil
}

func (c *headerSnapshotClient) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	c.seen = append(c.seen, c.header.Get(requestcontext.HeaderRouterToolChoiceDowngraded))
	return nil
}

func downgradedPrep(reason string) providers.PreparedRequest {
	return providers.PreparedRequest{Stats: providers.RequestMutationStats{Transformations: []providers.RequestTransformation{
		{Code: "unrelated_rewrite", Action: providers.TransformationRewritten},
		{Code: translate.TransformToolChoiceDowngraded, Action: providers.TransformationRewritten, Path: "tool_choice", Reason: reason},
	}}}
}

func TestReportToolChoiceDowngradeSetsHeaderBeforeUpstream(t *testing.T) {
	w := httptest.NewRecorder()
	inner := &headerSnapshotClient{header: w.Header()}
	client := dispatch.ReportToolChoiceDowngrade(inner, w.Header())

	require.NoError(t, client.Proxy(context.Background(), router.Decision{}, downgradedPrep("tool->auto"), w, nil))

	assert.Equal(t, []string{"tool->auto"}, inner.seen, "the header must be in place before the upstream response is copied")
	assert.Equal(t, "tool->auto", w.Header().Get(requestcontext.HeaderRouterToolChoiceDowngraded))
}

func TestReportToolChoiceDowngradeClearsHeaderForLaterAttempt(t *testing.T) {
	w := httptest.NewRecorder()
	inner := &headerSnapshotClient{header: w.Header()}
	client := dispatch.ReportToolChoiceDowngrade(inner, w.Header())

	require.NoError(t, client.Proxy(context.Background(), router.Decision{}, downgradedPrep("any->auto"), w, nil))
	require.NoError(t, client.Proxy(context.Background(), router.Decision{}, providers.PreparedRequest{}, w, nil))

	assert.Equal(t, []string{"any->auto", ""}, inner.seen, "a failover attempt that keeps the forced choice must not inherit the header")
	assert.Empty(t, w.Header().Values(requestcontext.HeaderRouterToolChoiceDowngraded))
}

func TestReportToolChoiceDowngradeClearsHeaderOnPassthrough(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set(requestcontext.HeaderRouterToolChoiceDowngraded, "tool->auto")
	inner := &headerSnapshotClient{header: w.Header()}
	client := dispatch.ReportToolChoiceDowngrade(inner, w.Header())

	require.NoError(t, client.Passthrough(context.Background(), providers.PreparedRequest{}, w, nil))

	assert.Equal(t, []string{""}, inner.seen)
}
