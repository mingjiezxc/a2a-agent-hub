// Package kagent mirrors a kagent deployment into the hub agent directory.
//
// Discovery is read-only: the hub lists the kagent custom resources through the
// Kubernetes API with the in-cluster ServiceAccount, then registers the agents
// and talks to kagent-controller directly (no per-agent gateway key).
package kagent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ServiceAccount directory mounted by Kubernetes into every pod.
const serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// apiGroupVersion is the kagent CRD group/version used for discovery.
const apiGroupVersion = "/apis/api.kagent.dev/v1alpha3"

// maxListBody bounds one list response (a namespace has few objects).
const maxListBody = 8 << 20

// ClientConfig wires one Kubernetes API client. Token is a function so a
// projected ServiceAccount token can rotate without a restart.
type ClientConfig struct {
	APIServer string
	Namespace string
	Token     func() (string, error)
	RootCAs   *x509.CertPool
	Timeout   time.Duration
}

// Lister is the narrow discovery surface the sync needs; tests inject a fake.
type Lister interface {
	List(ctx context.Context, plural string) ([]json.RawMessage, error)
}

// Client talks to the Kubernetes API with a bearer token.
type Client struct {
	base      *url.URL
	namespace string
	token     func() (string, error)
	http      *http.Client
}

// InClusterAvailable reports whether the pod has a projected ServiceAccount.
func InClusterAvailable() bool {
	_, err := os.Stat(filepath.Join(serviceAccountDir, "token"))
	return err == nil
}

// NewInClusterClient builds a client from the pod ServiceAccount.
func NewInClusterClient(namespace string, timeout time.Duration) (*Client, error) {
	tokenPath := filepath.Join(serviceAccountDir, "token")
	caPath := filepath.Join(serviceAccountDir, "ca.crt")
	if _, err := os.Stat(tokenPath); err != nil {
		return nil, fmt.Errorf("未在 Kubernetes 集群内运行（缺少 ServiceAccount 令牌）: %w", err)
	}
	host := strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_HOST"))
	port := strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_PORT"))
	if host == "" {
		host = "kubernetes.default.svc"
	}
	if port == "" {
		port = "443"
	}
	pool := x509.NewCertPool()
	if raw, err := os.ReadFile(caPath); err == nil {
		pool.AppendCertsFromPEM(raw)
	}
	return NewClient(ClientConfig{
		APIServer: "https://" + net.JoinHostPort(host, port),
		Namespace: namespace,
		Token: func() (string, error) {
			raw, err := os.ReadFile(tokenPath)
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(string(raw)), nil
		},
		RootCAs: pool,
		Timeout: timeout,
	})
}

// NewClient validates cfg and builds an HTTPS client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base, err := url.Parse(strings.TrimSpace(cfg.APIServer))
	if err != nil || base.Host == "" || base.Scheme != "https" {
		return nil, fmt.Errorf("kube API 地址必须是 https 绝对地址")
	}
	if base.User != nil {
		return nil, fmt.Errorf("kube API 地址不允许携带凭据")
	}
	namespace := strings.TrimSpace(cfg.Namespace)
	if namespace == "" {
		return nil, fmt.Errorf("kagent 命名空间不能为空")
	}
	if cfg.Token == nil {
		return nil, fmt.Errorf("kube API 令牌不可用")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    cfg.RootCAs,
			MinVersion: tls.VersionTLS12,
		},
		ForceAttemptHTTP2: true,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
	return &Client{
		base:      base,
		namespace: namespace,
		token:     cfg.Token,
		http:      &http.Client{Timeout: timeout, Transport: transport},
	}, nil
}

// List returns every object of a namespaced kagent resource (following
// pagination). Unknown resource plural names yield the API's 404.
func (c *Client) List(ctx context.Context, plural string) ([]json.RawMessage, error) {
	plural = strings.TrimSpace(plural)
	if plural == "" {
		return nil, fmt.Errorf("kagent 资源类型为空")
	}
	var out []json.RawMessage
	continueToken := ""
	for page := 0; page < 20; page++ {
		path := apiGroupVersion + "/namespaces/" + url.PathEscape(c.namespace) + "/" + plural
		query := url.Values{}
		query.Set("limit", "500")
		if continueToken != "" {
			query.Set("continue", continueToken)
		}
		body, err := c.get(ctx, path+"?"+query.Encode())
		if err != nil {
			return nil, err
		}
		var page struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("解析 kube API 响应失败: %w", err)
		}
		out = append(out, page.Items...)
		if page.Metadata.Continue == "" {
			return out, nil
		}
		continueToken = page.Metadata.Continue
	}
	return out, fmt.Errorf("kube API 分页超过上限（%s）", plural)
}

func (c *Client) get(ctx context.Context, pathAndQuery string) ([]byte, error) {
	token, err := c.token()
	if err != nil {
		return nil, fmt.Errorf("读取 kube API 令牌失败: %w", err)
	}
	if token == "" {
		return nil, fmt.Errorf("kube API 令牌为空")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.Scheme+"://"+c.base.Host+pathAndQuery, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "a2a-agent-hub")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("访问 kube API 失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxListBody))
	if err != nil {
		return nil, fmt.Errorf("读取 kube API 响应失败: %w", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}
	return nil, kubeError(resp.StatusCode, body)
}

func kubeError(status int, body []byte) error {
	detail := strings.TrimSpace(string(body))
	if len(detail) > 300 {
		detail = detail[:300]
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("kube API 认证失败（401）：ServiceAccount 令牌无效或已过期")
	case http.StatusForbidden:
		return fmt.Errorf("kube API 拒绝访问（403）：ServiceAccount 缺少 api.kagent.dev 的 list 权限")
	case http.StatusNotFound:
		return fmt.Errorf("kube API 未找到资源（404）：命名空间或 kagent CRD 不存在")
	default:
		return fmt.Errorf("kube API 返回 %d：%s", status, detail)
	}
}
