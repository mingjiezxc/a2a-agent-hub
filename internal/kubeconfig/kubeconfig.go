// Package kubeconfig parses the supported subset of kubeconfig files for Kube
// Admin multi-cluster connections.
//
// Only static bearer tokens and client certificates are supported. Every
// context in a file is validated: entries that would make the Hub execute
// external commands, read credential files from its own filesystem, use a
// proxy, or skip TLS verification are rejected instead of being silently
// ignored. Inspect returns non-secret metadata for previewing a kubeconfig;
// Select returns the credential material for one context and callers must
// treat the result as secret.
package kubeconfig

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	// maxInputBytes bounds the raw kubeconfig before any YAML or base64 work.
	// Real kubeconfigs with embedded certificates are a few KiB; 1 MiB leaves
	// ample headroom while keeping parsing bounded.
	maxInputBytes = 1 << 20
	maxTokenBytes = 64 << 10
)

const (
	authKindToken                     = "token"
	authKindClientCertificate         = "client_certificate"
	authKindTokenAndClientCertificate = "token+client_certificate"
)

// ContextInfo is the non-secret summary of one kubeconfig context. Its JSON
// tags are the Kube Admin preview API contract.
type ContextInfo struct {
	Name      string `json:"name"`
	Cluster   string `json:"cluster"`
	User      string `json:"user"`
	APIServer string `json:"api_server"`
	AuthKind  string `json:"auth_kind"`
	HasCA     bool   `json:"has_ca"`
	IsCurrent bool   `json:"is_current"`
}

// Selection is the credential material selected for one kubeconfig context.
// It contains secrets and must never be logged, serialized to an API response,
// or stored without encryption.
type Selection struct {
	ContextName       string
	APIServer         string
	Token             string
	ClientCertificate []byte
	ClientKey         []byte
	CAPEM             []byte
	TLSServerName     string
}

// Inspect parses raw and returns non-secret metadata for every context, in
// file order. A kubeconfig is accepted only when every context is usable with
// the supported authentication and TLS subset; no secret material is returned.
func Inspect(raw []byte) ([]ContextInfo, error) {
	cfg, err := parseConfig(raw)
	if err != nil {
		return nil, err
	}
	out := make([]ContextInfo, 0, len(cfg.contexts))
	for _, entry := range cfg.contexts {
		resolved := cfg.resolved[entry.Name]
		out = append(out, ContextInfo{
			Name:      entry.Name,
			Cluster:   entry.Context.Cluster,
			User:      entry.Context.User,
			APIServer: resolved.apiServer,
			AuthKind:  resolved.authKind,
			HasCA:     len(resolved.ca) > 0,
			IsCurrent: entry.Name == cfg.currentContext,
		})
	}
	return out, nil
}

// Select returns the credential material for one context. An empty contextName
// selects the kubeconfig's current-context.
func Select(raw []byte, contextName string) (Selection, error) {
	cfg, err := parseConfig(raw)
	if err != nil {
		return Selection{}, err
	}
	name := contextName
	if name == "" {
		name = cfg.currentContext
		if name == "" {
			return Selection{}, fmt.Errorf("kubeconfig 未设置 current-context，请显式指定上下文")
		}
		if _, ok := cfg.resolved[name]; !ok {
			return Selection{}, fmt.Errorf("kubeconfig 的 current-context %q 不存在", name)
		}
	}
	resolved, ok := cfg.resolved[name]
	if !ok {
		return Selection{}, fmt.Errorf("上下文 %q 不存在", name)
	}
	return Selection{
		ContextName:       name,
		APIServer:         resolved.apiServer,
		Token:             resolved.token,
		ClientCertificate: resolved.clientCertificate,
		ClientKey:         resolved.clientKey,
		CAPEM:             resolved.ca,
		TLSServerName:     resolved.tlsServerName,
	}, nil
}

// ---------------------------------------------------------------------------
// Raw kubeconfig shape. Fields outside the supported subset are either
// explicitly detected below or ignored when they have no security meaning
// (namespace, extensions, preferences, disable-compression).

