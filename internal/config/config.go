// Package config loads and validates process configuration from the environment.
package config

import (
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env           string
	Addr          string
	PublicBaseURL string
	// DatabaseURL is the required PostgreSQL DSN (postgres://...).
	DatabaseURL  string
	LogLevel     string
	TrustProxy   bool
	DevLogin     bool
	CookieSecure bool

	EncryptionKey []byte

	AdminOpenIDs []string
	AdminEmails  []string

	LarkBrand           string
	LarkOpenBaseURL     string
	LarkAccountsBaseURL string
	LarkOAuthScopes     []string

	BootstrapLarkAppID       string
	BootstrapLarkAppSecret   string
	BootstrapLarkAppName     string
	BootstrapLarkUseForLogin bool
	// LarkBotEnabled gates long-connection bot clients. OAuth login keeps
	// working when it is false, which is what a staged cutover needs.
	LarkBotEnabled bool

	A2AAllowPrivate bool
	A2ACardTimeout  time.Duration

	MCPAllowPrivate bool
	MCPToolTimeout  time.Duration
	MCPPublicURL    string

	// KagentSource* bootstrap a discovered-agent source on the built-in
	// in-cluster connection at startup. Other cluster associations are created
	// on the Kube Admin page and use their connection's credentials.
	KagentSyncEnabled         bool
	KagentSourceName          string
	KagentSourceNamespace     string
	KagentSourceControllerURL string
	KagentSourceSyncInterval  time.Duration

	// Deprecated Kube Admin namespace bootstrap values. They are copied once
	// into the built-in in-cluster connection on startup when its namespace
	// settings have never been initialized. After that the per-cluster values
	// configured on the Kube Admin page are authoritative; changing these
	// environment variables never overrides saved settings. An empty write list
	// keeps a cluster read-only.
	KubeDiscoveryNamespaces []string
	KubeWriteNamespaces     []string

	OTLPEndpoint         string
	OTELServiceName      string
	OTELMetricUserLabels bool
	GrafanaBaseURL       string

	Version string
}

