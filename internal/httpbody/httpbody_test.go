package httpbody_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/httpbody"
	"weave-os/router/internal/requestcontext"
)

func TestReadSharesABufferedBody(t *testing.T) {
	data := []byte(`{"model":"weave-auto"}`)
	buffered := httpbody.Buffered(data)

	body, err := httpbody.Read(t.Context(), buffered)

	require.NoError(t, err)
	assert.Equal(t, data, body)
	assert.Same(t, &data[0], &body[0])
	assert.Equal(t, len(body), cap(body), "appending to the shared bytes must reallocate")
	rest, err := io.ReadAll(buffered)
	require.NoError(t, err)
	assert.Empty(t, rest, "the body must read as consumed")
	again, err := httpbody.Read(t.Context(), buffered)
	require.NoError(t, err)
	assert.Empty(t, again)
}

func TestReadReturnsWhatAnEarlierReaderLeft(t *testing.T) {
	buffered := httpbody.Buffered([]byte("abcdef"))
	_, err := io.ReadFull(buffered, make([]byte, 2))
	require.NoError(t, err)

	body, err := httpbody.Read(t.Context(), buffered)

	require.NoError(t, err)
	assert.Equal(t, "cdef", string(body))
}

func TestReadOfAnEmptyBufferedBody(t *testing.T) {
	body, err := httpbody.Read(t.Context(), httpbody.Buffered(nil))

	require.NoError(t, err)
	assert.Empty(t, body)
}

func TestReadStopsOnePastTheLimitOnAStream(t *testing.T) {
	stream := io.NopCloser(bytes.NewReader(make([]byte, requestcontext.MaxRequestBodyBytes+10)))

	body, err := httpbody.Read(t.Context(), stream)

	require.NoError(t, err)
	assert.Len(t, body, requestcontext.MaxRequestBodyBytes+1)
}

func TestReadReportsAStreamError(t *testing.T) {
	cut := errors.New("client went away")

	body, err := httpbody.Read(t.Context(), io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(cut)))

	require.ErrorIs(t, err, cut)
	assert.Equal(t, "partial", string(body))
}
