package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
)

const (
	// defaultResourceDownloadTimeout bounds one streaming resource download.
	// Attachments are bounded well below this; a generous timeout only guards
	// a stalled connection.
	defaultResourceDownloadTimeout = 5 * time.Minute
	// tokenExpirySafety is subtracted from the token TTL so a cached token is
	// never used within its last minute.
	tokenExpirySafety = 60 * time.Second
	// maxResourceErrorBody bounds the error JSON read from a failed download.
	maxResourceErrorBody = 64 << 10
	// invalidTenantTokenCode is the Lark error code meaning the cached tenant
	// token must be discarded and re-minted once.
	invalidTenantTokenCode = 99991663
)

func isInvalidTokenCode(code int) bool {
	switch code {
	case 99991661, invalidTenantTokenCode, 99991664, 99991665:
		return true
	default:
		return false
	}
}

// DownloadedResource is one streaming message resource from the Lark API.
type DownloadedResource struct {
	Body io.ReadCloser
	Name string
	MIME string
	Size int64
}

// ResourceDownloader streams an image/file referenced by one message.
type ResourceDownloader interface {
	DownloadResource(ctx context.Context, rt *AppRuntime, messageID, fileKey, resourceType string) (DownloadedResource, error)
}

// defaultResourceDownloader downloads message resources with a tenant token
// minted from the app's credentials. It streams the body directly (rather than
// using the SDK's buffered GetMessageResource) so large attachments do not have
// to fit in memory.
type defaultResourceDownloader struct {
	client *http.Client
	now    func() time.Time

	mu     sync.Mutex
	tokens map[string]cachedToken
}

type cachedToken struct {
	token     string
	expiresAt time.Time
}

func newDefaultResourceDownloader() *defaultResourceDownloader {
	return &defaultResourceDownloader{
		client: &http.Client{},
		now:    time.Now,
		tokens: make(map[string]cachedToken),
	}
}

// tokenCacheKey scopes a cached token to one app credential.
func tokenCacheKey(rt *AppRuntime) string {
	if rt == nil {
		return ""
	}
	return rt.App.AppID + "|" + rt.Secret
}

