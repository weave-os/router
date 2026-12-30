package profilestore

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"google.golang.org/api/option"

	"weave-os/router/internal/profiling"
)

type scheme string

const (
	schemeDirectory scheme = "file"
	schemeBucket    scheme = "gs"
)

type Location struct {
	scheme scheme
	bucket string
	path   string
}

func ParseLocation(uri string) (Location, error) {
	parsed, err := url.Parse(uri)
	if err != nil {
		return Location{}, errors.New("profile store URI is malformed")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return Location{}, fmt.Errorf("profile store URI must hold only a scheme, bucket and path")
	}
	location := Location{scheme: scheme(parsed.Scheme), bucket: parsed.Host, path: parsed.Path}
	switch {
	case location.scheme == schemeDirectory && location.bucket == "" && filepath.IsAbs(location.path):
		return location, nil
	case location.scheme == schemeBucket && location.bucket != "":
		location.path = strings.Trim(location.path, "/")
		return location, nil
	}
	return Location{}, fmt.Errorf("profile store URI must be gs://bucket/prefix or file:///absolute/directory")
}

func Open(ctx context.Context, location Location, options ...option.ClientOption) (profiling.Store, func() error, error) {
	if location.scheme == schemeDirectory {
		directory, err := openDirectory(location.path)
		if err != nil {
			return nil, nil, err
		}
		return directory, directory.root.Close, nil
	}
	bucket, err := openBucket(ctx, location, options...)
	if err != nil {
		return nil, nil, err
	}
	return bucket, bucket.client.Close, nil
}
