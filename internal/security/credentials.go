package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
)

type Vault struct {
	aead cipher.AEAD
}

func NewVault(encoded string) (*Vault, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("credential master key must be a base64-encoded 32-byte value")
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

func (v *Vault) Seal(account string, data []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, data, []byte(account)), nil
}

// Strategy Secrets use a separate associated-data namespace from exchange accounts.
func (v *Vault) SealStrategySecret(strategy, secret string) ([]byte, error) {
	plaintext := []byte(secret)
	defer clear(plaintext)
	return v.Seal("strategy-webhook:"+strategy, plaintext)
}

func (v *Vault) OpenStrategySecret(strategy string, encrypted []byte) ([]byte, error) {
	return v.Open("strategy-webhook:"+strategy, encrypted)
}

func (v *Vault) Open(account string, data []byte) ([]byte, error) {
	size := v.aead.NonceSize()
	if len(data) < size+v.aead.Overhead() {
		return nil, errors.New("invalid encrypted credential")
	}
	return v.aead.Open(nil, data[:size], data[size:], []byte(account))
}
