package profilestore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTestDirectory(t *testing.T) (*directoryStore, string) {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "profiles")
	store, err := openDirectory(directory)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.root.Close()) })
	return store, directory
}

func testKey(minute int) string {
	return fmt.Sprintf("v1/local/router/cpu/2026/12/28/21/20261228T21%02d12.000Z_10000_revision_commit_instance.pb.gz", minute)
}

func setAge(t *testing.T, name string, age time.Duration) {
	t.Helper()
	modified := time.Now().Add(-age)
	require.NoError(t, os.Chtimes(name, modified, modified))
}

func TestDirectoryWritePublishesOnlyTheFinishedFile(t *testing.T) {
	store, directory := openTestDirectory(t)
	name := filepath.Join(directory, testKey(1))
	require.NoError(t, store.Write(t.Context(), testKey(1), []byte("payload")))
	content, err := os.ReadFile(name)
	require.NoError(t, err)
	assert.Equal(t, "payload", string(content))
	info, err := os.Stat(name)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.NoFileExists(t, name+partialSuffix)
}

func TestDirectoryDoesNotReplaceAProfile(t *testing.T) {
	store, directory := openTestDirectory(t)
	require.NoError(t, store.Write(t.Context(), testKey(1), []byte("first")))
	require.ErrorIs(t, store.Write(t.Context(), testKey(1), []byte("second")), os.ErrExist)
	content, err := os.ReadFile(filepath.Join(directory, testKey(1)))
	require.NoError(t, err)
	assert.Equal(t, "first", string(content))
}

func TestDirectoryAtItsSizeCapDoesNotEvictTheProfileBeingRepeated(t *testing.T) {
	store, directory := openTestDirectory(t)
	store.maxBytes = 5
	require.NoError(t, store.Write(t.Context(), testKey(1), []byte("first")))
	require.ErrorIs(t, store.Write(t.Context(), testKey(1), []byte("other")), os.ErrExist)
	content, err := os.ReadFile(filepath.Join(directory, testKey(1)))
	require.NoError(t, err)
	assert.Equal(t, "first", string(content))
}

func TestDirectoryDoesNotTouchAnotherWritersPartialFile(t *testing.T) {
	store, directory := openTestDirectory(t)
	partial := filepath.Join(directory, testKey(1)+partialSuffix)
	require.NoError(t, os.MkdirAll(filepath.Dir(partial), 0o700))
	require.NoError(t, os.WriteFile(partial, []byte("in progress"), 0o600))
	require.ErrorIs(t, store.Write(t.Context(), testKey(1), []byte("second")), os.ErrExist)
	content, err := os.ReadFile(partial)
	require.NoError(t, err)
	assert.Equal(t, "in progress", string(content))
}

func TestDirectoryRemovesOldestFirstToStayUnderItsSize(t *testing.T) {
	store, directory := openTestDirectory(t)
	store.maxBytes = 250
	for i := range 3 {
		require.NoError(t, store.Write(t.Context(), testKey(i), make([]byte, 100)))
		setAge(t, filepath.Join(directory, testKey(i)), time.Hour-time.Duration(i)*time.Minute)
	}
	assert.NoFileExists(t, filepath.Join(directory, testKey(0)))
	assert.FileExists(t, filepath.Join(directory, testKey(1)))
	assert.FileExists(t, filepath.Join(directory, testKey(2)))
}

func TestDirectoryRemovesExpiredProfilesAndNothingElse(t *testing.T) {
	store, directory := openTestDirectory(t)
	expired := []string{testKey(1), testKey(2) + partialSuffix}
	foreign := []string{"v1/backup.pb.gz", "v1/local/router/cpu/2026/12/28/21/notes.pb.gz", "v1/local/router/cpu/2026/12/28/21/notes.pb.gz.partial", "other/" + testKey(3)}
	for _, name := range append(append([]string{}, expired...), foreign...) {
		full := filepath.Join(directory, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(t, os.WriteFile(full, []byte("old"), 0o600))
		setAge(t, full, maxDirectoryAge+time.Hour)
	}
	require.NoError(t, store.Write(t.Context(), testKey(4), []byte("new")))
	for _, name := range expired {
		assert.NoFileExists(t, filepath.Join(directory, name))
	}
	for _, name := range append(foreign, testKey(4)) {
		assert.FileExists(t, filepath.Join(directory, name))
	}
}

func TestDirectoryCancelledWriteEvictsNothing(t *testing.T) {
	store, directory := openTestDirectory(t)
	store.maxBytes = 4
	require.NoError(t, store.Write(t.Context(), testKey(1), []byte("keep")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, store.Write(ctx, testKey(2), []byte("drop")), context.Canceled)
	assert.FileExists(t, filepath.Join(directory, testKey(1)))
}

func TestDirectoryRefusesAccessByOtherUsers(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "shared")
	require.NoError(t, os.Mkdir(directory, 0o700))
	for _, mode := range []os.FileMode{0o750, 0o705, 0o777} {
		require.NoError(t, os.Chmod(directory, mode))
		_, err := openDirectory(directory)
		require.ErrorContains(t, err, "must not grant group or other access", mode.String())
	}
}
