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
