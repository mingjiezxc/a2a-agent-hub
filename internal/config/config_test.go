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
