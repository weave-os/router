package profilestore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLocationAcceptsBucketAndDirectory(t *testing.T) {
	valid := map[string]Location{
		"gs://bucket/profiles/router/":    {scheme: schemeBucket, bucket: "bucket", path: "profiles/router"},
		"file:///var/lib/router-profiles": {scheme: schemeDirectory, path: "/var/lib/router-profiles"},
	}
	for uri, want := range valid {
		got, err := ParseLocation(uri)
		require.NoError(t, err, uri)
		assert.Equal(t, want, got, uri)
	}
}

func TestParseLocationRejectsAmbiguousURIs(t *testing.T) {
	for _, uri := range []string{"", "relative/dir", "file://host/dir", "gs:///prefix", "http://bucket/x", "gs://bucket/p?x=1", "gs://user@bucket/p"} {
		_, err := ParseLocation(uri)
		assert.Error(t, err, uri)
	}
}

func TestParseLocationErrorsNeverRepeatTheURI(t *testing.T) {
	for _, uri := range []string{"gs://user:hunter2@bucket/p\x7f", "gs://user:hunter2@bucket/p", "https://bucket/p?token=hunter2", "gs://bucket/%zz?token=hunter2"} {
		_, err := ParseLocation(uri)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "hunter2")
	}
}