type rawConfig struct {
	CurrentContext string            `yaml:"current-context"`
	Clusters       []rawNamedCluster `yaml:"clusters"`
	Users          []rawNamedUser    `yaml:"users"`
	Contexts       []rawNamedContext `yaml:"contexts"`
}

type rawNamedCluster struct {
	Name    string     `yaml:"name"`
	Cluster rawCluster `yaml:"cluster"`
}

type rawCluster struct {
	Server                   string `yaml:"server"`
	TLSServerName            string `yaml:"tls-server-name"`
	InsecureSkipTLSVerify    *bool  `yaml:"insecure-skip-tls-verify"`
	CertificateAuthority     string `yaml:"certificate-authority"`
	CertificateAuthorityData string `yaml:"certificate-authority-data"`
	ProxyURL                 string `yaml:"proxy-url"`
}

type rawNamedUser struct {
	Name string  `yaml:"name"`
	User rawUser `yaml:"user"`
}

type rawUser struct {
	Token                 string              `yaml:"token"`
	TokenFile             string              `yaml:"tokenFile"`
	TokenFileKebab        string              `yaml:"token-file"`
	ClientCertificate     string              `yaml:"client-certificate"`
	ClientCertificateData string              `yaml:"client-certificate-data"`
	ClientKey             string              `yaml:"client-key"`
	ClientKeyData         string              `yaml:"client-key-data"`
	Username              string              `yaml:"username"`
	Password              string              `yaml:"password"`
	Exec                  any                 `yaml:"exec"`
	AuthProvider          any                 `yaml:"auth-provider"`
	Impersonate           string              `yaml:"as"`
	ImpersonateUID        string              `yaml:"as-uid"`
	ImpersonateGroups     []string            `yaml:"as-groups"`
	ImpersonateUserExtra  map[string][]string `yaml:"as-user-extra"`
}

type rawNamedContext struct {
	Name    string     `yaml:"name"`
	Context rawContext `yaml:"context"`
}

type rawContext struct {
	Cluster   string `yaml:"cluster"`
	User      string `yaml:"user"`
	Namespace string `yaml:"namespace"`
}

type parsedConfig struct {
	currentContext string
	clusters       map[string]rawCluster
	users          map[string]rawUser
	contexts       []rawNamedContext
	resolved       map[string]resolvedContext
}

type resolvedContext struct {
	apiServer         string
	tlsServerName     string
	authKind          string
	token             string
	clientCertificate []byte
	clientKey         []byte
	ca                []byte
}

func parseConfig(raw []byte) (*parsedConfig, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("kubeconfig 为空")
	}
	if len(raw) > maxInputBytes {
		return nil, fmt.Errorf("kubeconfig 超过大小上限（%d 字节）", maxInputBytes)
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("kubeconfig 为空")
	}
	var doc rawConfig
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("kubeconfig 为空")
		}
		return nil, sanitizeYAMLError(err)
	}
	// Reject multi-document streams so only the first document is never
	// silently used while the rest is ignored.
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case errors.Is(err, io.EOF):
	case err == nil:
		return nil, fmt.Errorf("kubeconfig 只能包含一个 YAML 文档")
	default:
		return nil, sanitizeYAMLError(err)
	}
	if len(doc.Contexts) == 0 {
		return nil, fmt.Errorf("kubeconfig 中没有上下文")
	}

	cfg := &parsedConfig{
		currentContext: strings.TrimSpace(doc.CurrentContext),
		clusters:       make(map[string]rawCluster, len(doc.Clusters)),
		users:          make(map[string]rawUser, len(doc.Users)),
		contexts:       doc.Contexts,
		resolved:       make(map[string]resolvedContext, len(doc.Contexts)),
	}
	for _, item := range doc.Clusters {
		if item.Name == "" {
			return nil, fmt.Errorf("kubeconfig 中存在名称为空的集群")
		}
		if _, dup := cfg.clusters[item.Name]; dup {
			return nil, fmt.Errorf("kubeconfig 中存在重复的集群 %q", item.Name)
		}
		cfg.clusters[item.Name] = item.Cluster
	}
	for _, item := range doc.Users {
		if item.Name == "" {
			return nil, fmt.Errorf("kubeconfig 中存在名称为空的用户")
		}
		if _, dup := cfg.users[item.Name]; dup {
			return nil, fmt.Errorf("kubeconfig 中存在重复的用户 %q", item.Name)
		}
		cfg.users[item.Name] = item.User
	}
	for _, item := range doc.Contexts {
		if item.Name == "" {
			return nil, fmt.Errorf("kubeconfig 中存在名称为空的上下文")
		}
		if _, dup := cfg.resolved[item.Name]; dup {
			return nil, fmt.Errorf("kubeconfig 中存在重复的上下文 %q", item.Name)
		}
		resolved, err := cfg.resolve(item.Name, item.Context)
		if err != nil {
			return nil, err
		}
		cfg.resolved[item.Name] = resolved
	}
	return cfg, nil
}

