package kube

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestExtractSecretKeysReturnsOnlyKeyNames(t *testing.T) {
	value := "not-a-real-secret"
	raw := []byte(`{
		"apiVersion": "v1",
		"kind": "Secret",
		"metadata": {"name": "demo", "namespace": "team", "resourceVersion": "9"},
		"type": "Opaque",
		"data": {
			"Z_KEY": "` + base64.StdEncoding.EncodeToString([]byte(value)) + `",
			"A_KEY": "` + base64.StdEncoding.EncodeToString([]byte("other")) + `"
		}
	}`)
	info, err := ExtractSecretKeys(raw)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if info.Type != "Opaque" || info.Metadata.Name != "demo" || info.Metadata.ResourceVersion != "9" {
		t.Fatalf("metadata/type = %+v", info)
	}
	if strings.Join(info.Keys, ",") != "A_KEY,Z_KEY" {
		t.Fatalf("keys = %v", info.Keys)
	}
}
