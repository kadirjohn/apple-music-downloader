// Package secrets implements the platform's authenticated encryption for secrets at
// rest (Telegram bot tokens, linked chat IDs, webhook secrets).
//
// Ciphertext format, versioned so keys can rotate without a schema change:
//
//	v<keyVersion>:<base64(nonce || AES-256-GCM ciphertext)>
//
// The master key comes from a secret mount and is deliberately outside the database
// and its backups, so a stolen backup alone never yields a usable token.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Vault seals and opens secrets with one master key.
type Vault struct {
	key        []byte
	keyVersion int
	aead       cipher.AEAD
}

// ErrKeyMissing signals that the deployment did not configure a master key.
var ErrKeyMissing = errors.New("secrets: master key is not configured")

// ErrDecrypt is returned for any decryption failure. It never includes the reason,
// so an attacker cannot distinguish a bad tag from a bad key.
var ErrDecrypt = errors.New("secrets: decryption failed")

// NewVault derives a 32-byte AES key from the supplied master key material. A key
// of any length is accepted (HKDF-free SHA-256 derivation); production requires at
// least 16 bytes, enforced in config.
func NewVault(masterKey []byte, keyVersion int) (*Vault, error) {
	if len(masterKey) == 0 {
		return nil, ErrKeyMissing
	}
	if keyVersion <= 0 {
		keyVersion = 1
	}
	sum := sha256.Sum256(append([]byte("amdl-platform-vault:"), masterKey...))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{key: sum[:], keyVersion: keyVersion, aead: aead}, nil
}

// KeyVersion reports the version stamped on new ciphertexts.
func (v *Vault) KeyVersion() int { return v.keyVersion }

// Seal encrypts plaintext with a random nonce and returns the versioned envelope.
func (v *Vault) Seal(plaintext string) (string, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := v.aead.Seal(nil, nonce, []byte(plaintext), nil)
	return fmt.Sprintf("v%d:%s", v.keyVersion, base64.RawStdEncoding.EncodeToString(append(nonce, ct...))), nil
}

// Open decrypts a sealed envelope.
func (v *Vault) Open(envelope string) (string, error) {
	verStr, payload, ok := strings.Cut(envelope, ":")
	if !ok || !strings.HasPrefix(verStr, "v") {
		return "", ErrDecrypt
	}
	ver, err := strconv.Atoi(strings.TrimPrefix(verStr, "v"))
	if err != nil {
		return "", ErrDecrypt
	}
	if ver != v.keyVersion {
		return "", fmt.Errorf("secrets: ciphertext key version %d does not match loaded key version %d", ver, v.keyVersion)
	}
	raw, err := base64.RawStdEncoding.DecodeString(payload)
	if err != nil || len(raw) < v.aead.NonceSize() {
		return "", ErrDecrypt
	}
	nonce, ct := raw[:v.aead.NonceSize()], raw[v.aead.NonceSize():]
	pt, err := v.aead.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", ErrDecrypt
	}
	return string(pt), nil
}

// HashKeyed produces an equality-lookup hash for values that must never be stored
// in plaintext (e.g. Telegram user ids). Salting with the master key means a DB dump
// cannot be brute-forced against Telegram's numeric id space.
func (v *Vault) HashKeyed(value string) string {
	h := sha256.New()
	h.Write(v.key)
	h.Write([]byte{0})
	h.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// MaskToken renders a configured secret for the admin UI: only the presence and
// last four characters are shown, never enough to reuse.
func MaskToken(token string) string {
	if token == "" {
		return ""
	}
	if len(token) <= 8 {
		return "••••"
	}
	return "••••" + token[len(token)-4:]
}
