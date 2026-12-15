// Package kube is the shared in-cluster Kubernetes API client used by Kube
// Admin. It supports discovery/list/get, server-side apply, merge patches,
// deletes and self-access reviews. It never stores cluster credentials in the
// database: the pod's projected ServiceAccount token is read on demand.
package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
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

const (
	serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"
	maxResponseBody   = 16 << 20
	fieldManager      = "a2a-agent-hub"
)

// Resource identifies one Kubernetes API resource.
type Resource struct {
	Group      string
	Version    string
	Plural     string
	Kind       string
	Namespaced bool
}

var (
	Namespaces           = Resource{Version: "v1", Plural: "namespaces", Kind: "Namespace"}
	Services             = Resource{Version: "v1", Plural: "services", Kind: "Service", Namespaced: true}
	ConfigMaps           = Resource{Version: "v1", Plural: "configmaps", Kind: "ConfigMap", Namespaced: true}
	Secrets              = Resource{Version: "v1", Plural: "secrets", Kind: "Secret", Namespaced: true}
	Deployments          = Resource{Group: "apps", Version: "v1", Plural: "deployments", Kind: "Deployment", Namespaced: true}
	Ingresses            = Resource{Group: "networking.k8s.io", Version: "v1", Plural: "ingresses", Kind: "Ingress", Namespaced: true}
	GatewayClasses       = Resource{Group: "gateway.networking.k8s.io", Version: "v1", Plural: "gatewayclasses", Kind: "GatewayClass"}
	Gateways             = Resource{Group: "gateway.networking.k8s.io", Version: "v1", Plural: "gateways", Kind: "Gateway", Namespaced: true}
	HTTPRoutes           = Resource{Group: "gateway.networking.k8s.io", Version: "v1", Plural: "httproutes", Kind: "HTTPRoute", Namespaced: true}
	KagentAgents         = Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: "agents", Kind: "Agent", Namespaced: true}
	KagentTemplates      = Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: "agenttemplates", Kind: "AgentTemplate", Namespaced: true}
	KagentModels         = Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: "modelconfigs", Kind: "ModelConfig", Namespaced: true}
	KagentMCPs           = Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: "remotemcpservers", Kind: "RemoteMCPServer", Namespaced: true}
	KagentEgress         = Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: "egresspolicies", Kind: "EgressPolicy", Namespaced: true}
	AgentgatewayModels   = Resource{Group: "agentgateway.dev", Version: "v1alpha1", Plural: "agentgatewaymodels", Kind: "AgentgatewayModel", Namespaced: true}
	AgentgatewayBackends = Resource{Group: "agentgateway.dev", Version: "v1alpha1", Plural: "agentgatewaybackends", Kind: "AgentgatewayBackend", Namespaced: true}
	AgentgatewayPolicies = Resource{Group: "agentgateway.dev", Version: "v1alpha1", Plural: "agentgatewaypolicies", Kind: "AgentgatewayPolicy", Namespaced: true}
)

// Config wires one Kubernetes API client. At least one credential is required:
// a bearer Token function, a ClientCertificate/ClientKey pair, or both.
type Config struct {
	APIServer string
	Token     func() (string, error)
	RootCAs   *x509.CertPool
	Timeout   time.Duration
	// ClientCertificate and ClientKey are PEM-encoded mTLS material. They must
	// be supplied together; when present, Token may be nil.
	ClientCertificate []byte
	ClientKey         []byte
	// TLSServerName optionally overrides the server name used for SNI and
	// certificate verification (kubeconfig tls-server-name).
	TLSServerName string
}

// APIError is a non-2xx Kubernetes API response.
type APIError struct {
	Status  int
	Reason  string
	Message string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("kubernetes API %d: %s", e.Status, msg)
}

// IsNotFound reports whether err is a Kubernetes 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// IsForbidden reports whether err is a Kubernetes 403.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}

// IsConflict reports whether err is a Kubernetes 409.
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict
}

// Client talks to the Kubernetes API with a bearer token and/or mTLS client
// certificate.
type Client struct {
	base     *url.URL
	token    func() (string, error)
	certAuth bool
	http     *http.Client
}

// InClusterAvailable reports whether the pod has a projected ServiceAccount.
func InClusterAvailable() bool {
	if _, err := os.Stat(filepath.Join(serviceAccountDir, "token")); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(serviceAccountDir, "ca.crt"))
	return err == nil
}

// NewInCluster builds a client from the pod ServiceAccount.
func NewInCluster(timeout time.Duration) (*Client, error) {
	tokenPath := filepath.Join(serviceAccountDir, "token")
	caPath := filepath.Join(serviceAccountDir, "ca.crt")
	if _, err := os.Stat(tokenPath); err != nil {
		return nil, fmt.Errorf("未在 Kubernetes 集群内运行（缺少 ServiceAccount 令牌）")
	}
	host := strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_HOST"))
	port := strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_PORT"))
	if host == "" {
		host = "kubernetes.default.svc"
	}
	if port == "" {
		port = "443"
	}
	rawCA, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("读取 ServiceAccount CA 失败: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rawCA) {
		return nil, fmt.Errorf("解析 ServiceAccount CA 失败")
	}
	return NewClient(Config{
		APIServer: "https://" + net.JoinHostPort(host, port),
		RootCAs:   pool,
		Timeout:   timeout,
		Token: func() (string, error) {
			raw, err := os.ReadFile(tokenPath)
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(string(raw)), nil
		},
	})
}

