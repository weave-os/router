package httputil

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func ReadCapped(r io.Reader, limit int) ([]byte, int64, error) {
	prefix, err := io.ReadAll(io.LimitReader(r, int64(limit)))
	totalRead := int64(len(prefix))
	if err != nil {
		return prefix, totalRead, err
	}
	const maxDrain = 1 << 20
	rest, drainErr := io.Copy(io.Discard, io.LimitReader(r, maxDrain))
	totalRead += rest
	return prefix, totalRead, drainErr
}

func ReadCappedIdle(ctx context.Context, cancel context.CancelCauseFunc, r io.Reader, limit int, idleTimeout time.Duration) ([]byte, int64, error) {
	if cancel == nil {
		return ReadCapped(r, limit)
	}
	var fired atomic.Bool
	mark, stop := StartIdleWatchdog(ctx, func(cause error) {
		fired.Store(true)
		cancel(cause)
	}, idleTimeout)
	buf, totalRead, err := ReadCapped(&markingReader{r: r, mark: mark}, limit)
	stop()
	if !fired.Load() {
		return buf, totalRead, err
	}
	if err == nil {
		return buf, totalRead, ErrUpstreamIdleTimeout
	}
	return buf, totalRead, fmt.Errorf("%w: %w", ErrUpstreamIdleTimeout, err)
}

type markingReader struct {
	r    io.Reader
	mark func()
}

func (m *markingReader) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if n > 0 {
		m.mark()
	}
	return n, err
}

func PreviewBytes(body []byte) string {
	const previewLimit = 1024
	if len(body) > previewLimit {
		return string(body[:previewLimit])
	}
	return string(body)
}

type HeaderCapture struct{ H http.Header }

func (c HeaderCapture) Header() http.Header { return c.H }

func (c HeaderCapture) Write([]byte) (int, error) { return 0, nil }

func (c HeaderCapture) WriteHeader(int) {}

func LogUpstreamStatus(ctx context.Context, msg string, status int, attrs ...any) {
	log := observability.FromContext(ctx)
	if !requestcontext.ContentLoggingAllowed(ctx) {
		filtered := make([]any, 0, len(attrs)+2)
		for i := 0; i+1 < len(attrs); i += 2 {
			if key, _ := attrs[i].(string); key == "body_preview" {
				preview, _ := attrs[i+1].(string)
				filtered = append(filtered, upstreamErrorTypeAttrs(preview)...)
				continue
			}
			filtered = append(filtered, attrs[i], attrs[i+1])
		}
		attrs = filtered
	}
	merged := append([]any{"status", status}, attrs...)
	if status >= 500 || (status >= 400 && status != http.StatusTooManyRequests) {
		log.Error(msg, merged...)
		return
	}
	log.Warn(msg, merged...)
}

func upstreamErrorTypeAttrs(body string) []any {
	if !jsonpath.Valid(body) {
		return nil
	}
	for _, path := range []string{"error.type", "type"} {
		if r := jsonpath.Get(body, path); r.Type == jsonpath.String {
			if knownType, ok := providers.KnownProviderErrorType(r.Str); ok {
				return []any{"upstream_error_type", string(knownType)}
			}
		}
	}
	return nil
}

func WritePassthroughError(ctx context.Context, w http.ResponseWriter, resp *http.Response, onFirstByte, onEOF func(), msg string, attrs ...any) error {
	var snip [1024]byte
	n, _ := io.ReadFull(resp.Body, snip[:])
	if n > 0 && onFirstByte != nil {
		onFirstByte()
	}
	_, snipWriteErr := w.Write(snip[:n])
	rest, copyErr := io.Copy(w, resp.Body)
	if copyErr == nil && onEOF != nil {
		onEOF()
	}
	merged := append(append([]any{}, attrs...), "body_preview", string(snip[:n]), "body_total_bytes", int64(n)+rest)
	LogUpstreamStatus(ctx, msg, resp.StatusCode, merged...)
	if snipWriteErr != nil {
		return snipWriteErr
	}
	if copyErr != nil {
		return copyErr
	}
	return &providers.UpstreamStatusError{
		Status:    resp.StatusCode,
		Headers:   resp.Header.Clone(),
		Body:      append([]byte(nil), snip[:n]...),
		BodyBytes: int64(n) + rest,
	}
}
