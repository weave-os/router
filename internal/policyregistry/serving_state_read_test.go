package policyregistry_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"weave-os/router/internal/gcsregistry"
	"weave-os/router/internal/policyregistry"
)

const (
	stateFixtureName       = "weave_registry/state/prod-01/prod/stable.json"
	legacyStateFixtureName = "weave_registry/runtime_state/router_serving/v1/targets/prod-01/prod/stable/state.json"
)

// newChecksummedGCSFixture serves the shared fixture with the CRC32C that Cloud Storage puts in
// every object's metadata. Without it a held payload is never reused.
func newChecksummedGCSFixture(t *testing.T) (*gcsregistry.Registry, *servingGCSFixture) {
	t.Helper()
	fixture := &servingGCSFixture{objects: make(map[string]map[int64][]byte), current: make(map[string]int64)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("alt") == "media" {
			fixture.ServeHTTP(w, r)
			return
		}
		recorded := httptest.NewRecorder()
		fixture.ServeHTTP(recorded, r)
		if recorded.Code != http.StatusOK {
			w.WriteHeader(recorded.Code)
			_, _ = w.Write(recorded.Body.Bytes())
			return
		}
		var attrs map[string]any
		assert.NoError(t, json.Unmarshal(recorded.Body.Bytes(), &attrs))
		_, name, _ := strings.Cut(r.URL.Path, "/o/")
		fixture.mu.Lock()
		checksum := crc32.Checksum(fixture.objects[name][fixture.current[name]], crc32.MakeTable(crc32.Castagnoli))
		fixture.mu.Unlock()
		attrs["crc32c"] = base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, checksum))
		assert.NoError(t, json.NewEncoder(w).Encode(attrs))
	}))
	t.Cleanup(server.Close)
	client, err := storage.NewClient(context.Background(), option.WithEndpoint(server.URL), option.WithoutAuthentication(), storage.WithJSONReads())
	require.NoError(t, err)
	registry, err := gcsregistry.NewRegistry(client, testRegistryRoot)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Close()) })
	return registry, fixture
}

func (f *servingGCSFixture) payloadReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exactReads
}

func (f *servingGCSFixture) replace(name string, payload []byte) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation++
	f.objects[name] = map[int64][]byte{f.generation: payload}
	f.current[name] = f.generation
	return f.generation
}

func (f *servingGCSFixture) remove(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, name)
	delete(f.current, name)
}

func statePayloadFixture(t *testing.T, snapshot policyregistry.ServingStateSnapshot) []byte {
	t.Helper()
	payload, err := json.Marshal(snapshot.State)
	require.NoError(t, err)
	return payload
}

func TestGCSServingStateDownloadsEachGenerationOnce(t *testing.T) {
	registry, fixture := newChecksummedGCSFixture(t)
	ctx := context.Background()
	active, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, fixtureSet("active"), servingEpoch)
	fixture.replace(stateFixtureName, statePayloadFixture(t, active))

	first, err := registry.ReadServingState(ctx, policyregistry.TargetStable)
	require.NoError(t, err)
	require.Equal(t, 1, fixture.payloadReads())
	clear(first.State.Activations)
	for range 3 {
		again, err := registry.ReadServingState(ctx, policyregistry.TargetStable)
		require.NoError(t, err)
		require.Equal(t, active.State, again.State, "a caller cannot change what the next read returns")
	}
	require.Equal(t, 1, fixture.payloadReads(), "an unchanged generation needs no second download")
}

func TestGCSServingStateFollowsTheAuthoritativeGenerationOnTheNextRead(t *testing.T) {
	registry, fixture := newChecksummedGCSFixture(t)
	ctx := context.Background()
	active, _ := activateFixture(t, policyregistry.ServingStateSnapshot{}, fixtureSet("active"), servingEpoch)
	next, _ := activateFixture(t, active, fixtureSet("next"), servingEpoch.Add(time.Hour))
	read := func() (policyregistry.ServingStateSnapshot, error) {
		return registry.ReadServingState(ctx, policyregistry.TargetStable)
	}
	generation := fixture.replace(stateFixtureName, statePayloadFixture(t, active))
	observed, err := read()
	require.NoError(t, err)
	require.Equal(t, policyregistry.ServingStateSnapshot{State: active.State, Generation: generation}, observed)

	generation = fixture.replace(stateFixtureName, statePayloadFixture(t, next))
	observed, err = read()
	require.NoError(t, err)
	require.Equal(t, policyregistry.ServingStateSnapshot{State: next.State, Generation: generation}, observed, "an activation is visible to the first read after it")

	fixture.replace(stateFixtureName, []byte(`{"schema_version":"unknown"}`))
	for range 2 {
		_, err = read()
		require.Error(t, err, "a generation that fails validation never falls back to the previous one")
	}

	fixture.replace(stateFixtureName, statePayloadFixture(t, next))
	_, err = read()
	require.NoError(t, err)
	fixture.mu.Lock()
	fixture.objects[stateFixtureName][fixture.current[stateFixtureName]] = []byte(`{"schema_version":"unknown"}`)
	fixture.mu.Unlock()
	_, err = read()
	require.Error(t, err, "a checksum that differs from the held bytes forces a download even under one generation")

	fixture.remove(stateFixtureName)
	_, err = read()
	require.ErrorIs(t, err, policyregistry.ErrNotFound, "a deleted state object is noticed on the next read")

	generation = fixture.replace(legacyStateFixtureName, statePayloadFixture(t, active))
	for range 2 {
		observed, err = read()
		require.NoError(t, err)
		require.Equal(t, policyregistry.ServingStateSnapshot{State: active.State, Generation: generation, LegacyPath: true}, observed)
	}

	generation = fixture.replace(stateFixtureName, statePayloadFixture(t, next))
	observed, err = read()
	require.NoError(t, err)
	require.Equal(t, policyregistry.ServingStateSnapshot{State: next.State, Generation: generation}, observed, "the current path still wins over the legacy one")
}