var yamlLinePattern = regexp.MustCompile(`line (\d+)`)

// sanitizeYAMLError keeps YAML failures diagnostic without echoing raw file
// content: yaml.v3 type errors can quote offending scalars, which may include
// credentials from a malformed kubeconfig.
func sanitizeYAMLError(err error) error {
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		return fmt.Errorf("kubeconfig YAML 字段类型或结构无效")
	}
	if m := yamlLinePattern.FindStringSubmatch(err.Error()); len(m) == 2 {
		return fmt.Errorf("kubeconfig YAML 解析失败（第 %s 行）", m[1])
	}
	return fmt.Errorf("kubeconfig 不是有效的 YAML")
}

func (cfg *parsedConfig) resolve(contextName string, ctx rawContext) (resolvedContext, error) {
	if ctx.Cluster == "" {
		return resolvedContext{}, fmt.Errorf("上下文 %q 缺少 cluster 引用", contextName)
	}
	cluster, ok := cfg.clusters[ctx.Cluster]
	if !ok {
		return resolvedContext{}, fmt.Errorf("上下文 %q 引用了不存在的集群 %q", contextName, ctx.Cluster)
	}
	if ctx.User == "" {
		return resolvedContext{}, fmt.Errorf("上下文 %q 缺少 user 引用", contextName)
	}
	user, ok := cfg.users[ctx.User]
	if !ok {
		return resolvedContext{}, fmt.Errorf("上下文 %q 引用了不存在的用户 %q", contextName, ctx.User)
	}
	apiServer, tlsServerName, ca, err := validateCluster(contextName, ctx.Cluster, cluster)
	if err != nil {
		return resolvedContext{}, err
	}
	token, cert, key, authKind, err := validateUser(contextName, ctx.User, user)
	if err != nil {
		return resolvedContext{}, err
	}
	return resolvedContext{
		apiServer:         apiServer,
		tlsServerName:     tlsServerName,
		authKind:          authKind,
		token:             token,
		clientCertificate: cert,
		clientKey:         key,
		ca:                ca,
	}, nil
}

func validateCluster(contextName, clusterName string, cluster rawCluster) (string, string, []byte, error) {
	label := fmt.Sprintf("上下文 %q 的集群 %q", contextName, clusterName)
	if cluster.InsecureSkipTLSVerify != nil && *cluster.InsecureSkipTLSVerify {
		return "", "", nil, fmt.Errorf("%s 不支持 insecure-skip-tls-verify", label)
	}
	if strings.TrimSpace(cluster.CertificateAuthority) != "" {
		return "", "", nil, fmt.Errorf("%s 不支持通过文件引用 certificate-authority，请使用 certificate-authority-data", label)
	}
	if strings.TrimSpace(cluster.ProxyURL) != "" {
		return "", "", nil, fmt.Errorf("%s 不支持 proxy-url", label)
	}
	apiServer, err := normalizeServer(label, cluster.Server)
	if err != nil {
		return "", "", nil, err
	}
	tlsServerName, err := normalizeTLSServerName(label, cluster.TLSServerName)
	if err != nil {
		return "", "", nil, err
	}
	var ca []byte
	if rawCA := strings.TrimSpace(cluster.CertificateAuthorityData); rawCA != "" {
		decoded, err := decodeBase64Field(label, "certificate-authority-data", rawCA)
		if err != nil {
			return "", "", nil, err
		}
		if err := validateCertificatePEM(decoded); err != nil {
			return "", "", nil, fmt.Errorf("%s 的 certificate-authority-data 不是有效的 CA 证书 PEM", label)
		}
		ca = decoded
	}
	return apiServer, tlsServerName, ca, nil
}

