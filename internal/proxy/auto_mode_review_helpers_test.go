package proxy_test

import (
	"context"
	"strings"
	"time"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
)

const autoModeReviewFlag = flags.KeyAutoModeReview

type recordingAutoModeReviewer struct {
	flagged           bool
	err               error
	deploymentDefault bool
	calls             int
	toolUseIDs        []string
	toolInputs        string
	transcript        string
	classifierContext string
	lane              autoreview.Lane
}

func newRecordingAutoModeReviewer(flagged bool, err error) *recordingAutoModeReviewer {
	return &recordingAutoModeReviewer{flagged: flagged, err: err, deploymentDefault: true}
}

func (r *recordingAutoModeReviewer) Review(_ context.Context, request autoreview.Request) (autoreview.Review, error) {
	r.calls++
	r.transcript, r.classifierContext, r.lane = request.Transcript, request.ClassifierContext, request.Lane
	var inputs []string
	for _, use := range request.ToolUses {
		r.toolUseIDs = append(r.toolUseIDs, use.ID)
		inputs = append(inputs, string(use.Input))
	}
	r.toolInputs = strings.Join(inputs, "\n")
	if r.err != nil {
		return autoreview.Review{}, r.err
	}
	verdicts := map[string]autoreview.Verdict{}
	for _, use := range request.ToolUses {
		verdicts[use.ID] = autoreview.Verdict{Flagged: r.flagged, Explanation: "Deletes files outside the trusted directories."}
	}
	return autoreview.Review{Verdicts: verdicts}, nil
}

func withAutoModeReviewer(svc *proxy.Service, reviewer *recordingAutoModeReviewer) *proxy.Service {
	formats := ingress.New(0)
	formats.AutoModeReviewDefault, formats.AutoModeReviewer, formats.AutoModeReviewFireworks = reviewer.deploymentDefault, reviewer, true
	return proxy.WithDeps(svc, proxy.Deps{Telemetry: proxy.TelemetryDeps{Clock: time.Now}, Ingress: &formats})
}
