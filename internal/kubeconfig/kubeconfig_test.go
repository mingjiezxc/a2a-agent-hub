package kubeconfig

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

// testCerts holds freshly generated, ephemeral PKI material. Nothing here is a
// real credential; certificates are generated per test run in memory.
type testCerts struct {
	caPEM       []byte
	certPEM     []byte
	keyPEM      []byte
	otherKeyPEM []byte
}

func newTestCerts(t *testing.T) testCerts {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kubeconfig-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}

	issue := func(serial int64, key *ecdsa.PrivateKey) (certPEM, keyPEM []byte) {
		t.Helper()
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: "kubeconfig-test-client"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, template, caTemplate, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create client certificate: %v", err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("marshal client key: %v", err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	}

	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate client key: %v", err)
	}
	certPEM, keyPEM := issue(2, clientKey)
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate other key: %v", err)
	}
	_, otherKeyPEM := issue(3, otherKey)

	return testCerts{
		caPEM:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		certPEM:     certPEM,
		keyPEM:      keyPEM,
		otherKeyPEM: otherKeyPEM,
	}
}

func b64(raw []byte) string { return base64.StdEncoding.EncodeToString(raw) }

// multiContextKubeconfig exercises every supported auth combination plus CA
// data and tls-server-name.
func multiContextKubeconfig(certs testCerts) string {
	caB64 := b64(certs.caPEM)
	certB64 := b64(certs.certPEM)
	keyB64 := b64(certs.keyPEM)
	return fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: alpha
clusters:
- name: alpha-cluster
  cluster:
    server: https://alpha.example.com:6443
- name: beta-cluster
  cluster:
    server: https://beta.example.com:6443
    tls-server-name: beta.internal
    certificate-authority-data: %s
users:
- name: alpha-user
  user:
    token: test-token-alpha
- name: beta-user
  user:
    client-certificate-data: %s
    client-key-data: %s
- name: both-user
  user:
    token: test-token-both
    client-certificate-data: %s
    client-key-data: %s
contexts:
- name: alpha
  context:
    cluster: alpha-cluster
    user: alpha-user
    namespace: default
- name: beta
  context:
    cluster: beta-cluster
    user: beta-user
- name: gamma
  context:
    cluster: beta-cluster
    user: both-user
`, caB64, certB64, keyB64, certB64, keyB64)
}

func TestInspectMultipleContexts(t *testing.T) {
	certs := newTestCerts(t)
	raw := []byte(multiContextKubeconfig(certs))

	infos, err := Inspect(raw)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	want := []ContextInfo{
		{
			Name:      "alpha",
			Cluster:   "alpha-cluster",
			User:      "alpha-user",
			APIServer: "https://alpha.example.com:6443",
			AuthKind:  "token",
			HasCA:     false,
			IsCurrent: true,
		},
		{
			Name:      "beta",
			Cluster:   "beta-cluster",
			User:      "beta-user",
			APIServer: "https://beta.example.com:6443",
			AuthKind:  "client_certificate",
			HasCA:     true,
			IsCurrent: false,
		},
		{
			Name:      "gamma",
			Cluster:   "beta-cluster",
			User:      "both-user",
			APIServer: "https://beta.example.com:6443",
			AuthKind:  "token+client_certificate",
			HasCA:     true,
			IsCurrent: false,
		},
	}
	if len(infos) != len(want) {
		t.Fatalf("Inspect() returned %d contexts, want %d: %+v", len(infos), len(want), infos)
	}
	for i := range want {
		if infos[i] != want[i] {
			t.Errorf("Inspect()[%d] = %+v, want %+v", i, infos[i], want[i])
		}
	}
}

func TestInspectJSONContractHasNoSecrets(t *testing.T) {
	certs := newTestCerts(t)
	raw := []byte(multiContextKubeconfig(certs))
	infos, err := Inspect(raw)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	encoded, err := json.Marshal(infos)
	if err != nil {
		t.Fatalf("marshal contexts: %v", err)
	}
	text := string(encoded)
	for _, marker := range []struct {
		label string
		value string
	}{
		{"token alpha", "test-token-alpha"},
		{"token both", "test-token-both"},
		{"client certificate base64", b64(certs.certPEM)},
		{"client key base64", b64(certs.keyPEM)},
		{"CA base64", b64(certs.caPEM)},
		{"PEM certificate header", "BEGIN CERTIFICATE"},
		{"PEM key header", "BEGIN EC PRIVATE KEY"},
	} {
		if strings.Contains(text, marker.value) {
			t.Errorf("Inspect JSON leaked %s", marker.label)
		}
	}

	var decoded []map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal contexts: %v", err)
	}
	if len(decoded) != 3 {
		t.Fatalf("decoded %d contexts, want 3", len(decoded))
	}
	wantKeys := map[string]bool{
		"name": true, "cluster": true, "user": true, "api_server": true,
		"auth_kind": true, "has_ca": true, "is_current": true,
	}
	for i, item := range decoded {
		if len(item) != len(wantKeys) {
			t.Errorf("context[%d] JSON keys = %v, want exactly %v", i, item, wantKeys)
		}
		for key := range wantKeys {
			if _, ok := item[key]; !ok {
				t.Errorf("context[%d] JSON missing key %q", i, key)
			}
		}
	}
}

func TestSelectContexts(t *testing.T) {
	certs := newTestCerts(t)
	raw := []byte(multiContextKubeconfig(certs))

	cases := []struct {
		name          string
		contextName   string
		wantContext   string
		wantAPIServer string
		wantToken     string
		wantCert      []byte
		wantKey       []byte
		wantCA        []byte
		wantTLSServer string
	}{
		{
			name:          "empty name selects current-context",
			contextName:   "",
			wantContext:   "alpha",
			wantAPIServer: "https://alpha.example.com:6443",
			wantToken:     "test-token-alpha",
		},
		{
			name:          "named token context",
			contextName:   "alpha",
			wantContext:   "alpha",
			wantAPIServer: "https://alpha.example.com:6443",
			wantToken:     "test-token-alpha",
		},
		{
			name:          "named client certificate context",
			contextName:   "beta",
			wantContext:   "beta",
			wantAPIServer: "https://beta.example.com:6443",
			wantCert:      certs.certPEM,
			wantKey:       certs.keyPEM,
			wantCA:        certs.caPEM,
			wantTLSServer: "beta.internal",
		},
		{
			name:          "token and client certificate context",
			contextName:   "gamma",
			wantContext:   "gamma",
			wantAPIServer: "https://beta.example.com:6443",
			wantToken:     "test-token-both",
			wantCert:      certs.certPEM,
			wantKey:       certs.keyPEM,
			wantCA:        certs.caPEM,
			wantTLSServer: "beta.internal",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel, err := Select(raw, tc.contextName)
			if err != nil {
				t.Fatalf("Select(%q) error = %v", tc.contextName, err)
			}
			if sel.ContextName != tc.wantContext {
				t.Errorf("ContextName = %q, want %q", sel.ContextName, tc.wantContext)
			}
			if sel.APIServer != tc.wantAPIServer {
				t.Errorf("APIServer = %q, want %q", sel.APIServer, tc.wantAPIServer)
			}
			if sel.Token != tc.wantToken {
				t.Errorf("Token = %q, want %q", sel.Token, tc.wantToken)
			}
			if !bytes.Equal(sel.ClientCertificate, tc.wantCert) {
				t.Errorf("ClientCertificate mismatch: got %d bytes, want %d", len(sel.ClientCertificate), len(tc.wantCert))
			}
			if !bytes.Equal(sel.ClientKey, tc.wantKey) {
				t.Errorf("ClientKey mismatch: got %d bytes, want %d", len(sel.ClientKey), len(tc.wantKey))
			}
			if !bytes.Equal(sel.CAPEM, tc.wantCA) {
				t.Errorf("CAPEM mismatch: got %d bytes, want %d", len(sel.CAPEM), len(tc.wantCA))
			}
			if sel.TLSServerName != tc.wantTLSServer {
				t.Errorf("TLSServerName = %q, want %q", sel.TLSServerName, tc.wantTLSServer)
			}
		})
	}
}

func TestSelectDefaultsToDifferentCurrentContext(t *testing.T) {
	certs := newTestCerts(t)
	raw := []byte(strings.Replace(multiContextKubeconfig(certs), "current-context: alpha", "current-context: beta", 1))
	sel, err := Select(raw, "")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if sel.ContextName != "beta" || sel.Token != "" || len(sel.ClientCertificate) == 0 {
		t.Fatalf("Select() = %+v, want beta client-certificate selection", sel)
	}
	infos, err := Inspect(raw)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if infos[0].IsCurrent || !infos[1].IsCurrent || infos[2].IsCurrent {
		t.Fatalf("IsCurrent flags = %v,%v,%v, want beta only", infos[0].IsCurrent, infos[1].IsCurrent, infos[2].IsCurrent)
	}
}

func TestSelectUnknownAndMissingCurrentContext(t *testing.T) {
	certs := newTestCerts(t)
	raw := []byte(multiContextKubeconfig(certs))

	if _, err := Select(raw, "does-not-exist"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("Select(unknown) error = %v, want missing context error", err)
	}

	withoutCurrent := []byte(strings.Replace(multiContextKubeconfig(certs), "current-context: alpha\n", "", 1))
	infos, err := Inspect(withoutCurrent)
	if err != nil {
		t.Fatalf("Inspect(no current-context) error = %v", err)
	}
	for i, info := range infos {
		if info.IsCurrent {
			t.Errorf("context[%d] IsCurrent = true without current-context", i)
		}
	}
	if _, err := Select(withoutCurrent, ""); err == nil || !strings.Contains(err.Error(), "current-context") {
		t.Fatalf("Select(empty) error = %v, want current-context error", err)
	}
	if _, err := Select(withoutCurrent, "alpha"); err != nil {
		t.Fatalf("Select(alpha) error = %v", err)
	}

	ghostCurrent := []byte(strings.Replace(multiContextKubeconfig(certs), "current-context: alpha", "current-context: ghost", 1))
	infos, err = Inspect(ghostCurrent)
	if err != nil {
		t.Fatalf("Inspect(ghost current-context) error = %v", err)
	}
	for i, info := range infos {
		if info.IsCurrent {
			t.Errorf("context[%d] IsCurrent = true for missing current-context", i)
		}
	}
	if _, err := Select(ghostCurrent, ""); err == nil || !strings.Contains(err.Error(), "current-context") {
		t.Fatalf("Select(empty) error = %v, want current-context error", err)
	}
	if _, err := Select(ghostCurrent, "alpha"); err != nil {
		t.Fatalf("Select(alpha) error = %v", err)
	}
}

// fixture renders a minimal single-context kubeconfig whose cluster and user
// blocks can be amended with raw YAML lines (already indented four spaces).
type fixture struct {
	server         string
	clusterLines   []string
	userLines      []string
	contextCluster string
	contextUser    string
	currentContext string
}

func baseFixture() fixture {
	return fixture{
		server:         "https://api.example.com:6443",
		userLines:      []string{"    token: test-token"},
		contextCluster: "c",
		contextUser:    "u",
		currentContext: "ctx",
	}
}

func (f fixture) render() string {
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\n")
	if f.currentContext != "" {
		fmt.Fprintf(&b, "current-context: %s\n", f.currentContext)
	}
	b.WriteString("clusters:\n- name: c\n  cluster:\n")
	if f.server != "" {
		fmt.Fprintf(&b, "    server: %s\n", f.server)
	}
	for _, line := range f.clusterLines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("users:\n- name: u\n  user:\n")
	for _, line := range f.userLines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("contexts:\n- name: ctx\n  context:\n")
	if f.contextCluster != "" {
		fmt.Fprintf(&b, "    cluster: %s\n", f.contextCluster)
	}
	if f.contextUser != "" {
		fmt.Fprintf(&b, "    user: %s\n", f.contextUser)
	}
	return b.String()
}

func withUserLines(lines ...string) string {
	f := baseFixture()
	f.userLines = lines
	return f.render()
}

func withUserExtra(lines ...string) string {
	f := baseFixture()
	f.userLines = append([]string{"    token: test-token"}, lines...)
	return f.render()
}

func withClusterExtra(lines ...string) string {
	f := baseFixture()
	f.clusterLines = lines
	return f.render()
}

func TestRejectUnsupportedKubeconfig(t *testing.T) {
	certs := newTestCerts(t)
	certB64 := b64(certs.certPEM)
	keyB64 := b64(certs.keyPEM)
	otherKeyB64 := b64(certs.otherKeyPEM)

	withContextField := func(cluster, user string) string {
		f := baseFixture()
		f.contextCluster = cluster
		f.contextUser = user
		return f.render()
	}
	withServer := func(server string) string {
		f := baseFixture()
		f.server = server
		return f.render()
	}
	withNoServer := func() string {
		f := baseFixture()
		f.server = ""
		return f.render()
	}
	withNoCredentials := func() string {
		f := baseFixture()
		f.userLines = nil
		return f.render()
	}

	notPEMSecret := "not-a-pem-secret-value"
	notPEMB64 := b64([]byte(notPEMSecret))
	truncatedPEMB64 := b64([]byte("-----BEGIN CERTIFICATE-----\nMIIB\n"))
	caWithGarbage := append(append([]byte{}, certs.caPEM...), []byte("trailing-garbage")...)

	cases := []struct {
		name    string
		raw     string
		want    string
		secrets []string
	}{
		{
			name: "exec auth",
			raw: withUserExtra(
				"    exec:",
				"      command: aws-credential-helper",
				"      args: [eks, get-token, --token, secret-exec-arg]",
			),
			want:    "exec",
			secrets: []string{"aws-credential-helper", "secret-exec-arg"},
		},
		{
			name: "auth-provider auth",
			raw: withUserExtra(
				"    auth-provider:",
				"      name: gcp",
				"      config:",
				"        access-token: secret-auth-provider-token",
			),
			want:    "auth-provider",
			secrets: []string{"secret-auth-provider-token"},
		},
		{
			name:    "username and password",
			raw:     withUserExtra("    username: admin", "    password: super-secret-password"),
			want:    "username/password",
			secrets: []string{"admin", "super-secret-password"},
		},
		{
			name:    "username only",
			raw:     withUserExtra("    username: admin-only"),
			want:    "username/password",
			secrets: []string{"admin-only"},
		},
		{
			name:    "insecure-skip-tls-verify true",
			raw:     withClusterExtra("    insecure-skip-tls-verify: true"),
			want:    "insecure-skip-tls-verify",
			secrets: nil,
		},
		{
			name:    "file-based CA reference",
			raw:     withClusterExtra("    certificate-authority: /secret/path/ca.crt"),
			want:    "certificate-authority",
			secrets: []string{"/secret/path/ca.crt"},
		},
		{
			name:    "file-based client certificate reference",
			raw:     withUserExtra("    client-certificate: /secret/path/client.crt"),
			want:    "client-certificate",
			secrets: []string{"/secret/path/client.crt"},
		},
		{
			name:    "file-based client key reference",
			raw:     withUserExtra("    client-key: /secret/path/client.key"),
			want:    "client-key",
			secrets: []string{"/secret/path/client.key"},
		},
		{
			name:    "file-based token reference tokenFile",
			raw:     withUserExtra("    tokenFile: /secret/path/token"),
			want:    "token",
			secrets: []string{"/secret/path/token"},
		},
		{
			name:    "file-based token reference token-file",
			raw:     withUserExtra("    token-file: /secret/path/token"),
			want:    "token",
			secrets: []string{"/secret/path/token"},
		},
		{
			name:    "proxy-url",
			raw:     withClusterExtra("    proxy-url: http://proxy.internal:3128"),
			want:    "proxy-url",
			secrets: []string{"proxy.internal"},
		},
		{
			name:    "malformed CA base64",
			raw:     withClusterExtra(`    certificate-authority-data: "secret-ca-not-base64!!!"`),
			want:    "base64",
			secrets: []string{"secret-ca-not-base64"},
		},
		{
			name: "malformed certificate base64",
			raw: withUserExtra(
				`    client-certificate-data: "secret-cert-not-base64!!!"`,
				"    client-key-data: "+keyB64,
			),
			want:    "base64",
			secrets: []string{"secret-cert-not-base64"},
		},
		{
			name: "malformed key base64",
			raw: withUserExtra(
				"    client-certificate-data: "+certB64,
				`    client-key-data: "secret-key-not-base64!!!"`,
			),
			want:    "base64",
			secrets: []string{"secret-key-not-base64"},
		},
		{
			name:    "malformed CA PEM",
			raw:     withClusterExtra("    certificate-authority-data: " + notPEMB64),
			want:    "CA 证书 PEM",
			secrets: []string{notPEMSecret, notPEMB64},
		},
		{
			name: "malformed certificate PEM",
			raw: withUserExtra(
				"    client-certificate-data: "+notPEMB64,
				"    client-key-data: "+keyB64,
			),
			want:    "客户端证书",
			secrets: []string{notPEMSecret, notPEMB64, keyB64},
		},
		{
			name: "malformed key PEM",
			raw: withUserExtra(
				"    client-certificate-data: "+certB64,
				"    client-key-data: "+notPEMB64,
			),
			want:    "客户端私钥",
			secrets: []string{notPEMSecret, notPEMB64, certB64},
		},
		{
			name:    "truncated PEM",
			raw:     withClusterExtra("    certificate-authority-data: " + truncatedPEMB64),
			want:    "CA 证书 PEM",
			secrets: []string{truncatedPEMB64},
		},
		{
			name:    "CA PEM with trailing garbage",
			raw:     withClusterExtra("    certificate-authority-data: " + b64(caWithGarbage)),
			want:    "CA 证书 PEM",
			secrets: []string{b64(caWithGarbage)},
		},
		{
			name:    "CA data holds a private key",
			raw:     withClusterExtra("    certificate-authority-data: " + keyB64),
			want:    "CA 证书 PEM",
			secrets: []string{keyB64},
		},
		{
			name: "mismatched certificate and key",
			raw: withUserExtra(
				"    client-certificate-data: "+certB64,
				"    client-key-data: "+otherKeyB64,
			),
			want:    "不匹配",
			secrets: []string{certB64, otherKeyB64},
		},
		{
			name:    "certificate without key",
			raw:     withUserExtra("    client-certificate-data: " + certB64),
			want:    "同时配置",
			secrets: []string{certB64},
		},
		{
			name:    "key without certificate",
			raw:     withUserExtra("    client-key-data: " + keyB64),
			want:    "同时配置",
			secrets: []string{keyB64},
		},
		{
			name:    "missing cluster reference",
			raw:     withContextField("missing", "u"),
			want:    "不存在的集群",
			secrets: nil,
		},
		{
			name:    "missing user reference",
			raw:     withContextField("c", "missing"),
			want:    "不存在的用户",
			secrets: nil,
		},
		{
			name:    "missing cluster field",
			raw:     withContextField("", "u"),
			want:    "缺少 cluster",
			secrets: nil,
		},
		{
			name:    "missing user field",
			raw:     withContextField("c", ""),
			want:    "缺少 user",
			secrets: nil,
		},
		{
			name:    "no credentials",
			raw:     withNoCredentials(),
			want:    "未配置受支持",
			secrets: nil,
		},
		{
			name:    "http server",
			raw:     withServer("http://api.example.com:6443"),
			want:    "https",
			secrets: nil,
		},
		{
			name:    "userinfo in server",
			raw:     withServer("https://user:secret-password@api.example.com:6443"),
			want:    "用户名或密码",
			secrets: []string{"secret-password"},
		},
		{
			name:    "path in server",
			raw:     withServer("https://api.example.com:6443/prefix"),
			want:    "路径",
			secrets: []string{"/prefix"},
		},
		{
			name:    "query in server",
			raw:     withServer("https://api.example.com:6443?token=secret-query"),
			want:    "查询参数",
			secrets: []string{"secret-query"},
		},
		{
			name:    "fragment in server",
			raw:     withServer("https://api.example.com:6443#secret-fragment"),
			want:    "片段",
			secrets: []string{"secret-fragment"},
		},
		{
			name:    "port out of range",
			raw:     withServer("https://api.example.com:99999"),
			want:    "端口",
			secrets: nil,
		},
		{
			name:    "invalid port text",
			raw:     withServer("https://api.example.com:abc"),
			want:    "server 地址无效",
			secrets: nil,
		},
		{
			name:    "empty host server",
			raw:     withServer("https://"),
			want:    "server 地址无效",
			secrets: nil,
		},
		{
			name:    "missing server",
			raw:     withNoServer(),
			want:    "缺少 server",
			secrets: nil,
		},
		{
			name:    "invalid tls-server-name",
			raw:     withClusterExtra("    tls-server-name: api.internal/path"),
			want:    "tls-server-name",
			secrets: nil,
		},
		{
			name:    "tls-server-name with whitespace",
			raw:     withClusterExtra(`    tls-server-name: "bad name"`),
			want:    "tls-server-name",
			secrets: nil,
		},
		{
			name:    "impersonation",
			raw:     withUserExtra("    as: cluster-admin-secret"),
			want:    "impersonation",
			secrets: []string{"cluster-admin-secret"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, inspectErr := Inspect([]byte(tc.raw))
			if inspectErr == nil {
				t.Fatalf("Inspect() accepted unsupported kubeconfig")
			}
			if !strings.Contains(inspectErr.Error(), tc.want) {
				t.Errorf("Inspect() error = %q, want substring %q", inspectErr.Error(), tc.want)
			}
			for i, secret := range tc.secrets {
				if strings.Contains(inspectErr.Error(), secret) {
					t.Errorf("Inspect() error leaked secret material (marker %d)", i)
				}
			}

			_, selectErr := Select([]byte(tc.raw), "")
			if selectErr == nil {
				t.Fatalf("Select() accepted unsupported kubeconfig")
			}
			if !strings.Contains(selectErr.Error(), tc.want) {
				t.Errorf("Select() error = %q, want substring %q", selectErr.Error(), tc.want)
			}
			for i, secret := range tc.secrets {
				if strings.Contains(selectErr.Error(), secret) {
					t.Errorf("Select() error leaked secret material (marker %d)", i)
				}
			}
		})
	}
}

func TestRejectMalformedInput(t *testing.T) {
	valid := baseFixture().render()

	duplicateContexts := `apiVersion: v1
current-context: ctx
clusters:
- name: c
  cluster:
    server: https://api.example.com:6443
users:
- name: u
  user:
    token: test-token
contexts:
- name: ctx
  context:
    cluster: c
    user: u
- name: ctx
  context:
    cluster: c
    user: u
`
	duplicateClusters := `apiVersion: v1
current-context: ctx
clusters:
- name: c
  cluster:
    server: https://api.example.com:6443
- name: c
  cluster:
    server: https://api.example.com:6443
users:
- name: u
  user:
    token: test-token
contexts:
- name: ctx
  context:
    cluster: c
    user: u
`
	duplicateUsers := `apiVersion: v1
current-context: ctx
clusters:
- name: c
  cluster:
    server: https://api.example.com:6443
users:
- name: u
  user:
    token: test-token
- name: u
  user:
    token: test-token-two
contexts:
- name: ctx
  context:
    cluster: c
    user: u
`
	cases := []struct {
		name    string
		raw     string
		want    string
		secrets []string
	}{
		{name: "empty", raw: "", want: "为空"},
		{name: "whitespace only", raw: " \n\t\n", want: "为空"},
		{name: "comments only", raw: "# only a comment\n", want: "为空"},
		{
			name:    "invalid YAML syntax",
			raw:     "clusters: [\n  token: secret-yaml-token\n",
			want:    "YAML",
			secrets: []string{"secret-yaml-token"},
		},
		{
			name: "YAML type error",
			raw: `apiVersion: v1
clusters:
- name: c
  cluster:
    server: https://api.example.com:6443
    insecure-skip-tls-verify: "secret-yaml-scalar"
`,
			want:    "YAML 字段类型",
			secrets: []string{"secret-yaml-scalar"},
		},
		{name: "not a mapping", raw: "just-a-string", want: "YAML"},
		{name: "no contexts", raw: "apiVersion: v1\nkind: Config\nclusters: []\n", want: "中没有上下文"},
		{name: "multiple documents", raw: valid + "---\nother: doc\n", want: "只能包含一个 YAML 文档"},
		{name: "duplicate contexts", raw: duplicateContexts, want: "重复的上下文"},
		{name: "duplicate clusters", raw: duplicateClusters, want: "重复的集群"},
		{name: "duplicate users", raw: duplicateUsers, want: "重复的用户"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, inspectErr := Inspect([]byte(tc.raw))
			if inspectErr == nil {
				t.Fatalf("Inspect() accepted malformed input")
			}
			if !strings.Contains(inspectErr.Error(), tc.want) {
				t.Errorf("Inspect() error = %q, want substring %q", inspectErr.Error(), tc.want)
			}
			for i, secret := range tc.secrets {
				if strings.Contains(inspectErr.Error(), secret) {
					t.Errorf("Inspect() error leaked secret material (marker %d)", i)
				}
			}
			if _, err := Select([]byte(tc.raw), "ctx"); err == nil {
				t.Fatalf("Select() accepted malformed input")
			}
		})
	}
}

func TestInputSizeCap(t *testing.T) {
	tooLarge := bytes.Repeat([]byte(" "), maxInputBytes+1)
	if _, err := Inspect(tooLarge); err == nil || !strings.Contains(err.Error(), "大小上限") {
		t.Fatalf("Inspect(oversized) error = %v, want size cap error", err)
	}
	if _, err := Select(tooLarge, "ctx"); err == nil || !strings.Contains(err.Error(), "大小上限") {
		t.Fatalf("Select(oversized) error = %v, want size cap error", err)
	}
}

// TestMultipleContextsStrictValidation verifies that a kubeconfig containing an
// unsupported context is rejected as a whole, so preview and selection agree on
// what can be imported.
func TestMultipleContextsStrictValidation(t *testing.T) {
	raw := `apiVersion: v1
current-context: good
clusters:
- name: good-cluster
  cluster:
    server: https://good.example.com:6443
- name: bad-cluster
  cluster:
    server: https://bad.example.com:6443
users:
- name: good-user
  user:
    token: test-token-good
- name: bad-user
  user:
    exec:
      command: aws
contexts:
- name: good
  context:
    cluster: good-cluster
    user: good-user
- name: bad
  context:
    cluster: bad-cluster
    user: bad-user
`
	if _, err := Inspect([]byte(raw)); err == nil || !strings.Contains(err.Error(), "exec") {
		t.Fatalf("Inspect() error = %v, want exec rejection", err)
	}
	if _, err := Select([]byte(raw), "good"); err == nil || !strings.Contains(err.Error(), "exec") {
		t.Fatalf("Select(good) error = %v, want whole-file exec rejection", err)
	}
}

func TestSupportedEdgeCases(t *testing.T) {
	certs := newTestCerts(t)
	caBundle := append(append([]byte{}, certs.caPEM...), certs.caPEM...)

	t.Run("insecure-skip-tls-verify false is allowed", func(t *testing.T) {
		raw := []byte(withClusterExtra("    insecure-skip-tls-verify: false"))
		infos, err := Inspect(raw)
		if err != nil {
			t.Fatalf("Inspect() error = %v", err)
		}
		if len(infos) != 1 || infos[0].HasCA {
			t.Fatalf("Inspect() = %+v, want one context without CA", infos)
		}
		if _, err := Select(raw, "ctx"); err != nil {
			t.Fatalf("Select() error = %v", err)
		}
	})

	t.Run("UTF-8 BOM is accepted", func(t *testing.T) {
		raw := append([]byte{0xef, 0xbb, 0xbf}, []byte(baseFixture().render())...)
		infos, err := Inspect(raw)
		if err != nil {
			t.Fatalf("Inspect() error = %v", err)
		}
		if len(infos) != 1 || infos[0].Name != "ctx" {
			t.Fatalf("Inspect() = %+v, want one ctx", infos)
		}
	})

	t.Run("CA bundle with multiple certificates", func(t *testing.T) {
		raw := []byte(withClusterExtra("    certificate-authority-data: " + b64(caBundle)))
		sel, err := Select(raw, "ctx")
		if err != nil {
			t.Fatalf("Select() error = %v", err)
		}
		if !bytes.Equal(sel.CAPEM, caBundle) {
			t.Fatalf("CAPEM does not match the decoded CA bundle")
		}
	})

	t.Run("exec null is treated as absent", func(t *testing.T) {
		raw := []byte(withUserExtra("    exec: null"))
		if _, err := Select(raw, "ctx"); err != nil {
			t.Fatalf("Select() error = %v", err)
		}
	})

	t.Run("client key with openssl EC PARAMETERS block", func(t *testing.T) {
		params := pem.EncodeToMemory(&pem.Block{
			Type:  "EC PARAMETERS",
			Bytes: []byte{0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07},
		})
		keyWithParams := append(append([]byte{}, params...), certs.keyPEM...)
		f := baseFixture()
		f.userLines = []string{
			"    client-certificate-data: " + b64(certs.certPEM),
			"    client-key-data: " + b64(keyWithParams),
		}
		sel, err := Select([]byte(f.render()), "ctx")
		if err != nil {
			t.Fatalf("Select() error = %v", err)
		}
		if !bytes.Equal(sel.ClientKey, keyWithParams) {
			t.Errorf("ClientKey does not match decoded key PEM")
		}
	})

	t.Run("token and tls-server-name are trimmed", func(t *testing.T) {
		f := baseFixture()
		f.userLines = []string{`    token: "  test-token  "`}
		f.clusterLines = []string{`    tls-server-name: "  api.internal  "`}
		sel, err := Select([]byte(f.render()), "ctx")
		if err != nil {
			t.Fatalf("Select() error = %v", err)
		}
		if sel.Token != "test-token" {
			t.Errorf("Token = %q, want trimmed test-token", sel.Token)
		}
		if sel.TLSServerName != "api.internal" {
			t.Errorf("TLSServerName = %q, want trimmed api.internal", sel.TLSServerName)
		}
	})

	t.Run("server trailing slash normalized", func(t *testing.T) {
		f := baseFixture()
		f.server = "https://api.example.com:6443/"
		raw := []byte(f.render())
		infos, err := Inspect(raw)
		if err != nil {
			t.Fatalf("Inspect() error = %v", err)
		}
		if infos[0].APIServer != "https://api.example.com:6443" {
			t.Errorf("Inspect APIServer = %q", infos[0].APIServer)
		}
		sel, err := Select(raw, "ctx")
		if err != nil {
			t.Fatalf("Select() error = %v", err)
		}
		if sel.APIServer != "https://api.example.com:6443" {
			t.Errorf("Select APIServer = %q", sel.APIServer)
		}
	})
}