// NewClient validates cfg and builds an HTTPS Kubernetes client.
func NewClient(cfg Config) (*Client, error) {
	base, err := url.Parse(strings.TrimSpace(cfg.APIServer))
	if err != nil || base.Host == "" || base.Scheme != "https" {
		return nil, fmt.Errorf("kube API 地址必须是 https 绝对地址")
	}
	if base.User != nil {
		return nil, fmt.Errorf("kube API 地址不允许携带凭据")
	}
	hasCert := len(cfg.ClientCertificate) > 0
	hasKey := len(cfg.ClientKey) > 0
	if hasCert != hasKey {
		return nil, fmt.Errorf("kube API 客户端证书与私钥必须同时配置")
	}
	if cfg.Token == nil && !hasCert {
		return nil, fmt.Errorf("kube API 令牌不可用")
	}
	tlsConfig := &tls.Config{
		RootCAs:    cfg.RootCAs,
		MinVersion: tls.VersionTLS12,
		ServerName: strings.TrimSpace(cfg.TLSServerName),
	}
	if hasCert {
		cert, err := tls.X509KeyPair(cfg.ClientCertificate, cfg.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("kube API 客户端证书或私钥无效")
		}
		tlsConfig.Certificates = []tls.Certificate{cert}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		base:     base,
		token:    cfg.Token,
		certAuth: hasCert,
		http: &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				TLSClientConfig:   tlsConfig,
				ForceAttemptHTTP2: true,
				IdleConnTimeout:   90 * time.Second,
				DialContext: (&net.Dialer{
					Timeout:   10 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
			},
		},
	}, nil
}

// CloseIdleConnections releases pooled connections, including TLS sessions
// authenticated with a credential that is being replaced or revoked.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

func (c *Client) resourceBase(r Resource, namespace string) string {
	base := "/api/" + url.PathEscape(r.Version)
	if r.Group != "" {
		base = "/apis/" + url.PathEscape(r.Group) + "/" + url.PathEscape(r.Version)
	}
	if r.Namespaced && namespace != "" {
		base += "/namespaces/" + url.PathEscape(namespace)
	}
	return base + "/" + url.PathEscape(r.Plural)
}

func (c *Client) objectPath(r Resource, namespace, name string) string {
	return c.resourceBase(r, namespace) + "/" + url.PathEscape(name)
}

// do performs an API request and returns the response body. Non-2xx responses
// become *APIError, with the Kubernetes Status message when available.
func (c *Client) do(ctx context.Context, method, path string, body []byte, contentType, accept string) ([]byte, error) {
	token := ""
	if c.token != nil {
		rawToken, err := c.token()
		if err != nil {
			return nil, fmt.Errorf("读取 kube API 令牌失败: %w", err)
		}
		token = strings.TrimSpace(rawToken)
	}
	if token == "" && !c.certAuth {
		if c.token == nil {
			return nil, fmt.Errorf("kube API 令牌不可用")
		}
		return nil, fmt.Errorf("kube API 令牌为空")
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.Scheme+"://"+c.base.Host+path, reader)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", "a2a-agent-hub")
	if accept != "" {
		req.Header.Set("Accept", accept)
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("访问 kube API 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		return nil, fmt.Errorf("读取 kube API 响应失败: %w", err)
	}
	if len(raw) > maxResponseBody {
		return nil, fmt.Errorf("kube API 响应超过大小上限")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode}
		var status struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &status) == nil {
			apiErr.Reason = status.Reason
			apiErr.Message = status.Message
		}
		return nil, apiErr
	}
	return raw, nil
}