func (d *defaultResourceDownloader) tenantToken(ctx context.Context, rt *AppRuntime) (string, error) {
	if rt == nil || rt.App.AppID == "" || rt.Secret == "" {
		return "", fmt.Errorf("lark resource.download: app credentials are not available")
	}
	key := tokenCacheKey(rt)
	d.mu.Lock()
	if cached, ok := d.tokens[key]; ok && d.now().Before(cached.expiresAt) {
		token := cached.token
		d.mu.Unlock()
		return token, nil
	}
	d.mu.Unlock()

	if rt.Client != nil {
		// Prefer the SDK token endpoint (honours its configured OpenBaseURL)
		// so tests pointing the client at an httptest server keep working.
		resp, err := rt.Client.GetTenantAccessTokenBySelfBuiltApp(ctx, &larkcore.SelfBuiltTenantAccessTokenReq{
			AppID: rt.App.AppID, AppSecret: rt.Secret,
		})
		if err != nil {
			return "", fmt.Errorf("lark resource.download: tenant token: %w", err)
		}
		if resp == nil || resp.Code != 0 || resp.TenantAccessToken == "" {
			code, msg := 0, "empty response"
			if resp != nil {
				code, msg = resp.Code, resp.Msg
			}
			return "", larkAPIError("resource.download.token", code, msg, "")
		}
		d.cacheToken(key, resp.TenantAccessToken, resp.Expire)
		return resp.TenantAccessToken, nil
	}

	baseURL := strings.TrimRight(rt.OpenBaseURL, "/")
	if baseURL == "" {
		return "", fmt.Errorf("lark resource.download: no open base url")
	}
	body, _ := json.Marshal(map[string]string{"app_id": rt.App.AppID, "app_secret": rt.Secret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/open-apis/auth/v3/tenant_access_token/internal", strings.NewReader(string(body)))
	if err != nil {
		return "", fmt.Errorf("lark resource.download: tenant token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := d.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("lark resource.download: tenant token: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("lark resource.download: decode tenant token: %w", err)
	}
	if parsed.Code != 0 || parsed.TenantAccessToken == "" {
		return "", larkAPIError("resource.download.token", parsed.Code, parsed.Msg, "")
	}
	d.cacheToken(key, parsed.TenantAccessToken, parsed.Expire)
	return parsed.TenantAccessToken, nil
}

func (d *defaultResourceDownloader) cacheToken(key, token string, expireSeconds int) {
	ttl := time.Duration(expireSeconds)*time.Second - tokenExpirySafety
	if ttl < time.Minute {
		ttl = time.Minute
	}
	d.mu.Lock()
	d.tokens[key] = cachedToken{token: token, expiresAt: d.now().Add(ttl)}
	d.mu.Unlock()
}

func (d *defaultResourceDownloader) invalidateToken(key string) {
	d.mu.Lock()
	delete(d.tokens, key)
	d.mu.Unlock()
}

// DownloadResource downloads one message resource. resourceType is "image" for
// image keys and "file" for everything else.
func (d *defaultResourceDownloader) DownloadResource(ctx context.Context, rt *AppRuntime, messageID, fileKey, resourceType string) (DownloadedResource, error) {
	if rt == nil || rt.App.AppID == "" {
		return DownloadedResource{}, fmt.Errorf("lark resource.download: app runtime is unavailable")
	}
	if strings.TrimSpace(messageID) == "" || strings.TrimSpace(fileKey) == "" {
		return DownloadedResource{}, fmt.Errorf("lark resource.download: message id and file key are required")
	}
	resourceType = normalizeResourceType(resourceType)
	base := strings.TrimRight(rt.OpenBaseURL, "/")
	if base == "" {
		return DownloadedResource{}, fmt.Errorf("lark resource.download: open base url is not configured")
	}
	key := tokenCacheKey(rt)
	downloadCtx, cancel := context.WithTimeout(ctx, defaultResourceDownloadTimeout)

	for attempt := 0; attempt < 2; attempt++ {
		token, err := d.tenantToken(downloadCtx, rt)
		if err != nil {
			cancel()
			return DownloadedResource{}, err
		}
		endpoint := base +
			"/open-apis/im/v1/messages/" + url.PathEscape(messageID) +
			"/resources/" + url.PathEscape(fileKey) +
			"?type=" + url.QueryEscape(resourceType)
		req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			return DownloadedResource{}, fmt.Errorf("lark resource.download: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, respErr := d.client.Do(req)
		if respErr != nil {
			cancel()
			return DownloadedResource{}, fmt.Errorf("lark resource.download: %w", respErr)
		}
		if resp.StatusCode == http.StatusOK {
			out := DownloadedResource{
				Body: &cancelOnClose{ReadCloser: resp.Body, cancel: cancel},
				Name: sanitizeDownloadName(resp.Header.Get("Content-Disposition")),
				MIME: contentTypeOnly(resp.Header.Get("Content-Type")),
			}
			if resp.ContentLength > 0 {
				out.Size = resp.ContentLength
			}
			return out, nil
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResourceErrorBody))
		_ = resp.Body.Close()
		code, msg := parseLarkError(raw)
		if attempt == 0 && isInvalidTokenCode(code) {
			d.invalidateToken(key)
			continue
		}
		cancel()
		return DownloadedResource{}, larkAPIError("resource.download", code, msg, string(raw))
	}
	cancel()
	return DownloadedResource{}, fmt.Errorf("lark resource.download: token rejected")
}

func normalizeResourceType(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), "image") {
		return "image"
	}
	return "file"
}

// cancelOnClose cancels the per-download timeout when the body is closed.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	if c.cancel != nil {
		c.cancel()
	}
	return err
}

// parseLarkError reads the {code,msg} body of a failed Lark API call.
func parseLarkError(raw []byte) (int, string) {
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil && (payload.Code != 0 || payload.Msg != "") {
		return payload.Code, payload.Msg
	}
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return 0, msg
}

// sanitizeDownloadName extracts a safe display name from a Content-Disposition
// header, returning "" when none is present.
func sanitizeDownloadName(disposition string) string {
	disposition = strings.TrimSpace(disposition)
	if disposition == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(params["filename"])
	if name == "" {
		return ""
	}
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if name == "." || name == ".." {
		return ""
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	return strings.TrimSpace(name)
}

// contentTypeOnly strips parameters from a Content-Type header.
func contentTypeOnly(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ';'); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return strings.ToLower(v)
}
