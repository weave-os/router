package requestcontext_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/requestcontext"
)

func TestReadBodySharesABufferedBody(t *testing.T) {
	data := []byte(`{"model":"weave-auto"}`)
	buffered := requestcontext.BufferedBody(data)

	body, err := requestcontext.ReadBody(buffered)

	require.NoError(t, err)
	assert.Equal(t, data, body)
	assert.Same(t, &data[0], &body[0])
	assert.Equal(t, len(body), cap(body), "appending to the shared bytes must reallocate")
	rest, err := io.ReadAll(buffered)
	require.NoError(t, err)
	assert.Empty(t, rest, "the body must read as consumed")
	again, err := requestcontext.ReadBody(buffered)
	require.NoError(t, err)
	assert.Empty(t, again)
}

func TestReadBodyReturnsWhatAnEarlierReaderLeft(t *testing.T) {
	buffered := requestcontext.BufferedBody([]byte("abcdef"))
	_, err := io.ReadFull(buffered, make([]byte, 2))
	require.NoError(t, err)

	body, err := requestcontext.ReadBody(buffered)

	require.NoError(t, err)
	assert.Equal(t, "cdef", string(body))
}

func TestReadBodyOfAnEmptyBufferedBody(t *testing.T) {
	body, err := requestcontext.ReadBody(requestcontext.BufferedBody(nil))

	require.NoError(t, err)
	assert.Empty(t, body)
}

func TestReadBodyStopsOnePastTheLimitOnAStream(t *testing.T) {
	stream := io.NopCloser(bytes.NewReader(make([]byte, requestcontext.MaxRequestBodyBytes+10)))

	body, err := requestcontext.ReadBody(stream)

	require.NoError(t, err)
	assert.Len(t, body, requestcontext.MaxRequestBodyBytes+1)
}

func TestReadBodyReportsAStreamError(t *testing.T) {
	cut := errors.New("client went away")

	body, err := requestcontext.ReadBody(io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(cut)))

	require.ErrorIs(t, err, cut)
	assert.Equal(t, "partial", string(body))
}
