package kube

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testPKI generates ephemeral CA/server/client material in memory. Nothing in
// this file is a real credential.
type testPKI struct {
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	caPool *x509.CertPool
}

type testCert struct {
	certPEM []byte
	keyPEM  []byte
	tlsCert tls.Certificate
	cert    *x509.Certificate
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kube-client-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return &testPKI{caCert: caCert, caKey: key, caPool: pool}
}

func (p *testPKI) issue(t *testing.T, cn string, dnsNames []string, ips []net.IP, usage x509.ExtKeyUsage) testCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatalf("generate serial: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{usage},
		DNSNames:              dnsNames,
		IPAddresses:           ips,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, p.caCert, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("build TLS key pair: %v", err)
	}
	return testCert{certPEM: certPEM, keyPEM: keyPEM, tlsCert: tlsCert, cert: cert}
}

func serverIPs() []net.IP {
	return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
}

func startTestTLSServer(t *testing.T, serverCert tls.Certificate, clientCAs *x509.CertPool, requireClientCert bool, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	tlsConfig := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{serverCert},
	}
	if requireClientCert {
		tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
		tlsConfig.ClientCAs = clientCAs
	}
	srv.TLS = tlsConfig
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

type capturedRequest struct {
	method          string
	path            string
	auth            string
	userAgent       string
	accept          string
	contentType     string
	sni             string
	clientCN        string
	clientCertCount int
}

type requestLog struct {
	mu    sync.Mutex
	items []capturedRequest
}

func (l *requestLog) record(r *http.Request) {
	item := capturedRequest{
		method:      r.Method,
		path:        r.URL.Path,
		auth:        r.Header.Get("Authorization"),
		userAgent:   r.Header.Get("User-Agent"),
		accept:      r.Header.Get("Accept"),
		contentType: r.Header.Get("Content-Type"),
	}
	if r.TLS != nil {
		item.sni = r.TLS.ServerName
		item.clientCertCount = len(r.TLS.PeerCertificates)
		if len(r.TLS.PeerCertificates) > 0 {
			item.clientCN = r.TLS.PeerCertificates[0].Subject.CommonName
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, item)
}

func (l *requestLog) snapshot() []capturedRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]capturedRequest(nil), l.items...)
}

