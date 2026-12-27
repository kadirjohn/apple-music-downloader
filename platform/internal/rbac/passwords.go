// Package auth implements password hashing, server-side sessions, CSRF and RBAC.
package rbac

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters. These are the OWASP-recommended interactive settings:
// 64 MiB, 3 iterations, 1 lane. Bumping them means bumping argonVersion so old
// hashes still verify and are transparently re-hashed on next login.
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16
	argonVersion = argon2.Version
)

// ErrPasswordMismatch is returned for both wrong password and unknown user; callers
// must not distinguish the two in responses or timing-sensitive branches beyond the
// fixed dummy verify performed by the caller.
var ErrPasswordMismatch = errors.New("auth: password mismatch")

// HashPassword returns a PHC-formatted Argon2id hash:
// `$argon2id$v=19$m=65536,t=3,p=1$<salt>$<key>`.
func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", errors.New("auth: password must be at least 8 characters")
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argonVersion, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks password against a stored PHC hash in constant time with
// respect to the derived key comparison.
func VerifyPassword(password, encoded string) error {
	p, err := parseArgon(encoded)
	if err != nil {
		return ErrPasswordMismatch
	}
	key := argon2.IDKey([]byte(password), p.salt, p.time, p.memory, p.threads, uint32(len(p.key)))
	if subtle.ConstantTimeCompare(key, p.key) != 1 {
		return ErrPasswordMismatch
	}
	return nil
}

// NeedsRehash reports whether a stored hash uses weaker parameters than the current
// policy, so callers can upgrade it after a successful login.
func NeedsRehash(encoded string) bool {
	p, err := parseArgon(encoded)
	if err != nil {
		return true
	}
	return p.time != argonTime || p.memory != argonMemory || p.threads != argonThreads || len(p.key) != argonKeyLen
}

type argonParams struct {
	time    uint32
	memory  uint32
	threads uint8
	salt    []byte
	key     []byte
}

func parseArgon(encoded string) (argonParams, error) {
	var p argonParams
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return p, errors.New("auth: not an argon2id hash")
	}
	verStr := strings.TrimPrefix(parts[2], "v=")
	if verStr == "" {
		return p, errors.New("auth: missing version")
	}
	ver, err := strconv.Atoi(verStr)
	if err != nil || ver != argon2.Version {
		return p, errors.New("auth: unsupported argon2 version")
	}
	var m, t uint32
	var par uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &par); err != nil {
		return p, err
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return p, err
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return p, err
	}
	if m == 0 || t == 0 || par == 0 || len(salt) < 8 || len(key) < 16 {
		return p, errors.New("auth: invalid argon parameters")
	}
	p.time, p.memory, p.threads, p.salt, p.key = t, m, par, salt, key
	return p, nil
}

// DummyVerify burns the same CPU work as a real verification against an unknown user
// so login timing does not reveal whether a username exists.
func DummyVerify(password string) {
	salt := []byte("platform-dummy-salt")
	argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
}