func normalizeServer(label, raw string) (string, error) {
	server := strings.TrimSpace(raw)
	if server == "" {
		return "", fmt.Errorf("%s 缺少 server 地址", label)
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("%s 的 server 地址无效", label)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("%s 的 server 必须是 https 地址", label)
	}
	if u.User != nil {
		return "", fmt.Errorf("%s 的 server 不允许携带用户名或密码", label)
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("%s 的 server 不允许包含路径", label)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s 的 server 不允许包含查询参数或片段", label)
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("%s 的 server 端口无效", label)
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%s 的 server 端口无效", label)
		}
	}
	// Canonical root form, matching kubecluster's normalizeAPIServer: drop a
	// trailing slash and normalize the scheme.
	return "https://" + u.Host, nil
}

func normalizeTLSServerName(label, raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", nil
	}
	if len(name) > 253 {
		return "", fmt.Errorf("%s 的 tls-server-name 无效", label)
	}
	for i := 0; i < len(name); i++ {
		if name[i] <= 0x20 || name[i] >= 0x7f {
			return "", fmt.Errorf("%s 的 tls-server-name 无效", label)
		}
	}
	if strings.ContainsAny(name, "/:@?#[]\\") {
		return "", fmt.Errorf("%s 的 tls-server-name 无效", label)
	}
	return name, nil
}

func validateUser(contextName, userName string, user rawUser) (string, []byte, []byte, string, error) {
	label := fmt.Sprintf("上下文 %q 的用户 %q", contextName, userName)
	if user.Exec != nil {
		return "", nil, nil, "", fmt.Errorf("%s 不支持 exec 认证", label)
	}
	if user.AuthProvider != nil {
		return "", nil, nil, "", fmt.Errorf("%s 不支持 auth-provider 认证", label)
	}
	if strings.TrimSpace(user.Username) != "" || strings.TrimSpace(user.Password) != "" {
		return "", nil, nil, "", fmt.Errorf("%s 不支持 username/password 认证", label)
	}
	if strings.TrimSpace(user.TokenFile) != "" || strings.TrimSpace(user.TokenFileKebab) != "" {
		return "", nil, nil, "", fmt.Errorf("%s 不支持通过文件引用 token，请改为静态 token", label)
	}
	if strings.TrimSpace(user.ClientCertificate) != "" {
		return "", nil, nil, "", fmt.Errorf("%s 不支持通过文件引用 client-certificate，请使用 client-certificate-data", label)
	}
	if strings.TrimSpace(user.ClientKey) != "" {
		return "", nil, nil, "", fmt.Errorf("%s 不支持通过文件引用 client-key，请使用 client-key-data", label)
	}
	if strings.TrimSpace(user.Impersonate) != "" || strings.TrimSpace(user.ImpersonateUID) != "" ||
		len(user.ImpersonateGroups) > 0 || len(user.ImpersonateUserExtra) > 0 {
		return "", nil, nil, "", fmt.Errorf("%s 不支持 impersonation 配置", label)
	}

	token := strings.TrimSpace(user.Token)
	if token != "" {
		if len(token) > maxTokenBytes {
			return "", nil, nil, "", fmt.Errorf("%s 的 token 过长", label)
		}
		for i := 0; i < len(token); i++ {
			if token[i] < 0x21 || token[i] > 0x7e {
				return "", nil, nil, "", fmt.Errorf("%s 的 token 包含不允许的字符", label)
			}
		}
	}

	rawCert := strings.TrimSpace(user.ClientCertificateData)
	rawKey := strings.TrimSpace(user.ClientKeyData)
	if (rawCert == "") != (rawKey == "") {
		return "", nil, nil, "", fmt.Errorf("%s 必须同时配置 client-certificate-data 与 client-key-data", label)
	}
	var cert, key []byte
	if rawCert != "" {
		var err error
		cert, err = decodeBase64Field(label, "client-certificate-data", rawCert)
		if err != nil {
			return "", nil, nil, "", err
		}
		key, err = decodeBase64Field(label, "client-key-data", rawKey)
		if err != nil {
			return "", nil, nil, "", err
		}
		if err := validateClientCertificate(cert, key); err != nil {
			return "", nil, nil, "", fmt.Errorf("%s：%w", label, err)
		}
	}

	switch {
	case token != "" && len(cert) > 0:
		return token, cert, key, authKindTokenAndClientCertificate, nil
	case len(cert) > 0:
		return "", cert, key, authKindClientCertificate, nil
	case token != "":
		return token, nil, nil, authKindToken, nil
	default:
		return "", nil, nil, "", fmt.Errorf("%s 未配置受支持的凭据（需要静态 token 或客户端证书）", label)
	}
}