func (l *requestLog) handler(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l.record(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestNewClientConfigValidation(t *testing.T) {
	p := newTestPKI(t)
	clientCert := p.issue(t, "test-client", nil, nil, x509.ExtKeyUsageClientAuth)
	otherClient := p.issue(t, "other-client", nil, nil, x509.ExtKeyUsageClientAuth)
	const apiServer = "https://api.example.com:6443"
	tokenFn := func() (string, error) { return "test-token", nil }

	cases := []struct {
		name           string
		cfg            Config
		wantErr        string
		secrets        []string
		wantCert       bool
		wantServerName string
	}{
		{
			name:    "no credential",
			cfg:     Config{APIServer: apiServer},
			wantErr: "令牌不可用",
		},
		{
			name: "token only",
			cfg:  Config{APIServer: apiServer, Token: tokenFn},
		},
		{
			name: "tls server name override",
			cfg: Config{
				APIServer: apiServer, Token: tokenFn, TLSServerName: "  api.internal  ",
			},
			wantServerName: "api.internal",
		},
		{
			name: "client certificate only",
			cfg: Config{
				APIServer:         apiServer,
				ClientCertificate: clientCert.certPEM,
				ClientKey:         clientCert.keyPEM,
			},
			wantCert: true,
		},
		{
			name: "token and client certificate",
			cfg: Config{
				APIServer: apiServer, Token: tokenFn,
				ClientCertificate: clientCert.certPEM,
				ClientKey:         clientCert.keyPEM,
			},
			wantCert: true,
		},
		{
			name:    "certificate without key",
			cfg:     Config{APIServer: apiServer, ClientCertificate: clientCert.certPEM},
			wantErr: "同时配置",
			secrets: []string{string(clientCert.certPEM)},
		},
		{
			name:    "key without certificate",
			cfg:     Config{APIServer: apiServer, ClientKey: clientCert.keyPEM},
			wantErr: "同时配置",
			secrets: []string{string(clientCert.keyPEM)},
		},
		{
			name: "invalid certificate PEM",
			cfg: Config{
				APIServer:         apiServer,
				ClientCertificate: []byte("not-a-cert-secret"),
				ClientKey:         clientCert.keyPEM,
			},
			wantErr: "证书或私钥无效",
			secrets: []string{"not-a-cert-secret", string(clientCert.keyPEM)},
		},
		{
			name: "invalid key PEM",
			cfg: Config{
				APIServer:         apiServer,
				ClientCertificate: clientCert.certPEM,
				ClientKey:         []byte("not-a-key-secret"),
			},
			wantErr: "证书或私钥无效",
			secrets: []string{"not-a-key-secret", string(clientCert.certPEM)},
		},
		{
			name: "mismatched certificate and key",
			cfg: Config{
				APIServer:         apiServer,
				ClientCertificate: clientCert.certPEM,
				ClientKey:         otherClient.keyPEM,
			},
			wantErr: "证书或私钥无效",
			secrets: []string{string(clientCert.certPEM), string(otherClient.keyPEM)},
		},
		{
			name:    "http api server",
			cfg:     Config{APIServer: "http://api.example.com:6443", Token: tokenFn},
			wantErr: "https",
		},
		{
			name:    "userinfo in api server",
			cfg:     Config{APIServer: "https://user:secret-password@api.example.com:6443", Token: tokenFn},
			wantErr: "不允许携带凭据",
			secrets: []string{"secret-password"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClient(tc.cfg)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("NewClient() succeeded, want error containing %q", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("NewClient() error = %q, want substring %q", err.Error(), tc.wantErr)
				}
				for i, secret := range tc.secrets {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("NewClient() error leaked secret material (marker %d)", i)
					}
				}
				if strings.Contains(err.Error(), "BEGIN CERTIFICATE") || strings.Contains(err.Error(), "BEGIN EC PRIVATE KEY") {
					t.Errorf("NewClient() error leaked PEM content")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			if client.certAuth != tc.wantCert {
				t.Errorf("certAuth = %v, want %v", client.certAuth, tc.wantCert)
			}
			transport, ok := client.http.Transport.(*http.Transport)
			if !ok || transport.TLSClientConfig == nil {
				t.Fatalf("client transport missing TLS config")
			}
			tlsConfig := transport.TLSClientConfig
			if tlsConfig.MinVersion != tls.VersionTLS12 {
				t.Errorf("MinVersion = %#x, want TLS 1.2 (%#x)", tlsConfig.MinVersion, tls.VersionTLS12)
			}
			if got := len(tlsConfig.Certificates); (got > 0) != tc.wantCert {
				t.Errorf("TLS certificates = %d, want cert=%v", got, tc.wantCert)
			}
			if tlsConfig.ServerName != tc.wantServerName {
				t.Errorf("ServerName = %q, want %q", tlsConfig.ServerName, tc.wantServerName)
			}
			if client.http.CheckRedirect == nil {
				t.Errorf("CheckRedirect is nil; redirects would be followed")
			}
		})
	}
}

func TestClientBearerTokenRequest(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "127.0.0.1", []string{"localhost"}, serverIPs(), x509.ExtKeyUsageServerAuth)
	log := &requestLog{}
	srv := startTestTLSServer(t, serverCert.tlsCert, nil, false,
		log.handler(http.StatusOK, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"demo"}}`))

	var tokenCalls atomic.Int32
	client, err := NewClient(Config{
		APIServer: srv.URL,
		RootCAs:   p.caPool,
		Token: func() (string, error) {
			tokenCalls.Add(1)
			return "test-bearer-token", nil
		},
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	raw, err := client.Get(context.Background(), Namespaces, "", "demo")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if !strings.Contains(string(raw), `"name":"demo"`) {
		t.Errorf("Get() body = %s", raw)
	}
	requests := log.snapshot()
	if len(requests) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(requests))
	}
	req := requests[0]
	if req.method != http.MethodGet || req.path != "/api/v1/namespaces/demo" {
		t.Errorf("request = %s %s, want GET /api/v1/namespaces/demo", req.method, req.path)
	}
	if req.auth != "Bearer test-bearer-token" {
		t.Errorf("Authorization = %q, want bearer token", req.auth)
	}
	if req.userAgent != "a2a-agent-hub" {
		t.Errorf("User-Agent = %q", req.userAgent)
	}
	if req.accept != "application/json" {
		t.Errorf("Accept = %q", req.accept)
	}
	if tokenCalls.Load() != 1 {
		t.Errorf("token func calls = %d, want 1", tokenCalls.Load())
	}
}

func TestClientCertificateOnlyRequest(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "127.0.0.1", []string{"localhost"}, serverIPs(), x509.ExtKeyUsageServerAuth)
	clientCert := p.issue(t, "test-client", nil, nil, x509.ExtKeyUsageClientAuth)
	log := &requestLog{}
	srv := startTestTLSServer(t, serverCert.tlsCert, p.caPool, true,
		log.handler(http.StatusOK, `{"metadata":{"name":"demo"}}`))

	client, err := NewClient(Config{
		APIServer:         srv.URL,
		RootCAs:           p.caPool,
		ClientCertificate: clientCert.certPEM,
		ClientKey:         clientCert.keyPEM,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	requests := log.snapshot()
	if len(requests) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(requests))
	}
	req := requests[0]
	if req.clientCertCount != 1 || req.clientCN != "test-client" {
		t.Errorf("mTLS client cert = count %d CN %q, want 1 / test-client", req.clientCertCount, req.clientCN)
	}
	if req.auth != "" {
		t.Errorf("Authorization = %q, want empty for cert-only client", req.auth)
	}
}

func TestClientTokenAndCertificateRequest(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "127.0.0.1", []string{"localhost"}, serverIPs(), x509.ExtKeyUsageServerAuth)
	clientCert := p.issue(t, "test-client", nil, nil, x509.ExtKeyUsageClientAuth)
	log := &requestLog{}
	srv := startTestTLSServer(t, serverCert.tlsCert, p.caPool, true,
		log.handler(http.StatusOK, `{"metadata":{"name":"demo"}}`))

	client, err := NewClient(Config{
		APIServer:         srv.URL,
		RootCAs:           p.caPool,
		Token:             func() (string, error) { return "test-token", nil },
		ClientCertificate: clientCert.certPEM,
		ClientKey:         clientCert.keyPEM,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	requests := log.snapshot()
	if len(requests) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(requests))
	}
	req := requests[0]
	if req.auth != "Bearer test-token" {
		t.Errorf("Authorization = %q, want bearer token", req.auth)
	}
	if req.clientCertCount != 1 || req.clientCN != "test-client" {
		t.Errorf("mTLS client cert = count %d CN %q, want 1 / test-client", req.clientCertCount, req.clientCN)
	}
}

func TestClientCertWithOptionalToken(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "127.0.0.1", []string{"localhost"}, serverIPs(), x509.ExtKeyUsageServerAuth)
	clientCert := p.issue(t, "test-client", nil, nil, x509.ExtKeyUsageClientAuth)

	for _, token := range []string{"", "   "} {
		t.Run(fmt.Sprintf("token %q", token), func(t *testing.T) {
			log := &requestLog{}
			srv := startTestTLSServer(t, serverCert.tlsCert, p.caPool, true,
				log.handler(http.StatusOK, `{"metadata":{"name":"demo"}}`))
			client, err := NewClient(Config{
				APIServer:         srv.URL,
				RootCAs:           p.caPool,
				Token:             func() (string, error) { return token, nil },
				ClientCertificate: clientCert.certPEM,
				ClientKey:         clientCert.keyPEM,
			})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			requests := log.snapshot()
			if len(requests) != 1 {
				t.Fatalf("server saw %d requests, want 1", len(requests))
			}
			if requests[0].auth != "" {
				t.Errorf("Authorization = %q, want empty when token is empty", requests[0].auth)
			}
			if requests[0].clientCertCount != 1 {
				t.Errorf("client cert count = %d, want 1", requests[0].clientCertCount)
			}
		})
	}

	t.Run("token func error still surfaces with client cert", func(t *testing.T) {
		log := &requestLog{}
		srv := startTestTLSServer(t, serverCert.tlsCert, p.caPool, true,
			log.handler(http.StatusOK, `{"metadata":{"name":"demo"}}`))
		sentinel := errors.New("token source unavailable")
		client, err := NewClient(Config{
			APIServer:         srv.URL,
			RootCAs:           p.caPool,
			Token:             func() (string, error) { return "", sentinel },
			ClientCertificate: clientCert.certPEM,
			ClientKey:         clientCert.keyPEM,
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); !errors.Is(err, sentinel) {
			t.Fatalf("Get() error = %v, want wrapped token error", err)
		}
		if got := len(log.snapshot()); got != 0 {
			t.Errorf("server saw %d requests after token error, want 0", got)
		}
	})
}

func TestClientTokenFuncErrorSurfaces(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "127.0.0.1", []string{"localhost"}, serverIPs(), x509.ExtKeyUsageServerAuth)
	log := &requestLog{}
	srv := startTestTLSServer(t, serverCert.tlsCert, nil, false,
		log.handler(http.StatusOK, `{"metadata":{"name":"demo"}}`))

	t.Run("token error", func(t *testing.T) {
		sentinel := errors.New("token source failed")
		client, err := NewClient(Config{
			APIServer: srv.URL,
			RootCAs:   p.caPool,
			Token:     func() (string, error) { return "", sentinel },
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); !errors.Is(err, sentinel) {
			t.Fatalf("Get() error = %v, want wrapped token error", err)
		}
		if got := len(log.snapshot()); got != 0 {
			t.Errorf("server saw %d requests after token error, want 0", got)
		}
	})

	t.Run("empty token without client cert", func(t *testing.T) {
		client, err := NewClient(Config{
			APIServer: srv.URL,
			RootCAs:   p.caPool,
			Token:     func() (string, error) { return "", nil },
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err == nil || !strings.Contains(err.Error(), "令牌为空") {
			t.Fatalf("Get() error = %v, want empty-token error", err)
		}
		if got := len(log.snapshot()); got != 0 {
			t.Errorf("server saw %d requests with empty token, want 0", got)
		}
	})

	t.Run("token is trimmed", func(t *testing.T) {
		client, err := NewClient(Config{
			APIServer: srv.URL,
			RootCAs:   p.caPool,
			Token:     func() (string, error) { return "  test-token  ", nil },
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		requests := log.snapshot()
		if len(requests) != 1 || requests[0].auth != "Bearer test-token" {
			t.Fatalf("requests = %+v, want Authorization Bearer test-token", requests)
		}
	})
}

func TestClientRedirectRejected(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"metadata":{"name":"redirect-target"}}`))
	}))
	t.Cleanup(target.Close)

	log := &requestLog{}
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		http.Redirect(w, r, target.URL+"/stolen", http.StatusFound)
	}))
	t.Cleanup(source.Close)

	pool := x509.NewCertPool()
	pool.AddCert(source.Certificate())
	pool.AddCert(target.Certificate())

	client, err := NewClient(Config{
		APIServer: source.URL,
		RootCAs:   pool,
		Token:     func() (string, error) { return "redirect-token", nil },
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	_, err = client.Get(context.Background(), Namespaces, "", "demo")
	if err == nil {
		t.Fatal("Get() followed a redirect, want an error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
		t.Fatalf("Get() error = %v (%T), want *APIError with status 302", err, err)
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("redirect target received %d requests, want 0", got)
	}
	requests := log.snapshot()
	if len(requests) != 1 {
		t.Fatalf("source saw %d requests, want 1", len(requests))
	}
	if requests[0].auth != "Bearer redirect-token" {
		t.Errorf("source Authorization = %q, want bearer token", requests[0].auth)
	}
}

func TestClientTLSServerNameAndVerification(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "api.internal.test", []string{"api.internal.test"}, nil, x509.ExtKeyUsageServerAuth)
	log := &requestLog{}
	srv := startTestTLSServer(t, serverCert.tlsCert, nil, false,
		log.handler(http.StatusOK, `{"metadata":{"name":"demo"}}`))
	tokenFn := func() (string, error) { return "test-token", nil }

	t.Run("tls server name override verifies and sets SNI", func(t *testing.T) {
		client, err := NewClient(Config{
			APIServer: srv.URL, RootCAs: p.caPool, TLSServerName: "api.internal.test", Token: tokenFn,
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		requests := log.snapshot()
		if len(requests) != 1 {
			t.Fatalf("server saw %d requests, want 1", len(requests))
		}
		if requests[0].sni != "api.internal.test" {
			t.Errorf("SNI = %q, want api.internal.test", requests[0].sni)
		}
	})

	// Every request below must fail during TLS verification, before any HTTP
	// request reaches the handler. The successful request above is the only
	// one recorded.
	before := len(log.snapshot())

	t.Run("no override fails against IP without IP SAN", func(t *testing.T) {
		client, err := NewClient(Config{APIServer: srv.URL, RootCAs: p.caPool, Token: tokenFn})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err == nil {
			t.Fatal("Get() succeeded without a matching server name")
		}
	})

	t.Run("wrong override fails", func(t *testing.T) {
		client, err := NewClient(Config{
			APIServer: srv.URL, RootCAs: p.caPool, TLSServerName: "wrong.internal.test", Token: tokenFn,
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err == nil {
			t.Fatal("Get() succeeded with wrong tls server name")
		}
	})

	t.Run("system roots are used when RootCAs is nil", func(t *testing.T) {
		client, err := NewClient(Config{
			APIServer: srv.URL, TLSServerName: "api.internal.test", Token: tokenFn,
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		if _, err := client.Get(context.Background(), Namespaces, "", "demo"); err == nil {
			t.Fatal("Get() trusted a self-signed certificate without RootCAs")
		}
	})

	if after := len(log.snapshot()); after != before {
		t.Errorf("server saw %d additional requests after failed TLS verification, want 0", after-before)
	}
}

func TestClientAPIErrorMapping(t *testing.T) {
	p := newTestPKI(t)
	serverCert := p.issue(t, "127.0.0.1", []string{"localhost"}, serverIPs(), x509.ExtKeyUsageServerAuth)

	cases := []struct {
		name      string
		status    int
		body      string
		wantError string
		reason    string
		message   string
		notFound  bool
		forbidden bool
		conflict  bool
	}{
		{
			name:      "forbidden",
			status:    http.StatusForbidden,
			body:      `{"reason":"Forbidden","message":"denied"}`,
			wantError: "kubernetes API 403: denied",
			reason:    "Forbidden",
			message:   "denied",
			forbidden: true,
		},
		{
			name:      "not found",
			status:    http.StatusNotFound,
			body:      `{"reason":"NotFound","message":"missing"}`,
			wantError: "kubernetes API 404: missing",
			reason:    "NotFound",
			message:   "missing",
			notFound:  true,
		},
		{
			name:      "conflict",
			status:    http.StatusConflict,
			body:      `{"reason":"Conflict","message":"changed"}`,
			wantError: "kubernetes API 409: changed",
			reason:    "Conflict",
			message:   "changed",
			conflict:  true,
		},
		{
			name:      "non-json error body",
			status:    http.StatusInternalServerError,
			body:      "upstream exploded",
			wantError: "kubernetes API 500: Internal Server Error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := &requestLog{}
			srv := startTestTLSServer(t, serverCert.tlsCert, nil, false, log.handler(tc.status, tc.body))
			client, err := NewClient(Config{
				APIServer: srv.URL,
				RootCAs:   p.caPool,
				Token:     func() (string, error) { return "test-token", nil },
			})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			_, err = client.Get(context.Background(), Namespaces, "", "demo")
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("Get() error = %v (%T), want *APIError", err, err)
			}
			if apiErr.Status != tc.status || apiErr.Reason != tc.reason || apiErr.Message != tc.message {
				t.Errorf("APIError = %+v, want status=%d reason=%q message=%q", apiErr, tc.status, tc.reason, tc.message)
			}
			if err.Error() != tc.wantError {
				t.Errorf("Error() = %q, want %q", err.Error(), tc.wantError)
			}
			if IsNotFound(err) != tc.notFound || IsForbidden(err) != tc.forbidden || IsConflict(err) != tc.conflict {
				t.Errorf("predicates = notFound:%v forbidden:%v conflict:%v, want %v/%v/%v",
					IsNotFound(err), IsForbidden(err), IsConflict(err), tc.notFound, tc.forbidden, tc.conflict)
			}
			if got := len(log.snapshot()); got != 1 {
				t.Errorf("server saw %d requests, want 1", got)
			}
		})
	}
}
