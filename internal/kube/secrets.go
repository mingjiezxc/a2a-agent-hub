package kube

import (
	"encoding/json"
	"sort"
)

// SecretKeyInfo carries only Secret metadata, type and data key names. The
// values in data are decoded into RawMessage and discarded before this value
// is returned; callers must never serialize the original Secret response.
type SecretKeyInfo struct {
	Metadata ObjectMeta
	Type     string
	Keys     []string
}

// ExtractSecretKeys parses a Secret JSON body and returns only key names.
func ExtractSecretKeys(raw []byte) (SecretKeyInfo, error) {
	var env struct {
		Metadata ObjectMeta                 `json:"metadata"`
		Type     string                     `json:"type"`
		Data     map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return SecretKeyInfo{}, err
	}
	keys := make([]string, 0, len(env.Data))
	for key := range env.Data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env.Data = nil
	return SecretKeyInfo{Metadata: env.Metadata, Type: env.Type, Keys: keys}, nil
}
