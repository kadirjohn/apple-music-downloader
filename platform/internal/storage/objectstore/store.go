// Package objectstore implements the optional `web_remote` capability: media bytes in
// an operator-approved private object bucket outside the VPS.
//
// The platform never proxies arbitrary URLs. Every operation goes through one
// configured backend, object keys are deterministic and derived from opaque asset ids,
// and credentials are read from an operator-provided file rather than the database.
package objectstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// ErrNotConfigured marks a store with no backend.
var ErrNotConfigured = errors.New("objectstore: not configured")

// ErrNotFound marks a missing object.
var ErrNotFound = errors.New("objectstore: object not found")

// Config describes one approved backend.
type Config struct {
	// Endpoint is the S3-compatible base URL (never user-supplied at request time).
	Endpoint string
	Bucket   string
	Region   string
	// AccessKey/SecretKey come from a mounted credential file.
	AccessKey string
	SecretKey string
	// Prefix keeps platform objects namespaced inside a shared bucket.
	Prefix string
	// HTTPClient may be replaced in tests.
	HTTPClient *http.Client
	// Now may be replaced in tests.
	Now func() time.Time
}

// Store writes and reads objects with SigV4-signed requests.
type Store struct {
	cfg  Config
	http *http.Client
}

// New validates the configuration and returns a store.
func New(cfg Config) (*Store, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, ErrNotConfigured
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("objectstore: invalid endpoint")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, ErrNotConfigured
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Minute}
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Store{cfg: cfg, http: hc}, nil
}

// LoadCredentials reads `access_key:secret_key` from an operator-mounted file.
func LoadCredentials(path string) (string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ak, sk, ok := strings.Cut(line, ":")
		if !ok {
			ak, sk, ok = strings.Cut(line, "=")
		}
		if ok {
			return strings.TrimSpace(ak), strings.TrimSpace(sk), nil
		}
	}
	return "", "", errors.New("objectstore: credential file has no access_key:secret_key line")
}

// ObjectKey derives the deterministic key for an asset. It is opaque, path-free and
// stable, so a re-publish overwrites the same object rather than leaking duplicates.
func (s *Store) ObjectKey(assetID, sha256hex, container string) string {
	ext := ".bin"
	switch container {
	case "wav":
		ext = ".wav"
	case "flac":
		ext = ".flac"
	case "m4a", "mp4":
		ext = ".m4a"
	case "mp3":
		ext = ".mp3"
	case "ogg":
		ext = ".ogg"
	}
	// Split by digest prefix to avoid many objects in one key space.
	shard := "00"
	if len(sha256hex) >= 2 {
		shard = sha256hex[:2]
	}
	parts := []string{}
	if s.cfg.Prefix != "" {
		parts = append(parts, strings.Trim(s.cfg.Prefix, "/"))
	}
	parts = append(parts, "v1", shard, assetID+ext)
	return strings.Join(parts, "/")
}

// Put uploads r and returns the object key and its recorded size.
func (s *Store) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "..") {
		return ErrNotConfigured
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req, err := s.newRequest(ctx, http.MethodPut, key, r, size, contentType)
	if err != nil {
		return err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("objectstore: put status %d", resp.StatusCode)
	}
	return nil
}

// Stat HEADs an object to confirm it exists with the expected size.
func (s *Store) Stat(ctx context.Context, key string) (int64, error) {
	req, err := s.newRequest(ctx, http.MethodHead, key, nil, 0, "")
	if err != nil {
		return 0, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return 0, fmt.Errorf("objectstore: head status %d", resp.StatusCode)
	}
	return resp.ContentLength, nil
}

// Open streams an object (used by the delivery gateway for authorized transfers).
func (s *Store) Open(ctx context.Context, key string, byteRange string) (io.ReadCloser, int64, error) {
	req, err := s.newRequest(ctx, http.MethodGet, key, nil, 0, "")
	if err != nil {
		return nil, 0, err
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, 0, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("objectstore: get status %d", resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

// Delete removes an object. A missing object is success.
func (s *Store) Delete(ctx context.Context, key string) error {
	req, err := s.newRequest(ctx, http.MethodDelete, key, nil, 0, "")
	if err != nil {
		return err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("objectstore: delete status %d", resp.StatusCode)
	}
	return nil
}

// newRequest builds a SigV4-signed request for one object.
func (s *Store) newRequest(ctx context.Context, method, key string, body io.Reader, size int64, contentType string) (*http.Request, error) {
	// Path-style addressing works for both real S3 and most compatible stores.
	endpoint := strings.TrimRight(s.cfg.Endpoint, "/")
	objectURL := endpoint + "/" + s.cfg.Bucket + "/" + escapeKey(key)
	req, err := http.NewRequestWithContext(ctx, method, objectURL, body)
	if err != nil {
		return nil, err
	}
	if size > 0 {
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	now := s.cfg.Now()
	payloadHash := unsignedPayload
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	s.sign(req, now, payloadHash)
	return req, nil
}

// unsignedPayload is what S3 accepts for streaming uploads over TLS.
const unsignedPayload = "UNSIGNED-PAYLOAD"

// sign applies AWS Signature Version 4.
func (s *Store) sign(req *http.Request, now time.Time, payloadHash string) {
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	credScope := dateStamp + "/" + s.cfg.Region + "/s3/aws4_request"

	// Canonical query string.
	query := req.URL.Query()
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qpairs []string
	for _, k := range keys {
		for _, v := range query[k] {
			qpairs = append(qpairs, escapeQuery(k)+"="+escapeQuery(v))
		}
	}
	canonicalQuery := strings.Join(qpairs, "&")

	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headers["content-type"] = ct
	}
	if cl := req.Header.Get("Content-Length"); cl != "" {
		headers["content-length"] = cl
	}
	hkeys := make([]string, 0, len(headers))
	for k := range headers {
		hkeys = append(hkeys, k)
	}
	sort.Strings(hkeys)
	var chd strings.Builder
	for _, k := range hkeys {
		chd.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signedHeaders := strings.Join(hkeys, ";")

	canonicalRequest := strings.Join([]string{
		req.Method,
		escapePath(req.URL.EscapedPath()),
		canonicalQuery,
		chd.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credScope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKey, credScope, signedHeaders, signature))
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func escapeKey(key string) string {
	segs := strings.Split(key, "/")
	for i := range segs {
		segs[i] = url.PathEscape(segs[i])
	}
	return strings.Join(segs, "/")
}

// escapePath normalizes the escaped path S3 expects (no double-encoding).
func escapePath(p string) string {
	if p == "" {
		return "/"
	}
	return path.Clean(p)
}

// escapeQuery percent-encodes per AWS rules (space as %20, not +).
func escapeQuery(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