func decodeBase64Field(label, field, value string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(decoded) == 0 {
		return nil, fmt.Errorf("%s 的 %s 不是有效的 base64", label, field)
	}
	return decoded, nil
}

// decodePEM parses a strict sequence of PEM blocks: no leading text (other
// than whitespace), no non-PEM separators between blocks, and no trailing
// garbage. This rejects malformed PEM that encoding/pem would otherwise skip.
func decodePEM(raw []byte) ([]*pem.Block, error) {
	rest := bytes.TrimSpace(raw)
	if len(rest) == 0 || !bytes.HasPrefix(rest, []byte("-----BEGIN ")) {
		return nil, errInvalidPEM
	}
	var blocks []*pem.Block
	for len(rest) > 0 {
		rest = bytes.TrimSpace(rest)
		if len(rest) == 0 {
			break
		}
		if !bytes.HasPrefix(rest, []byte("-----BEGIN ")) {
			return nil, errInvalidPEM
		}
		block, remainder := pem.Decode(rest)
		if block == nil {
			return nil, errInvalidPEM
		}
		blocks = append(blocks, block)
		rest = remainder
	}
	if len(blocks) == 0 {
		return nil, errInvalidPEM
	}
	return blocks, nil
}

var errInvalidPEM = errors.New("invalid PEM")

func validateCertificatePEM(raw []byte) error {
	blocks, err := decodePEM(raw)
	if err != nil {
		return errInvalidPEM
	}
	for _, block := range blocks {
		if block.Type != "CERTIFICATE" {
			return errInvalidPEM
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return errInvalidPEM
		}
	}
	return nil
}

func validatePrivateKeyPEM(raw []byte) error {
	blocks, err := decodePEM(raw)
	if err != nil {
		return errInvalidPEM
	}
	keyBlocks := 0
	for _, block := range blocks {
		switch block.Type {
		case "EC PARAMETERS":
			// openssl ecparam output can prepend the curve parameters to the
			// private key block; tls.X509KeyPair skips them.
			continue
		case "PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY":
			keyBlocks++
		default:
			return errInvalidPEM
		}
	}
	if keyBlocks != 1 {
		return errInvalidPEM
	}
	return nil
}

func validateClientCertificate(certPEM, keyPEM []byte) error {
	if err := validateCertificatePEM(certPEM); err != nil {
		return fmt.Errorf("客户端证书 PEM 无效")
	}
	if err := validatePrivateKeyPEM(keyPEM); err != nil {
		return fmt.Errorf("客户端私钥 PEM 无效")
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return fmt.Errorf("客户端证书与私钥不匹配或无法解析")
	}
	return nil
}
