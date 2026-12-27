package requestcontext

import (
	"bytes"
	"io"
	"slices"
)

type bufferedBody struct {
	*bytes.Reader
	data []byte
}

func (*bufferedBody) Close() error { return nil }

func BufferedBody(data []byte) io.ReadCloser {
	return &bufferedBody{Reader: bytes.NewReader(data), data: data}
}

func ReadBody(body io.Reader) ([]byte, error) {
	buffered, isBuffered := body.(*bufferedBody)
	if !isBuffered || buffered.Len() != len(buffered.data) {
		return io.ReadAll(io.LimitReader(body, MaxRequestBodyBytes+1))
	}
	_, err := buffered.Seek(0, io.SeekEnd)
	return slices.Clip(buffered.data), err
}
