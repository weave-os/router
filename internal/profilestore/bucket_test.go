package profilestore

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"weave-os/router/internal/profiling"
)

func openFakeBucket(t *testing.T, handler http.HandlerFunc) profiling.Store {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	location, err := ParseLocation("gs://profiles/router")
	require.NoError(t, err)
	store, closeStore, err := Open(t.Context(), location, option.WithEndpoint(server.URL), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeStore()) })
	return store
}

func uploadedObject(payload string) string {
	checksum := binary.BigEndian.AppendUint32(nil, crc32.Checksum([]byte(payload), crc32.MakeTable(crc32.Castagnoli)))
	return fmt.Sprintf(`{"bucket":"profiles","name":"router/v1/a.pb.gz","crc32c":%q}`, base64.StdEncoding.EncodeToString(checksum))
}

func TestBucketWriteIsOneCreateOnlyRequest(t *testing.T) {
	var requests []*http.Request
	var body []byte
	store := openFakeBucket(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r)
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, uploadedObject("profile-bytes"))
	})
	require.NoError(t, store.Write(t.Context(), "v1/a.pb.gz", []byte("profile-bytes")))
	require.Len(t, requests, 1)
	assert.Equal(t, http.MethodPost, requests[0].Method)
	assert.Contains(t, requests[0].URL.Path, "/b/profiles/o")
	assert.Equal(t, "0", requests[0].URL.Query().Get("ifGenerationMatch"))
	assert.Contains(t, string(body), "router/v1/a.pb.gz")
	assert.Contains(t, string(body), "profile-bytes")
	assert.NotContains(t, string(body), "contentEncoding", "an encoding would let the bucket decompress on read")
}

func TestBucketWriteReportsACorruptedUpload(t *testing.T) {
	store := openFakeBucket(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, uploadedObject("other-bytes"))
	})
	assert.ErrorContains(t, store.Write(t.Context(), "v1/a.pb.gz", []byte("profile-bytes")), "checksum")
}

func TestBucketWriteReportsAnExistingObject(t *testing.T) {
	store := openFakeBucket(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "exists", http.StatusPreconditionFailed)
	})
	assert.Error(t, store.Write(t.Context(), "v1/a.pb.gz", []byte("profile-bytes")))
}

func TestBucketWriteStopsAtTheDeadline(t *testing.T) {
	release := make(chan struct{})
	store := openFakeBucket(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	require.Error(t, store.Write(ctx, "v1/a.pb.gz", []byte("profile-bytes")))
	assert.Less(t, time.Since(started), 5*time.Second)
}
