package attachments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// s3Fake serves Put/Get/Delete on path-style URLs and records requests.
type s3Fake struct {
	mu       sync.Mutex
	objects  map[string][]byte
	requests []recordedRequest
}

type recordedRequest struct {
	Method string
	Path   string
	Auth   string
	Hash   string
	Mime   string
}

func newS3Fake(t *testing.T) (*s3Fake, *httptest.Server) {
	t.Helper()
	f := &s3Fake{objects: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{
			Method: r.Method, Path: r.URL.EscapedPath(), Auth: r.Header.Get("Authorization"),
			Hash: r.Header.Get("X-Amz-Content-Sha256"), Mime: r.Header.Get("Content-Type"),
		})
		switch r.Method {
		case http.MethodPut:
			f.objects[r.URL.Path] = body
			f.mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := f.objects[r.URL.Path]
			f.mu.Unlock()
			if !ok {
				http.Error(w, "NoSuchKey", http.StatusNotFound)
				return
			}
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(f.objects, r.URL.Path)
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			f.mu.Unlock()
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func TestS3StoreRoundTrip(t *testing.T) {
	fake, srv := newS3Fake(t)
	fixed := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store, err := NewS3Store(S3Options{
		Endpoint: srv.URL, Region: "us-east-1", AccessKey: "AK", SecretKey: "SK",
		Now: func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	payload := []byte("hello s3")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	if err := store.Put(context.Background(), "a2a-hub-attachments", "lark/app/2026/12/att_1/报告.pdf", strings.NewReader(string(payload)), int64(len(payload)), hash, "application/pdf"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	body, err := store.Open(context.Background(), "a2a-hub-attachments", "lark/app/2026/12/att_1/报告.pdf")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, _ := io.ReadAll(body)
	_ = body.Close()
	if string(got) != string(payload) {
		t.Fatalf("read back = %q", got)
	}
	if err := store.Delete(context.Background(), "a2a-hub-attachments", "lark/app/2026/12/att_1/报告.pdf"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(fake.requests))
	}
	put := fake.requests[0]
	if put.Method != http.MethodPut {
		t.Fatalf("method = %q", put.Method)
	}
	wantPath := "/a2a-hub-attachments/lark/app/2026/12/att_1/%E6%8A%A5%E5%91%8A.pdf"
	if put.Path != wantPath {
		t.Fatalf("path = %q, want %q", put.Path, wantPath)
	}
	if !strings.HasPrefix(put.Auth, "AWS4-HMAC-SHA256 Credential=AK/20261221/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=") {
		t.Fatalf("authorization = %q", put.Auth)
	}
	if put.Hash != hash || put.Mime != "application/pdf" {
		t.Fatalf("hash=%q mime=%q", put.Hash, put.Mime)
	}
	if got := verifySigV4(srv.URL, put.Method, wantPath, put.Hash, put.Auth, "SK", fixed); !got {
		t.Fatal("signature did not verify against an independent implementation")
	}
	get := fake.requests[1]
	if get.Method != http.MethodGet || get.Hash != emptyPayloadSHA256 {
		t.Fatalf("get = %+v", get)
	}
	if !verifySigV4(srv.URL, get.Method, wantPath, get.Hash, get.Auth, "SK", fixed) {
		t.Fatal("GET signature did not verify")
	}
}

// verifySigV4 independently recomputes the canonical request signature for
// the subset of signing this client uses (host header + path style).
func verifySigV4(endpoint, method, escapedPath, payloadHash, auth, secret string, now time.Time) bool {
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	host := strings.TrimPrefix(strings.TrimPrefix(endpoint, "http://"), "https://")
	canonicalHeaders := "host:" + host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{method, escapedPath, "", canonicalHeaders, signedHeaders, payloadHash}, "\n")
	sum := sha256.Sum256([]byte(canonical))
	scope := dateStamp + "/us-east-1/s3/aws4_request"
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(sum[:])}, "\n")
	hm := func(key []byte, data string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(data))
		return h.Sum(nil)
	}
	key := hm([]byte("AWS4"+secret), dateStamp)
	key = hm(key, "us-east-1")
	key = hm(key, "s3")
	key = hm(key, "aws4_request")
	want := hex.EncodeToString(hm(key, stringToSign))
	return strings.HasSuffix(auth, "Signature="+want)
}

func TestS3StoreSurfacesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `<Error><Code>AccessDenied</Code></Error>`, http.StatusForbidden)
	}))
	defer srv.Close()
	store, err := NewS3Store(S3Options{Endpoint: srv.URL, AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	if err := store.Put(context.Background(), "b", "k", strings.NewReader("x"), 1, emptyPayloadSHA256, "text/plain"); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("Put error = %v", err)
	}
	if _, err := store.Open(context.Background(), "b", "k"); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("Open error = %v", err)
	}
}

func TestS3StoreEndpointWithPathPrefix(t *testing.T) {
	fake, srv := newS3Fake(t)
	store, err := NewS3Store(S3Options{
		Endpoint: srv.URL + "/s3prefix", Region: "us-east-1", AccessKey: "AK", SecretKey: "SK",
		Now: func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	payload := []byte("prefix bytes")
	if err := store.Put(context.Background(), "bkt", "k/x.txt", strings.NewReader(string(payload)), int64(len(payload)), emptyPayloadSHA256, "text/plain"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	fake.mu.Lock()
	req := fake.requests[0]
	fake.mu.Unlock()
	if req.Path != "/s3prefix/bkt/k/x.txt" {
		t.Fatalf("wire path = %q, want /s3prefix/bkt/k/x.txt", req.Path)
	}
	if !strings.Contains(req.Auth, "Signature=") {
		t.Fatalf("missing signature: %q", req.Auth)
	}
}

func TestS3StorePutZeroBytesUsesExplicitLength(t *testing.T) {
	var gotLen int64 = -1
	var gotChunked bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLen = r.ContentLength
		gotChunked = len(r.TransferEncoding) > 0
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	store, err := NewS3Store(S3Options{Endpoint: srv.URL, AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	if err := store.Put(context.Background(), "b", "empty", strings.NewReader(""), 0, emptyPayloadSHA256, "text/plain"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if gotLen != 0 || gotChunked {
		t.Fatalf("content-length=%d chunked=%v, want 0 / false", gotLen, gotChunked)
	}
}

func TestNewS3StoreRejectsBadEndpoint(t *testing.T) {
	if _, err := NewS3Store(S3Options{Endpoint: "ftp://x"}); err == nil {
		t.Fatal("accepted non-http endpoint")
	}
	if _, err := NewS3Store(S3Options{Endpoint: "::bad"}); err == nil {
		t.Fatal("accepted unparsable endpoint")
	}
}
