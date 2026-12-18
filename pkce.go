package vocalstack

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const PKCEMethod = "S256"

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func NewPKCEVerifier() (string, error) { return randomURLSafe(48) }

func NewPKCEVerifierBytes(n int) (string, error) {
	if n < 32 || n > 96 {
		return "", fmt.Errorf("vocalstack: a PKCE verifier takes 32 to 96 random bytes (43 to 128 characters)")
	}
	return randomURLSafe(n)
}

func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func NewPKCEState() (string, error) { return randomURLSafe(24) }
