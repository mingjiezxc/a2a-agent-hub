package attachments

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
)

// fakeStore is an in-memory Store for service tests.
type fakeStore struct {
	mu       sync.Mutex
	objects  map[string][]byte
	puts     int
	putErr   error
	openErr  error
	delCalls int
	lastSize int64
	lastHash string
	lastMime string
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: make(map[string][]byte)}
}

func (f *fakeStore) key(bucket, key string) string { return bucket + "/" + key }

func (f *fakeStore) Put(_ context.Context, bucket, key string, body io.Reader, size int64, sha256Hex, contentType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	if f.putErr != nil {
		return f.putErr
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.objects[f.key(bucket, key)] = data
	f.lastSize = size
	f.lastHash = sha256Hex
	f.lastMime = contentType
	return nil
}

func (f *fakeStore) Open(_ context.Context, bucket, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return nil, f.openErr
	}
	data, ok := f.objects[f.key(bucket, key)]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), data...))), nil
}

func (f *fakeStore) Delete(_ context.Context, bucket, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delCalls++
	delete(f.objects, f.key(bucket, key))
	return nil
}

func (f *fakeStore) get(bucket, key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.objects[f.key(bucket, key)]
	return append([]byte(nil), data...), ok
}

// enabledConfig returns a Config with attachment storage configured.
func enabledConfig() *config.Config {
	return &config.Config{
		AttachmentsS3Endpoint:      "http://rustfs.ate-system.svc:9000",
		AttachmentsS3Bucket:        "a2a-hub-attachments",
		AttachmentsS3Region:        "us-east-1",
		AttachmentsS3Prefix:        "lark",
		AttachmentsS3AccessKey:     "test-key",
		AttachmentsS3SecretKey:     "test-secret",
		AttachmentsMaxBytes:        50 << 20,
		AttachmentsInlineMaxBytes:  2 << 20,
		AttachmentsInlineTotalSize: 6 << 20,
	}
}

var _ = http.MethodGet
