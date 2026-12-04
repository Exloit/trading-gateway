package security

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestCredentialsEncryption(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	vault, err := NewVault(key)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("API credentials")
	first, err := vault.Seal("account-1", data)
	if err != nil {
		t.Fatal(err)
	}
	second, err := vault.Seal("account-1", data)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) || bytes.Contains(first, data) {
		t.Fatal("ciphertext should be randomized and confidential")
	}
	got, err := vault.Open("account-1", first)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	if _, err := vault.Open("another-account", first); err == nil {
		t.Fatal("ciphertext moved to another account")
	}
	first[len(first)-1] ^= 1
	if _, err := vault.Open("account-1", first); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	if _, err := NewVault(base64.StdEncoding.EncodeToString(make([]byte, 16))); err == nil {
		t.Fatal("short key accepted")
	}
}
