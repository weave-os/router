package openai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"

	"weave-os/router/internal/jsonpath"
)

type conversationAttempt struct {
	connectionAcquired atomic.Bool
}

func newConversationAwareRequest(ctx context.Context, url string, endpoint providers.Endpoint, codex bool, body []byte) (*http.Request, *conversationAttempt, error) {
	attempt := storedConversationAttempt(endpoint, codex, body)
	if attempt != nil {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GotConn: func(httptrace.GotConnInfo) { attempt.connectionAcquired.Store(true) },
		})
	}
	req, err := newInferenceRequest(ctx, url, body)
	if err == nil && attempt != nil {
		req.GetBody = nil
	}
	return req, attempt, err
}

func storedConversationAttempt(endpoint providers.Endpoint, codex bool, body []byte) *conversationAttempt {
	if endpoint != providers.EndpointResponses || codex {
		return nil
	}
	ref := jsonpath.GetBytes(body, "conversation")
	if ref.Str == "" && ref.Get("id").Str == "" {
		return nil
	}
	return &conversationAttempt{}
}

func (a *conversationAttempt) headersError(ctx context.Context, err error) error {
	if a == nil || !a.connectionAcquired.Load() || ctx.Err() != nil {
		return err
	}
	return providers.ConversationOutcomeUnknown(err)
}

func (a *conversationAttempt) bodyError(ctx context.Context, readErr, err error, terminalErr *providers.UpstreamErrorResponse) error {
	if a == nil || err == nil || readErr == nil || errors.Is(readErr, io.EOF) || ctx.Err() != nil {
		return err
	}
	if errors.Is(err, readErr) || errors.Is(err, httputil.ErrUpstreamIdleTimeout) ||
		errors.Is(err, httputil.ErrUpstreamOutputStall) || errors.Is(err, httputil.ErrUpstreamSlowThroughput) {
		if terminalErr != nil && jsonpath.ValidBytes(terminalErr.Body) {
			return terminalErr
		}
		return providers.ConversationOutcomeUnknown(err)
	}
	return err
}

func (a *conversationAttempt) terminalError(ctx context.Context, err error, frames *responseFrames) error {
	if err != nil {
		return err
	}
	if a != nil && ctx.Err() == nil && frames.incomplete() {
		return providers.ConversationOutcomeUnknown(io.ErrUnexpectedEOF)
	}
	if frames.failure != nil {
		return frames.failure
	}
	return nil
}
