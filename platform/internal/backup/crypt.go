package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// Snapshot encryption.
//
// A backup leaves the host, so it must not be readable by whoever stores it. The
// snapshot is sealed with AES-256-GCM under a key derived from the backup passphrase
// (HKDF-SHA256) — deliberately a *separate* secret from PLATFORM_MASTER_KEY, so
// losing or rotating the vault key never strands a backup and a stolen backup never
// yields the vault key.
//
// File format (all integers big-endian):
//
//	magic  "AMLDBK1\n"   (8 bytes)
//	salt   [16]byte       (HKDF salt, fresh per backup)
//	header {version:1, chunksTotal:4, chunkSize:4}   (9 bytes, authenticated)
//	chunks: repeated {length:4, ciphertext}
//	footer {sha256 of the plaintext stream: 32}      (authenticated with the last chunk)
//
// Chunking keeps memory bounded regardless of database size: each chunk is sealed and
// written immediately, so a 2 GB snapshot never sits in RAM.

const (
	backupMagic   = "AMLDBK1\n"
	chunkSize     = 1 << 20 // 1 MiB plaintext per chunk
	headerVersion = 1
	saltLen       = 16
)

// ErrNoBackupKey signals that encryption was requested without a passphrase.
var ErrNoBackupKey = errors.New("backup: encryption passphrase is not configured")

// ErrCorruptBackup signals a malformed or tampered backup file.
var ErrCorruptBackup = errors.New("backup: corrupt or tampered backup")

// deriveKey expands the passphrase into a 32-byte AES key for this backup's salt.
func deriveKey(passphrase []byte, salt []byte) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, passphrase, salt, "amdl-platform-backup-v1", 32)
	if err != nil {
		return nil, err
	}
	return key, nil
}

// EncryptFile seals src into dst. The caller removes dst on error.
func EncryptFile(src, dst string, passphrase []byte) error {
	if len(passphrase) == 0 {
		return ErrNoBackupKey
	}

	// Pass 1: learn the plaintext length so the header can carry an exact chunk count.
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	size := fi.Size()
	chunks := uint32(0)
	if size > 0 {
		chunks = uint32((size + chunkSize - 1) / chunkSize)
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()

	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return err
	}
	aead, err := newGCM(key)
	if err != nil {
		return err
	}

	if _, err := out.Write([]byte(backupMagic)); err != nil {
		return err
	}
	if _, err := out.Write(salt); err != nil {
		return err
	}

	// Header is authenticated as AAD for every chunk, so the count cannot be altered.
	var header [9]byte
	header[0] = headerVersion
	binary.BigEndian.PutUint32(header[1:5], chunks)
	binary.BigEndian.PutUint32(header[5:9], chunkSize)
	if _, err := out.Write(header[:]); err != nil {
		return err
	}

	digest := sha256.New()
	buf := make([]byte, chunkSize)
	// Sequence layout: data chunks 0..chunks-1, then the digest at index `chunks`.
	for seq := uint32(0); ; seq++ {
		n, readErr := io.ReadFull(in, buf)
		if n == 0 {
			if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
				break
			}
			if readErr != nil {
				return readErr
			}
			break
		}
		digest.Write(buf[:n])
		if err := writeChunk(out, aead, header[:], seq, buf[:n]); err != nil {
			return err
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}

	// The digest is the final chunk and is authenticated the same way.
	if err := writeChunk(out, aead, header[:], chunks, digest.Sum(nil)); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}

// writeChunk seals and writes one length-prefixed chunk.
func writeChunk(out *os.File, aead cipher.AEAD, header []byte, seq uint32, plain []byte) error {
	nonce := nonceFor(seq)
	aad := append(append([]byte{}, header...), nonce...)
	sealed := aead.Seal(nil, nonce, plain, aad)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(sealed)))
	if _, err := out.Write(length[:]); err != nil {
		return err
	}
	_, err := out.Write(sealed)
	return err
}

// DecryptFile opens a sealed backup into dst and verifies the plaintext digest.
func DecryptFile(src, dst string, passphrase []byte) error {
	if len(passphrase) == 0 {
		return ErrNoBackupKey
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()

	magic := make([]byte, len(backupMagic))
	if _, err := io.ReadFull(in, magic); err != nil || string(magic) != backupMagic {
		return ErrCorruptBackup
	}
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(in, salt); err != nil {
		return ErrCorruptBackup
	}
	header := make([]byte, 9)
	if _, err := io.ReadFull(in, header); err != nil {
		return ErrCorruptBackup
	}
	if header[0] != headerVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrCorruptBackup, header[0])
	}
	chunks := binary.BigEndian.Uint32(header[1:5])

	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return err
	}
	aead, err := newGCM(key)
	if err != nil {
		return err
	}

	digest := sha256.New()
	readChunk := func(seq uint32) ([]byte, error) {
		var length [4]byte
		if _, err := io.ReadFull(in, length[:]); err != nil {
			return nil, ErrCorruptBackup
		}
		size := binary.BigEndian.Uint32(length[:])
		if size == 0 || size > uint32(chunkSize)+64 {
			return nil, ErrCorruptBackup
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(in, chunk); err != nil {
			return nil, ErrCorruptBackup
		}
		nonce := nonceFor(seq)
		aad := append(append([]byte{}, header...), nonce...)
		plain, err := aead.Open(nil, nonce, chunk, aad)
		if err != nil {
			return nil, ErrCorruptBackup
		}
		return plain, nil
	}

	for seq := uint32(0); seq < chunks; seq++ {
		plain, err := readChunk(seq)
		if err != nil {
			return err
		}
		digest.Write(plain)
		if _, err := out.Write(plain); err != nil {
			return err
		}
	}
	stored, err := readChunk(chunks)
	if err != nil {
		return err
	}
	if !equalBytes(stored, digest.Sum(nil)) {
		return ErrCorruptBackup
	}
	// Trailing bytes mean the file was appended to.
	var extra [1]byte
	if n, _ := in.Read(extra[:]); n != 0 {
		return ErrCorruptBackup
	}
	return out.Sync()
}

func nonceFor(seq uint32) []byte {
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint32(nonce[8:], seq)
	return nonce
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
