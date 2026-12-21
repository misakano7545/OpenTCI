package common

import (
	"encoding/base64"
	"testing"
)

func TestSignMatchesProtocolFormula(t *testing.T) {
	// MD5("method&params&timestamp&pcdm") — values computed independently.
	if got := Sign("", "method.baseInfo", nil, 1700000000); got != "f47abaf8072943e7dc4f2a8ed645c9db" {
		t.Fatalf("Sign baseInfo = %s", got)
	}
	if got := Sign("", "method.device.rename", map[string]any{"b": "x", "a": 1}, 1700000001); got != "2c2a2a83857c69f3e522046ba5c99c5e" {
		t.Fatalf("Sign rename (sorted keys) = %s", got)
	}
	// A JSON string payload is normalised the same way; bad JSON becomes {}.
	if Sign("", "m", `{"b":1,"a":2}`, 1) != Sign("", "m", map[string]any{"a": 2, "b": 1}, 1) {
		t.Fatal("string params not normalised")
	}
	if Sign("", "m", "not json", 1) != Sign("", "m", nil, 1) {
		t.Fatal("bad json params should sign as {}")
	}
	sign := Sign("", "m", map[string]any{"a": 1}, 5)
	if !VerifySign("", "m", map[string]any{"a": 1}, 5, sign) {
		t.Fatal("VerifySign rejected a valid signature")
	}
	if VerifySign("", "m", map[string]any{"a": 2}, 5, sign) {
		t.Fatal("VerifySign accepted changed params")
	}
}

func TestSuperConnectKeyAndPayload(t *testing.T) {
	if len(SuperConnectKey) != 32 {
		t.Fatalf("key length %d", len(SuperConnectKey))
	}
	if b, err := base64.StdEncoding.DecodeString("MTE1YTU4NmQxOTRiNDM3Y2E4ZmU3YWRiZTUxOGJjNzM="); err != nil || string(b) != SuperConnectKey {
		t.Fatalf("key mismatch with protocol literal: %v %q", err, b)
	}
	enc, err := EncryptPayload(SuperConnectKey, `{"method":"ping"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(enc)%4 != 0 || enc == `{"method":"ping"}` {
		t.Fatalf("ciphertext not base64 block: %q", enc)
	}
	dec, err := DecryptPayload(SuperConnectKey, enc)
	if err != nil || dec != `{"method":"ping"}` {
		t.Fatalf("roundtrip: %q %v", dec, err)
	}
	if _, err := DecryptPayload(SuperConnectKey, "%%%"); err == nil {
		t.Fatal("expected error for non-base64")
	}
	if _, err := DecryptPayload("00000000000000000000000000000000", enc); err == nil {
		t.Fatal("expected error for wrong key")
	}
}

// TestSuperConnectVectorFromOpenSSL checks the super_connect AES-256-ECB +
// PKCS#7 + base64 envelope against a ciphertext produced by an independent
// implementation (openssl enc -aes-256-ecb -K hex(SuperConnectKey)).
func TestSuperConnectVectorFromOpenSSL(t *testing.T) {
	plain := `{"messageId":"abc","method":"method.baseInfo","param":{},"timestamp":1700000000,"sign":""}`
	want := "+uvx0u7SyC3W/WMprXLHriKBzqsVNFOSeRseNCEvxQ9o7ZfTFoC/THHwkGubDcz2ILgOaGi413OxiWEwJ/iHNmekLc6/kMjIJTntkv/SlehCpGHGjpJDKsXrIzSGux4r"
	dec, err := DecryptPayload(SuperConnectKey, want)
	if err != nil || dec != plain {
		t.Fatalf("decrypt openssl vector: %q %v", dec, err)
	}
	enc, err := EncryptPayload(SuperConnectKey, plain)
	if err != nil || enc != want {
		t.Fatalf("encrypt mismatch: %q %v", enc, err)
	}
}
