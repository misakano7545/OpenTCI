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
