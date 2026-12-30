package profilestore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"weave-os/router/internal/profiling"
)

const (
	directoryPermissions = 0o700
	filePermissions      = 0o600
	partialSuffix        = ".partial"
	maxDirectoryBytes    = 512 << 20
	maxDirectoryAge      = 14 * 24 * time.Hour
)

type directoryStore struct {
	root     *os.Root
	maxBytes int64
	maxAge   time.Duration
}

func openDirectory(directory string) (*directoryStore, error) {
	if err := os.MkdirAll(directory, directoryPermissions); err != nil {
		return nil, fmt.Errorf("create profile directory: %w", err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("open profile directory: %w", err)
	}
	info, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("inspect profile directory: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		_ = root.Close()
		return nil, errors.New("profile directory must not grant group or other access")
	}
	return &directoryStore{root: root, maxBytes: maxDirectoryBytes, maxAge: maxDirectoryAge}, nil
}

func (d *directoryStore) Write(ctx context.Context, key string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := d.root.Lstat(key); err == nil {
		return fmt.Errorf("publish profile: %w", fs.ErrExist)
	}
	if err := d.removeExcess(int64(len(payload))); err != nil {
		return fmt.Errorf("apply profile directory limits: %w", err)
	}
	if err := d.root.MkdirAll(path.Dir(key), directoryPermissions); err != nil {
		return fmt.Errorf("create profile partition: %w", err)
	}
	partial := key + partialSuffix
	file, err := d.root.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePermissions)
	if err != nil {
		return fmt.Errorf("create profile: %w", err)
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		_ = d.root.Remove(partial)
		return fmt.Errorf("write profile: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = d.root.Remove(partial)
		return fmt.Errorf("close profile: %w", err)
	}
	if err := d.root.Link(partial, key); err != nil {
		_ = d.root.Remove(partial)
		return fmt.Errorf("publish profile: %w", err)
	}
	if err := d.root.Remove(partial); err != nil {
		return fmt.Errorf("finalize profile: %w", err)
	}
	return nil
}

type storedFile struct {
	name     string
	size     int64
	modified time.Time
}

func (d *directoryStore) removeExcess(incoming int64) error {
	if incoming > d.maxBytes {
		return fmt.Errorf("incoming profile exceeds %d-byte directory limit", d.maxBytes)
	}
	stored, err := d.storedFiles()
	if err != nil {
		return err
	}
	slices.SortFunc(stored, func(a, b storedFile) int { return a.modified.Compare(b.modified) })
	total := incoming
	for _, file := range stored {
		total += file.size
	}
	oldestKept := time.Now().Add(-d.maxAge)
	for _, file := range stored {
		if total <= d.maxBytes && file.modified.After(oldestKept) {
			return nil
		}
		if err := d.root.Remove(file.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		total -= file.size
		for parent := path.Dir(file.name); parent != "."; parent = path.Dir(parent) {
			if d.root.Remove(parent) != nil {
				break
			}
		}
	}
	return nil
}

func (d *directoryStore) storedFiles() ([]storedFile, error) {
	var stored []storedFile
	err := fs.WalkDir(d.root.FS(), profiling.KeyRoot, func(name string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, fs.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if !entry.Type().IsRegular() || !profiling.IsObjectKey(strings.TrimSuffix(name, partialSuffix)) {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		stored = append(stored, storedFile{name: name, size: info.Size(), modified: info.ModTime()})
		return nil
	})
	return stored, err
}
