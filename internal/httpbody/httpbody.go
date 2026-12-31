package httpbody

import (
	"bytes"
	"context"
	"io"
	"slices"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/timing"
)

type bufferedReader struct {
	*bytes.Reader
	data []byte
}

func (*bufferedReader) Close() error { return nil }

func Buffered(data []byte) io.ReadCloser {
	return &bufferedReader{Reader: bytes.NewReader(data), data: data}
}

func Read(ctx context.Context, body io.Reader) ([]byte, error) {
	stage := timing.PathFrom(ctx).Start(timing.RequestRead)
	defer stage.End()
	buffered, isBuffered := body.(*bufferedReader)
	if !isBuffered || buffered.Len() != len(buffered.data) {
		return io.ReadAll(io.LimitReader(body, requestcontext.MaxRequestBodyBytes+1))
	}
	_, err := buffered.Seek(0, io.SeekEnd)
	return slices.Clip(buffered.data), err
}