// ServerResources reports which resources are served by one group/version.
func (c *Client) ServerResources(ctx context.Context, group, version string) (map[string]bool, error) {
	path := "/api/" + url.PathEscape(version)
	if group != "" {
		path = "/apis/" + url.PathEscape(group) + "/" + url.PathEscape(version)
	}
	raw, err := c.do(ctx, http.MethodGet, path, nil, "", "")
	if err != nil {
		return nil, err
	}
	var list struct {
		Resources []struct {
			Name string `json:"name"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("解析 kube discovery 响应失败: %w", err)
	}
	out := make(map[string]bool, len(list.Resources))
	for _, r := range list.Resources {
		if strings.Contains(r.Name, "/") {
			continue
		}
		out[r.Name] = true
	}
	return out, nil
}

type listOptions struct {
	limit        int
	metadataOnly bool
}

// Item is one object in a Kubernetes list. Raw is the full object unless the
// list was requested metadata-only.
type Item struct {
	Raw json.RawMessage
}

// List returns objects of a resource, optionally across all namespaces.
func (c *Client) List(ctx context.Context, r Resource, namespace string) ([]Item, error) {
	return c.list(ctx, r, namespace, listOptions{limit: 500})
}

// ListMetadata lists object metadata only (no spec/data).
func (c *Client) ListMetadata(ctx context.Context, r Resource, namespace string) ([]Item, error) {
	return c.list(ctx, r, namespace, listOptions{limit: 500, metadataOnly: true})
}

func (c *Client) list(ctx context.Context, r Resource, namespace string, opts listOptions) ([]Item, error) {
	var out []Item
	continueToken := ""
	for page := 0; page < 20; page++ {
		query := url.Values{}
		query.Set("limit", fmt.Sprintf("%d", opts.limit))
		if continueToken != "" {
			query.Set("continue", continueToken)
		}
		path := c.resourceBase(r, namespace) + "?" + query.Encode()
		accept := ""
		if opts.metadataOnly {
			accept = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1"
		}
		raw, err := c.do(ctx, http.MethodGet, path, nil, "", accept)
		if err != nil {
			return nil, err
		}
		var pageBody struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(raw, &pageBody); err != nil {
			return nil, fmt.Errorf("解析 kube list 响应失败: %w", err)
		}
		for _, item := range pageBody.Items {
			out = append(out, Item{Raw: item})
		}
		if pageBody.Metadata.Continue == "" {
			return out, nil
		}
		continueToken = pageBody.Metadata.Continue
	}
	return nil, fmt.Errorf("kube API 分页超过上限")
}

// Get returns one object.
func (c *Client) Get(ctx context.Context, r Resource, namespace, name string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, c.objectPath(r, namespace, name), nil, "", "")
}

// GetMetadata returns only the object's metadata.
func (c *Client) GetMetadata(ctx context.Context, r Resource, namespace, name string) ([]byte, error) {
	const accept = "application/json;as=PartialObjectMetadata;g=meta.k8s.io;v=v1"
	return c.do(ctx, http.MethodGet, c.objectPath(r, namespace, name), nil, "", accept)
}

// Create POSTs one object.
func (c *Client) Create(ctx context.Context, r Resource, namespace string, obj []byte) ([]byte, error) {
	return c.do(ctx, http.MethodPost, c.resourceBase(r, namespace), obj, "application/json", "")
}

// Apply server-side applies one object and returns the API response.
func (c *Client) Apply(ctx context.Context, r Resource, namespace, name string, obj []byte, dryRun, force bool) ([]byte, error) {
	query := url.Values{}
	query.Set("fieldManager", fieldManager)
	if dryRun {
		query.Set("dryRun", "All")
	}
	query.Set("force", fmt.Sprintf("%t", force))
	return c.do(ctx, http.MethodPatch, c.objectPath(r, namespace, name)+"?"+query.Encode(),
		obj, "application/apply-patch+yaml", "")
}

// PatchMerge applies an RFC 7386 JSON merge patch.
func (c *Client) PatchMerge(ctx context.Context, r Resource, namespace, name string, patch []byte) ([]byte, error) {
	return c.do(ctx, http.MethodPatch, c.objectPath(r, namespace, name), patch, "application/merge-patch+json", "")
}

// Delete removes one object. The API server may still accept deletion while a
// finalizer runs; callers report the returned Status.
func (c *Client) Delete(ctx context.Context, r Resource, namespace, name string) error {
	_, err := c.do(ctx, http.MethodDelete, c.objectPath(r, namespace, name), nil, "", "")
	return err
}

// Allowed asks a SelfSubjectAccessReview whether the pod ServiceAccount may
// perform verb on resource.
func (c *Client) Allowed(ctx context.Context, verb string, r Resource, namespace, name string) (bool, error) {
	attributes := map[string]any{
		"group": r.Group, "version": r.Version, "resource": r.Plural, "verb": verb,
	}
	if r.Namespaced {
		attributes["namespace"] = namespace
	}
	if name != "" {
		attributes["name"] = name
	}
	review := map[string]any{
		"apiVersion": "authorization.k8s.io/v1",
		"kind":       "SelfSubjectAccessReview",
		"spec": map[string]any{
			"resourceAttributes": attributes,
		},
	}
	body, err := json.Marshal(review)
	if err != nil {
		return false, err
	}
	raw, err := c.do(ctx, http.MethodPost, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", body, "application/json", "")
	if err != nil {
		return false, err
	}
	var out struct {
		Status struct {
			Allowed bool `json:"allowed"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, err
	}
	return out.Status.Allowed, nil
}

// ObjectMeta is the subset of Kubernetes metadata the console needs.
type ObjectMeta struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	ResourceVersion string            `json:"resourceVersion"`
	Labels          map[string]string `json:"labels"`
	Annotations     map[string]string `json:"annotations"`
}

// Metadata decodes the metadata from an object or PartialObjectMetadata.
func Metadata(raw []byte) (ObjectMeta, error) {
	var env struct {
		Metadata ObjectMeta `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ObjectMeta{}, err
	}
	return env.Metadata, nil
}
