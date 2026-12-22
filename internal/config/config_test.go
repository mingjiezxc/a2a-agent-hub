package config

import "testing"

func TestLarkTokenURLUsesReachableV2Endpoint(t *testing.T) {
	cfg := &Config{
		LarkOpenBaseURL:     "https://open.feishu.cn",
		LarkAccountsBaseURL: "https://accounts.feishu.cn",
	}
	want := "https://open.feishu.cn/open-apis/authen/v2/oauth/token"
	if got := cfg.LarkTokenURL(); got != want {
		t.Fatalf("LarkTokenURL = %q; want %q", got, want)
	}
}

func TestLoadRequiresPostgresDatabaseURL(t *testing.T) {
	t.Setenv("APP_ENCRYPTION_KEY", "MDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA=")

	t.Setenv("DATABASE_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted an empty DATABASE_URL")
	}

	t.Setenv("DATABASE_URL", "./.data/a2a.db")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted a SQLite path as DATABASE_URL")
	}

	dsn := "postgres://user:pass@localhost:5432/a2a_hub_test?sslmode=disable"
	t.Setenv("DATABASE_URL", dsn)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load with PostgreSQL DSN: %v", err)
	}
	if cfg.DatabaseURL != dsn {
		t.Fatalf("DatabaseURL = %q, want %q", cfg.DatabaseURL, dsn)
	}
}

func loadAttachmentConfig(t *testing.T, env map[string]string) (*Config, error) {
	t.Helper()
	t.Setenv("APP_ENCRYPTION_KEY", "MDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA=")
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/a2a_hub_test?sslmode=disable")
	for _, key := range []string{
		"ATTACHMENTS_S3_ENDPOINT", "ATTACHMENTS_S3_BUCKET", "ATTACHMENTS_S3_REGION",
		"ATTACHMENTS_S3_PREFIX", "ATTACHMENTS_S3_ACCESS_KEY", "ATTACHMENTS_S3_SECRET_KEY",
		"ATTACHMENTS_MAX_BYTES", "ATTACHMENTS_INLINE_MAX_BYTES", "ATTACHMENTS_INLINE_TOTAL_BYTES",
	} {
		t.Setenv(key, "")
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	return Load()
}

func TestAttachmentConfigDisabledByDefault(t *testing.T) {
	cfg, err := loadAttachmentConfig(t, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AttachmentsConfigured() {
		t.Fatal("attachments must be disabled without an endpoint")
	}
	if cfg.AttachmentsS3Bucket != "a2a-hub-attachments" || cfg.AttachmentsS3Prefix != "lark" || cfg.AttachmentsS3Region != "us-east-1" {
		t.Fatalf("defaults = bucket %q prefix %q region %q", cfg.AttachmentsS3Bucket, cfg.AttachmentsS3Prefix, cfg.AttachmentsS3Region)
	}
	if cfg.AttachmentsMaxBytes != 50<<20 || cfg.AttachmentsInlineMaxBytes != 2<<20 || cfg.AttachmentsInlineTotalSize != 6<<20 {
		t.Fatalf("limits = %d/%d/%d", cfg.AttachmentsMaxBytes, cfg.AttachmentsInlineMaxBytes, cfg.AttachmentsInlineTotalSize)
	}
}

func TestAttachmentConfigEnabled(t *testing.T) {
	cfg, err := loadAttachmentConfig(t, map[string]string{
		"ATTACHMENTS_S3_ENDPOINT":        "http://rustfs.ate-system.svc:9000/",
		"ATTACHMENTS_S3_ACCESS_KEY":      "ak",
		"ATTACHMENTS_S3_SECRET_KEY":      "sk",
		"ATTACHMENTS_MAX_BYTES":          "20M",
		"ATTACHMENTS_INLINE_MAX_BYTES":   "1m",
		"ATTACHMENTS_INLINE_TOTAL_BYTES": "4M",
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.AttachmentsConfigured() {
		t.Fatal("attachments must be enabled")
	}
	if cfg.AttachmentsS3Endpoint != "http://rustfs.ate-system.svc:9000" {
		t.Fatalf("endpoint = %q", cfg.AttachmentsS3Endpoint)
	}
	if cfg.AttachmentsMaxBytes != 20<<20 || cfg.AttachmentsInlineMaxBytes != 1<<20 || cfg.AttachmentsInlineTotalSize != 4<<20 {
		t.Fatalf("limits = %d/%d/%d", cfg.AttachmentsMaxBytes, cfg.AttachmentsInlineMaxBytes, cfg.AttachmentsInlineTotalSize)
	}
}

func TestAttachmentConfigRequiresCredentials(t *testing.T) {
	if _, err := loadAttachmentConfig(t, map[string]string{"ATTACHMENTS_S3_ENDPOINT": "http://rustfs:9000"}); err == nil {
		t.Fatal("endpoint without credentials was accepted")
	}
	if _, err := loadAttachmentConfig(t, map[string]string{
		"ATTACHMENTS_S3_ENDPOINT": "ftp://rustfs:9000", "ATTACHMENTS_S3_ACCESS_KEY": "ak", "ATTACHMENTS_S3_SECRET_KEY": "sk",
	}); err == nil {
		t.Fatal("non-http endpoint was accepted")
	}
	if _, err := loadAttachmentConfig(t, map[string]string{
		"ATTACHMENTS_S3_ENDPOINT": "http://rustfs:9000", "ATTACHMENTS_S3_ACCESS_KEY": "ak", "ATTACHMENTS_S3_SECRET_KEY": "sk",
		"ATTACHMENTS_MAX_BYTES": "200M",
	}); err == nil {
		t.Fatal("oversize ATTACHMENTS_MAX_BYTES was accepted")
	}
}

func TestAttachmentInlineMaxIsCappedByTotal(t *testing.T) {
	t.Setenv("ATTACHMENTS_S3_ENDPOINT", "")
	cfg, err := loadAttachmentConfig(t, map[string]string{
		"ATTACHMENTS_INLINE_MAX_BYTES":   "10M",
		"ATTACHMENTS_INLINE_TOTAL_BYTES": "3M",
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AttachmentsInlineMaxBytes != 3<<20 {
		t.Fatalf("inline max = %d, want capped to total", cfg.AttachmentsInlineMaxBytes)
	}
}

func TestAttachmentInlineTotalIsCappedByA2ABudget(t *testing.T) {
	_, err := loadAttachmentConfig(t, map[string]string{
		"ATTACHMENTS_S3_ENDPOINT":        "http://rustfs:9000",
		"ATTACHMENTS_S3_ACCESS_KEY":      "ak",
		"ATTACHMENTS_S3_SECRET_KEY":      "sk",
		"ATTACHMENTS_INLINE_TOTAL_BYTES": "50M",
	})
	if err == nil {
		t.Fatal("inline total above the A2A JSON-RPC budget was accepted")
	}
}

func TestAttachmentOversizeMaxIgnoredWhenDisabled(t *testing.T) {
	cfg, err := loadAttachmentConfig(t, map[string]string{
		"ATTACHMENTS_S3_ENDPOINT": "",
		"ATTACHMENTS_MAX_BYTES":   "200M",
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AttachmentsMaxBytes != 50<<20 {
		t.Fatalf("max bytes = %d, want default when disabled", cfg.AttachmentsMaxBytes)
	}
}
