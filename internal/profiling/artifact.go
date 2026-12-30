package profiling

import (
	"context"
	"fmt"
	"regexp"
	"time"
)

type Type string

const (
	TypeCPU        Type = "cpu"
	TypeAllocSpace Type = "alloc_space"
	TypeInuseSpace Type = "inuse_space"
)

const (
	KeyRoot         = "v1"
	keySuffix       = ".pb.gz"
	schemaVersion   = "weave.router.profile.v1"
	partitionLayout = "2006/01/02/15"
	startLayout     = "20060102T150405.000Z"
)

type Store interface {
	Write(ctx context.Context, key string, payload []byte) error
}

type Identity struct {
	Environment string
	Service     string
	Revision    string
	Commit      string
	Instance    string
}

const keySegment = `[a-z0-9][a-z0-9.-]{0,62}`

var (
	keySegmentPattern = regexp.MustCompile(`^` + keySegment + `$`)
	objectKeyPattern  = regexp.MustCompile(`^` + KeyRoot + `/` + keySegment + `/` + keySegment + `/(cpu|alloc_space|inuse_space)/\d{4}/\d{2}/\d{2}/\d{2}/\d{8}T\d{6}\.\d{3}Z_\d+(_` + keySegment + `){3}\.pb\.gz$`)
)

func IsObjectKey(name string) bool {
	return objectKeyPattern.MatchString(name)
}

func (i Identity) validate() error {
	for _, segment := range []struct{ name, value string }{
		{"environment", i.Environment},
		{"service", i.Service},
		{"revision", i.Revision},
		{"commit", i.Commit},
		{"instance", i.Instance},
	} {
		if !keySegmentPattern.MatchString(segment.value) {
			return fmt.Errorf("profiling %s %q must match %s", segment.name, segment.value, keySegmentPattern)
		}
	}
	return nil
}

func (i Identity) objectKey(profileType Type, start time.Time, window time.Duration) string {
	start = start.UTC()
	return fmt.Sprintf("%s/%s/%s/%s/%s/%s_%d_%s_%s_%s%s",
		KeyRoot, i.Environment, i.Service, profileType, start.Format(partitionLayout),
		start.Format(startLayout), window.Milliseconds(), i.Revision, i.Commit, i.Instance, keySuffix)
}
