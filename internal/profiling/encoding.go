package profiling

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/google/pprof/profile"
)

const (
	maxCompressedBytes   = 4 << 20
	maxUncompressedBytes = 32 << 20
)

var typeColumns = map[Type][]string{
	TypeCPU:        {"samples", "cpu"},
	TypeAllocSpace: {"alloc_objects", "alloc_space"},
	TypeInuseSpace: {"inuse_objects", "inuse_space"},
}

type capture struct {
	profileType Type
	start       time.Time
	window      time.Duration
	samples     *profile.Profile
}

func parseRuntimeProfile(raw []byte) (*profile.Profile, error) {
	if len(raw) > maxCompressedBytes {
		return nil, fmt.Errorf("runtime profile is %d bytes compressed, limit %d", len(raw), maxCompressedBytes)
	}
	parsed, err := profile.ParseData(raw)
	if err != nil {
		return nil, fmt.Errorf("parse runtime profile: %w", err)
	}
	return parsed, nil
}

func stacksOnly(source *profile.Profile, profileType Type) (*profile.Profile, error) {
	columns := make([]int, 0, len(typeColumns[profileType]))
	selected := &profile.Profile{
		Mapping:    source.Mapping,
		Location:   source.Location,
		Function:   source.Function,
		PeriodType: source.PeriodType,
		Period:     source.Period,
	}
	for _, name := range typeColumns[profileType] {
		column := slices.IndexFunc(source.SampleType, func(sampleType *profile.ValueType) bool { return sampleType.Type == name })
		if column < 0 {
			return nil, fmt.Errorf("runtime profile has no %s column", name)
		}
		columns = append(columns, column)
		selected.SampleType = append(selected.SampleType, source.SampleType[column])
	}
	selected.Sample = make([]*profile.Sample, 0, len(source.Sample))
	for _, sample := range source.Sample {
		values := make([]int64, len(columns))
		for i, column := range columns {
			values[i] = sample.Value[column]
		}
		selected.Sample = append(selected.Sample, &profile.Sample{Location: sample.Location, Value: values})
	}
	return profile.Merge([]*profile.Profile{selected})
}

func (i Identity) encode(captured capture) ([]byte, error) {
	captured.samples.TimeNanos = captured.start.UnixNano()
	captured.samples.DurationNanos = captured.window.Nanoseconds()
	captured.samples.DefaultSampleType = string(captured.profileType)
	captured.samples.Comments = []string{
		"schema=" + schemaVersion,
		"environment=" + i.Environment,
		"service=" + i.Service,
		"revision=" + i.Revision,
		"commit=" + i.Commit,
		"instance=" + i.Instance,
		"go_version=" + runtime.Version(),
		"goos=" + runtime.GOOS,
		"goarch=" + runtime.GOARCH,
		fmt.Sprintf("gomaxprocs=%d", runtime.GOMAXPROCS(0)),
	}
	var raw bytes.Buffer
	if err := captured.samples.WriteUncompressed(&raw); err != nil {
		return nil, fmt.Errorf("encode profile: %w", err)
	}
	if raw.Len() > maxUncompressedBytes {
		return nil, fmt.Errorf("profile is %d bytes uncompressed, limit %d", raw.Len(), maxUncompressedBytes)
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(raw.Bytes()); err != nil {
		return nil, fmt.Errorf("compress profile: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("compress profile: %w", err)
	}
	if compressed.Len() > maxCompressedBytes {
		return nil, fmt.Errorf("profile is %d bytes compressed, limit %d", compressed.Len(), maxCompressedBytes)
	}
	return compressed.Bytes(), nil
}
