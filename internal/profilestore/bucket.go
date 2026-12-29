package profilestore

import (
	"context"
	"fmt"
	"path"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"
)

type bucketStore struct {
	client *storage.Client
	bucket *storage.BucketHandle
	prefix string
}

func openBucket(ctx context.Context, location Location, options ...option.ClientOption) (*bucketStore, error) {
	client, err := storage.NewClient(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("create profile storage client: %w", err)
	}
	return &bucketStore{client: client, bucket: client.Bucket(location.bucket), prefix: location.path}, nil
}

func (b *bucketStore) Write(ctx context.Context, key string, payload []byte) error {
	writer := b.bucket.Object(path.Join(b.prefix, key)).If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	writer.ChunkSize = 0
	writer.ContentType = "application/octet-stream"
	if _, err := writer.Write(payload); err != nil {
		_ = writer.Close()
		return fmt.Errorf("upload profile: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finish profile upload: %w", err)
	}
	return nil
}
