package lark

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// resourceFakeServer serves the tenant token and message resource endpoints.
type resourceFakeServer struct {
	*httptest.Server
	mu          sync.Mutex
	downloads   []string
	tokens      int
	failFirst   bool
	firstFailed bool
	body        []byte
	disposition string
	contentType string
	errCode     int
	errMsg      string
}

func newResourceFakeServer(t *testing.T) *resourceFakeServer {
	t.Helper()
	f := &resourceFakeServer{
		body:        []byte("file-bytes"),
		disposition: `attachment; filename*=UTF-8''%E6%8A%A5%E5%91%8A.pdf`,
		contentType: "application/pdf; charset=binary",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.tokens++
		f.mu.Unlock()
		writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t-res", "expire": 7200})
	})
	mux.HandleFunc("GET /open-apis/im/v1/messages/{messageID}/resources/{fileKey}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.downloads = append(f.downloads, r.PathValue("messageID")+":"+r.PathValue("fileKey")+":"+r.URL.Query().Get("type")+":"+r.Header.Get("Authorization"))
		errCode, errMsg := f.errCode, f.errMsg
		failFirst := f.failFirst && !f.firstFailed
		failCode := errCode
		if failCode == 0 {
			failCode = 99991663
		}
		if failFirst {
			f.firstFailed = true
		}
		f.mu.Unlock()
		if failFirst {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSONBody(w, map[string]any{"code": failCode, "msg": "invalid tenant token"})
			return
		}
		if errCode != 0 && !f.failFirst {
			w.WriteHeader(http.StatusBadRequest)
			writeJSONBody(w, map[string]any{"code": errCode, "msg": errMsg})
			return
		}
		if r.Header.Get("Authorization") != "Bearer t-res" {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSONBody(w, map[string]any{"code": 99991663, "msg": "invalid tenant token"})
			return
		}
		w.Header().Set("Content-Disposition", f.disposition)
		w.Header().Set("Content-Type", f.contentType)
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write(f.body)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func TestDefaultResourceDownloaderStreamsBody(t *testing.T) {
	srv := newResourceFakeServer(t)
	client, err := newSDKClient("cli_test", "test-secret", srv.URL, 0)
	if err != nil {
		t.Fatalf("newSDKClient: %v", err)
	}
	rt := &AppRuntime{
		App:         domain.LarkApp{ID: "la_1", AppID: "cli_test"},
		Client:      client,
		Secret:      "test-secret",
		OpenBaseURL: srv.URL,
	}
	d := newDefaultResourceDownloader()
	res, err := d.DownloadResource(context.Background(), rt, "om_1", "file_1", "file")
	if err != nil {
		t.Fatalf("DownloadResource: %v", err)
	}
	data, _ := io.ReadAll(res.Body)
	if err := res.Body.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if string(data) != "file-bytes" {
		t.Fatalf("body = %q", data)
	}
	if res.Name != "报告.pdf" || res.MIME != "application/pdf" || res.Size != 10 {
		t.Fatalf("resource = name %q mime %q size %d", res.Name, res.MIME, res.Size)
	}
	if len(srv.downloads) != 1 || !strings.HasPrefix(srv.downloads[0], "om_1:file_1:file:Bearer t-res") {
		t.Fatalf("downloads = %+v", srv.downloads)
	}
	if srv.tokens != 1 {
		t.Fatalf("tokens minted = %d", srv.tokens)
	}
	// A second download reuses the cached token.
	res2, err := d.DownloadResource(context.Background(), rt, "om_1", "img_1", "image")
	if err != nil {
		t.Fatalf("second DownloadResource: %v", err)
	}
	_, _ = io.Copy(io.Discard, res2.Body)
	_ = res2.Body.Close()
	if srv.tokens != 1 {
		t.Fatalf("tokens minted after cache = %d, want 1", srv.tokens)
	}
	if !strings.Contains(srv.downloads[1], ":img_1:image:") {
		t.Fatalf("downloads = %+v", srv.downloads)
	}
}

func TestDefaultResourceDownloaderRetriesInvalidToken(t *testing.T) {
	srv := newResourceFakeServer(t)
	srv.failFirst = true
	client, _ := newSDKClient("cli_test", "test-secret", srv.URL, 0)
	rt := &AppRuntime{App: domain.LarkApp{AppID: "cli_test"}, Client: client, Secret: "test-secret", OpenBaseURL: srv.URL}
	d := newDefaultResourceDownloader()
	res, err := d.DownloadResource(context.Background(), rt, "om_1", "file_1", "file")
	if err != nil {
		t.Fatalf("DownloadResource: %v", err)
	}
	_ = res.Body.Close()
	if len(srv.downloads) != 2 {
		t.Fatalf("download attempts = %d, want 2", len(srv.downloads))
	}
	if srv.tokens != 2 {
		t.Fatalf("tokens minted = %d, want 2 after invalidation", srv.tokens)
	}
}

func TestDefaultResourceDownloaderRetriesAlternateInvalidTokenCode(t *testing.T) {
	srv := newResourceFakeServer(t)
	srv.failFirst = true
	srv.errCode = 99991661
	srv.errMsg = "invalid tenant token"
	client, _ := newSDKClient("cli_test", "test-secret", srv.URL, 0)
	rt := &AppRuntime{App: domain.LarkApp{AppID: "cli_test"}, Client: client, Secret: "test-secret", OpenBaseURL: srv.URL}
	d := newDefaultResourceDownloader()
	res, err := d.DownloadResource(context.Background(), rt, "om_1", "file_1", "file")
	if err != nil {
		t.Fatalf("DownloadResource: %v", err)
	}
	_ = res.Body.Close()
	if len(srv.downloads) != 2 {
		t.Fatalf("download attempts = %d, want 2", len(srv.downloads))
	}
}

func TestDefaultResourceDownloaderSurfacesPermissionError(t *testing.T) {
	srv := newResourceFakeServer(t)
	srv.errCode = 234038
	srv.errMsg = "message restricted"
	client, _ := newSDKClient("cli_test", "test-secret", srv.URL, 0)
	rt := &AppRuntime{App: domain.LarkApp{AppID: "cli_test"}, Client: client, Secret: "test-secret", OpenBaseURL: srv.URL}
	d := newDefaultResourceDownloader()
	_, err := d.DownloadResource(context.Background(), rt, "om_1", "file_1", "file")
	if err == nil || !strings.Contains(err.Error(), "code=234038") || !strings.Contains(err.Error(), "message restricted") {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultResourceDownloaderValidatesInputs(t *testing.T) {
	d := newDefaultResourceDownloader()
	if _, err := d.DownloadResource(context.Background(), nil, "om_1", "k", "file"); err == nil {
		t.Fatal("nil runtime accepted")
	}
	rt := &AppRuntime{App: domain.LarkApp{AppID: "cli_test"}, Secret: "s", OpenBaseURL: "http://127.0.0.1:1"}
	if _, err := d.DownloadResource(context.Background(), rt, "", "k", "file"); err == nil {
		t.Fatal("empty message id accepted")
	}
}
