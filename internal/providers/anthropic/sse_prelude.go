package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/timing"
)

const anthropicOverloadedStatus = 529

const maxPreludeKeepalives = 8

func inspectSSEPrelude(
	ctx context.Context,
	cancel context.CancelCauseFunc,
	idleTimeout time.Duration,
	body io.Reader,
	t *timing.Timing,
) (io.Reader, error) {
	mark, stop := httputil.StartIdleWatchdog(ctx, cancel, idleTimeout)
	defer stop()

	var buffered bytes.Buffer
	var scan preludeScan
	readBuf := make([]byte, httputil.FlushChunk)
	for buffered.Len() < providers.MaxBufferedErrorBytes {
		n, readErr := body.Read(readBuf)
		if n > 0 {
			mark()
			t.StampUpstreamFirstByte()
			_, _ = buffered.Write(readBuf[:n])

			healthy, err := scan.inspect(buffered.Bytes())
			if err != nil {
				return nil, err
			}
			if healthy {
				return io.MultiReader(bytes.NewReader(bytes.Clone(buffered.Bytes())), body), nil
			}
		}

		if readErr == io.EOF {
			t.StampUpstreamEOF()
			return bytes.NewReader(bytes.Clone(buffered.Bytes())), nil
		}
		if readErr != nil {
			if cause := context.Cause(ctx); errors.Is(cause, httputil.ErrUpstreamIdleTimeout) {
				return nil, cause
			}
			return nil, readErr
		}
	}

	return io.MultiReader(bytes.NewReader(bytes.Clone(buffered.Bytes())), body), nil
}

type preludeScan struct {
	framing    sse.Scanner
	scanned    int
	keepalives int
}

func (p *preludeScan) inspect(buffered []byte) (healthy bool, err error) {
	for {
		event, consumed := p.framing.Next(buffered[p.scanned:])
		if consumed == 0 {
			return false, nil
		}
		p.scanned += consumed
		eventType, data := sse.ParseJSONEvent(event)
		if bytes.Equal(eventType, []byte("error")) {
			return false, &providers.UpstreamErrorResponse{
				Status: anthropicSSEErrorStatus(data),
				Body:   bytes.Clone(data),
			}
		}
		if !isPreludeKeepalive(eventType, data) || p.keepalives >= maxPreludeKeepalives {
			return true, nil
		}
		p.keepalives++
	}
}

func isPreludeKeepalive(eventType, data []byte) bool {
	return (len(eventType) == 0 && data == nil) || bytes.Equal(eventType, []byte("ping"))
}

func anthropicSSEErrorStatus(data []byte) int {
	var envelope struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return http.StatusInternalServerError
	}
	switch envelope.Error.Type {
	case "overloaded_error":
		return anthropicOverloadedStatus
	case "rate_limit_error":
		return http.StatusTooManyRequests
	case "authentication_error":
		return http.StatusUnauthorized
	case "permission_error":
		return http.StatusForbidden
	case "not_found_error":
		return http.StatusNotFound
	case "invalid_request_error":
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}