func Load() (*Config, error) {
	c := &Config{
		Env:           get("APP_ENV", "development"),
		Addr:          get("APP_ADDR", ":8788"),
		PublicBaseURL: strings.TrimRight(get("PUBLIC_BASE_URL", "http://127.0.0.1:8788"), "/"),
		DatabaseURL:   get("DATABASE_URL", ""),
		LogLevel:      get("LOG_LEVEL", "info"),
		TrustProxy:    getBool("TRUST_PROXY", false),
		DevLogin:      getBool("AUTH_DEV_LOGIN", false),

		LarkBrand:                get("LARK_BRAND", "feishu"),
		BootstrapLarkAppID:       get("BOOTSTRAP_LARK_APP_ID", ""),
		BootstrapLarkAppSecret:   get("BOOTSTRAP_LARK_APP_SECRET", ""),
		BootstrapLarkAppName:     get("BOOTSTRAP_LARK_APP_NAME", "A2A Agent Hub"),
		BootstrapLarkUseForLogin: getBool("BOOTSTRAP_LARK_USE_FOR_LOGIN", true),
		LarkBotEnabled:           getBool("LARK_BOT_ENABLED", true),

		A2AAllowPrivate: getBool("A2A_ALLOW_PRIVATE_HOSTS", true),
		A2ACardTimeout:  getDuration("A2A_CARD_TIMEOUT", 15*time.Second),

		MCPAllowPrivate: getBool("MCP_ALLOW_PRIVATE_HOSTS", true),
		MCPToolTimeout:  getDuration("MCP_TOOL_TIMEOUT", 60*time.Second),

		KagentSyncEnabled:         getBool("KAGENT_SYNC_ENABLED", true),
		KagentSourceName:          strings.TrimSpace(get("KAGENT_SOURCE_NAME", "")),
		KagentSourceNamespace:     get("KAGENT_SOURCE_NAMESPACE", "kagent"),
		KagentSourceControllerURL: get("KAGENT_SOURCE_CONTROLLER_URL", "http://kagent-controller.kagent.svc.cluster.local:8083"),
		KagentSourceSyncInterval:  getDuration("KAGENT_SOURCE_SYNC_INTERVAL", 5*time.Minute),

		KubeDiscoveryNamespaces: splitList(get("KUBE_DISCOVERY_NAMESPACES", "")),
		KubeWriteNamespaces:     splitList(get("KUBE_WRITE_NAMESPACES", "")),

		OTLPEndpoint:         get("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		OTELServiceName:      get("OTEL_SERVICE_NAME", "a2a-agent-hub"),
		OTELMetricUserLabels: getBool("OTEL_METRIC_USER_LABELS", true),
		GrafanaBaseURL:       get("GRAFANA_BASE_URL", ""),
	}
	c.MCPPublicURL = get("MCP_PUBLIC_URL", c.PublicBaseURL+"/mcp")
	c.CookieSecure = strings.HasPrefix(strings.ToLower(c.PublicBaseURL), "https://")
	c.DatabaseURL = strings.TrimSpace(c.DatabaseURL)
	if c.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required (PostgreSQL DSN; SQLite support has been removed)")
	}
	lowerDSN := strings.ToLower(c.DatabaseURL)
	if !strings.HasPrefix(lowerDSN, "postgres://") && !strings.HasPrefix(lowerDSN, "postgresql://") {
		return nil, fmt.Errorf("DATABASE_URL must be a postgres:// or postgresql:// DSN; SQLite support has been removed")
	}
	c.KagentSourceNamespace = strings.TrimSpace(c.KagentSourceNamespace)
	if c.KagentSourceNamespace == "" {
		c.KagentSourceNamespace = "kagent"
	}
	c.KagentSourceControllerURL = strings.TrimRight(strings.TrimSpace(c.KagentSourceControllerURL), "/")
	if c.KagentSourceSyncInterval < time.Minute {
		c.KagentSourceSyncInterval = time.Minute
	}

	c.AdminOpenIDs = splitList(get("ADMIN_OPEN_IDS", ""))
	c.AdminEmails = splitList(get("ADMIN_EMAILS", ""))
	c.LarkOAuthScopes = splitList(get("LARK_OAUTH_SCOPES", "contact:user.base:readonly"))

	switch c.LarkBrand {
	case "lark":
		c.LarkOpenBaseURL = get("LARK_OPEN_BASE_URL", "https://open.larksuite.com")
		c.LarkAccountsBaseURL = get("LARK_ACCOUNTS_BASE_URL", "https://accounts.larksuite.com")
	default:
		c.LarkBrand = "feishu"
		c.LarkOpenBaseURL = get("LARK_OPEN_BASE_URL", "https://open.feishu.cn")
		c.LarkAccountsBaseURL = get("LARK_ACCOUNTS_BASE_URL", "https://accounts.feishu.cn")
	}

	key := strings.TrimSpace(os.Getenv("APP_ENCRYPTION_KEY"))
	if key == "" {
		return nil, fmt.Errorf("APP_ENCRYPTION_KEY is required (32-byte base64: openssl rand -base64 32)")
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return nil, fmt.Errorf("APP_ENCRYPTION_KEY must be base64: %w", err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("APP_ENCRYPTION_KEY must decode to 32 bytes, got %d", len(raw))
	}
	c.EncryptionKey = raw

	if c.DevLogin && c.Env != "development" && c.Env != "test" {
		return nil, fmt.Errorf("AUTH_DEV_LOGIN is only allowed when APP_ENV is development or test")
	}
	if c.Addr == "" {
		return nil, fmt.Errorf("APP_ADDR must not be empty")
	}
	return c, nil
}

func (c *Config) IsProduction() bool { return c.Env == "production" }

func (c *Config) LarkRedirectURL() string {
	return c.PublicBaseURL + "/api/auth/lark/callback"
}

func (c *Config) LarkAuthorizeURL() string {
	return c.LarkAccountsBaseURL + "/open-apis/authen/v1/authorize"
}

func (c *Config) LarkTokenURL() string {
	// The v3 accounts endpoint was measured timing out from the production
	// cluster even at 25s, while the v2 endpoint on open.feishu.cn answered the
	// same request in ~0.2s. Use the current v2 OAuth token endpoint.
	return c.LarkOpenBaseURL + "/open-apis/authen/v2/oauth/token"
}

func (c *Config) LarkUserInfoURL() string {
	return c.LarkOpenBaseURL + "/open-apis/authen/v1/user_info"
}

func (c *Config) LarkTenantTokenURL() string {
	return c.LarkOpenBaseURL + "/open-apis/auth/v3/tenant_access_token/internal"
}

func get(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func getBool(key string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return def
	}
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func getDuration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return def
	}
	return d
}

func splitList(v string) []string {
	v = strings.ReplaceAll(v, ";", ",")
	v = strings.ReplaceAll(v, " ", ",")
	var out []string
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// MustAtoi is a small helper used by tests and scripts.
func MustAtoi(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}
