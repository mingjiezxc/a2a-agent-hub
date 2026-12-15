package kubecluster

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubeconfig"
)

// credentialEnvelope is the plaintext shape encrypted at rest. It must never
// be serialized to an API response, log or audit record.
type credentialEnvelope struct {
	Token             string `json:"token,omitempty"`
	ClientCertificate []byte `json:"client_certificate,omitempty"`
	ClientKey         []byte `json:"client_key,omitempty"`
	CAPEM             []byte `json:"ca_pem,omitempty"`
	TLSServerName     string `json:"tls_server_name,omitempty"`
}

func (c credentialEnvelope) empty() bool {
	return strings.TrimSpace(c.Token) == "" && len(c.ClientCertificate) == 0 && len(c.ClientKey) == 0
}

var namespacePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// NormalizeNamespaces trims, validates, deduplicates and sorts a namespace
// allowlist. Empty input stays an empty list.
func NormalizeNamespaces(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		ns := strings.TrimSpace(raw)
		if ns == "" {
			continue
		}
		if len(ns) > 63 || !namespacePattern.MatchString(ns) {
			return nil, apperr.Invalid("命名空间必须是小写 Kubernetes 标签: " + ns)
		}
		if seen[ns] {
			continue
		}
		seen[ns] = true
		out = append(out, ns)
	}
	sort.Strings(out)
	return out, nil
}

func normalizeAPIServer(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if strings.ContainsAny(value, " \t\r\n") {
		return "", apperr.Invalid("API Server 地址格式不合法")
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.Scheme != "https" {
		return "", apperr.Invalid("API Server 必须是 https 绝对地址")
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", apperr.Invalid("API Server 必须包含有效主机名")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", apperr.Invalid("API Server 端口必须在 1 到 65535 之间")
		}
	}
	if u.User != nil {
		return "", apperr.Invalid("API Server 地址不允许携带凭据")
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", apperr.Invalid("API Server 只接受根地址，不支持路径、查询参数或片段")
	}
	return "https://" + u.Host, nil
}

func normalizeToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if token == "" {
		return "", apperr.Invalid("API Token 不能为空")
	}
	if strings.ContainsAny(token, "\r\n\x00") {
		return "", apperr.Invalid("API Token 格式不合法")
	}
	if len(token) > 64<<10 {
		return "", apperr.Invalid("API Token 过长")
	}
	return token, nil
}

func caPool(pemBytes []byte) (*x509.CertPool, error) {
	if len(strings.TrimSpace(string(pemBytes))) == 0 {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, apperr.Invalid("CA 证书不是有效的 PEM")
	}
	return pool, nil
}

func validateCredentialEnvelope(cred credentialEnvelope) error {
	if cred.empty() {
		return apperr.Invalid("必须提供 Bearer Token 或客户端证书")
	}
	if strings.TrimSpace(cred.Token) != "" {
		if strings.ContainsAny(cred.Token, "\r\n\x00") {
			return apperr.Invalid("API Token 格式不合法")
		}
	}
	if (len(cred.ClientCertificate) == 0) != (len(cred.ClientKey) == 0) {
		return apperr.Invalid("客户端证书与私钥必须同时提供")
	}
	if len(cred.ClientCertificate) > 0 {
		if _, err := tls.X509KeyPair(cred.ClientCertificate, cred.ClientKey); err != nil {
			return apperr.Invalid("客户端证书或私钥无效")
		}
	}
	if _, err := caPool(cred.CAPEM); err != nil {
		return err
	}
	return nil
}

func credentialFromKubeconfigSelection(sel kubeconfig.Selection) (string, credentialEnvelope, error) {
	apiServer, err := normalizeAPIServer(sel.APIServer)
	if err != nil {
		return "", credentialEnvelope{}, err
	}
	cred := credentialEnvelope{
		Token:             strings.TrimSpace(sel.Token),
		ClientCertificate: sel.ClientCertificate,
		ClientKey:         sel.ClientKey,
		CAPEM:             sel.CAPEM,
		TLSServerName:     strings.TrimSpace(sel.TLSServerName),
	}
	if err := validateCredentialEnvelope(cred); err != nil {
		return "", credentialEnvelope{}, err
	}
	return apiServer, cred, nil
}

func (s *Service) clientForCredential(apiServer string, cred credentialEnvelope) (*kube.Client, error) {
	apiServer, err := normalizeAPIServer(apiServer)
	if err != nil {
		return nil, err
	}
	if err := validateCredentialEnvelope(cred); err != nil {
		return nil, err
	}
	pool, err := caPool(cred.CAPEM)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(cred.Token)
	var tokenFn func() (string, error)
	if token != "" {
		tokenFn = func() (string, error) { return token, nil }
	}
	client, err := kube.NewClient(kube.Config{
		APIServer:         apiServer,
		Token:             tokenFn,
		RootCAs:           pool,
		ClientCertificate: cred.ClientCertificate,
		ClientKey:         cred.ClientKey,
		TLSServerName:     cred.TLSServerName,
		Timeout:           s.timeout,
	})
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	return client, nil
}

func encodeCAPEM(raw string) ([]byte, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}
	// Accept both raw PEM text and base64-encoded PEM from file uploads.
	if !strings.Contains(value, "-----BEGIN") {
		if decoded, err := base64.StdEncoding.DecodeString(value); err == nil && strings.Contains(string(decoded), "-----BEGIN") {
			value = string(decoded)
		}
	}
	if _, err := caPool([]byte(value)); err != nil {
		return nil, err
	}
	return []byte(value), nil
}

func describeKubeError(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *kube.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 401:
			return "API Server 返回 401：凭据无效或已过期"
		case 403:
			return "API Server 返回 403：凭据无权访问或 Kubernetes RBAC 拒绝"
		case 404:
			return "API Server 返回 404：接口不存在，请检查地址与集群版本"
		}
	}
	msg := strings.TrimSpace(err.Error())
	if len([]rune(msg)) > 300 {
		msg = string([]rune(msg)[:300]) + "…"
	}
	return fmt.Sprintf("无法连接 Kubernetes API：%s", msg)
}
