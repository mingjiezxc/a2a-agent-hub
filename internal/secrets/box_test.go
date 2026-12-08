package secrets

import (
	"encoding/base64"
	"testing"
)

func TestBoxRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := box.Encrypt("super-secret")
	if err != nil {
		t.Fatal(err)
	}
	if enc == "super-secret" || enc == "" {
		t.Fatal("expected ciphertext")
	}
	got, err := box.Decrypt(enc)
	if err != nil {
		t.Fatal(err)
	}
	if got != "super-secret" {
		t.Fatalf("got %q", got)
	}
}

func TestBoxWrongKey(t *testing.T) {
	box1, _ := New(make([]byte, 32))
	box2, _ := New(bytesOf(1))
	enc, _ := box1.Encrypt("x")
	if _, err := box2.Decrypt(enc); err == nil {
		t.Fatal("expected decrypt error")
	}
}

func TestBoxEmpty(t *testing.T) {
	box, _ := New(make([]byte, 32))
	if got, err := box.Encrypt(""); err != nil || got != "" {
		t.Fatalf("encrypt empty: %q %v", got, err)
	}
	if got, err := box.Decrypt(""); err != nil || got != "" {
		t.Fatalf("decrypt empty: %q %v", got, err)
	}
}

func TestRandomTokenAndHash(t *testing.T) {
	tok, err := RandomToken(32)
	if err != nil || len(tok) != 43 {
		t.Fatalf("token=%q err=%v", tok, err)
	}
	if _, err := base64.RawURLEncoding.DecodeString(tok); err != nil {
		t.Fatal(err)
	}
	if HashToken("a") == HashToken("b") {
		t.Fatal("hash collision")
	}
	if !EqualHash(HashToken("a"), HashToken("a")) {
		t.Fatal("equal hash failed")
	}
}

func bytesOf(v byte) []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = v
	}
	return b
}
