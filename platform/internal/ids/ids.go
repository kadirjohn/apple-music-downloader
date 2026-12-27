// Package ids mints the platform's typed, cryptographically random identifiers.
//
// Every visible identifier carries a kind prefix (`trk_`, `ast_`, `req_`, `job_`…)
// so logs and admin screens can attribute a value without a lookup, and the random
// part is 128 bits from crypto/rand encoded as lowercase base32 (unpadded). Base32
// keeps identifiers URL- and SQLite-safe (no `-`, no `_`, so a prefix split on `_`
// is unambiguous) while staying short enough for logs.
package ids

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"strings"
)

// Kind is the entity family an identifier belongs to.
type Kind string

const (
	Track         Kind = "trk"
	Asset         Kind = "ast"
	Request       Kind = "req"
	Batch         Kind = "bat"
	Job           Kind = "job"
	Delivery      Kind = "dlv"
	Policy        Kind = "pol"
	RightsPolicy  Kind = "rts"
	SourceMapping Kind = "src"
	Profile       Kind = "prf"
	Provider      Kind = "prv"
	Tag           Kind = "tag"
	User          Kind = "usr"
	Role          Kind = "rol"
	Session       Kind = "ses"
	Invite        Kind = "inv"
	TelegramBot   Kind = "tgb"
	Target        Kind = "tgt"
	Route         Kind = "rte"
	Location      Kind = "loc"
	TGLocation    Kind = "tgl"
	Grant         Kind = "grt"
	Lease         Kind = "lse"
	RemoteOp      Kind = "rop"
	Event         Kind = "evt"
	Backup        Kind = "bak"
	Storage       Kind = "stg"
	LimitPolicy   Kind = "lpl"
	HTTPRequest   Kind = "htt"
	Staging       Kind = "stg"
	GuestSession  Kind = "gsx"
	GuestRequest  Kind = "gst"
	GuestGrant    Kind = "gdl"
	GuestJob      Kind = "gjb"
)

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// New returns a fresh identifier such as `req_JBSWY3DP...`.
func New(k Kind) string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand never fails on supported platforms; if it does the process
		// must not continue minting colliding identifiers.
		panic(fmt.Sprintf("ids: crypto/rand failed: %v", err))
	}
	return string(k) + "_" + strings.ToLower(encoding.EncodeToString(buf[:]))
}

// RandomToken returns n random bytes encoded as lowercase base32. Used for session
// tokens, invite secrets, download grants and CSRF nonces — values that are never
// stored in plaintext.
func RandomToken(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("ids: crypto/rand failed: %v", err))
	}
	return strings.ToLower(encoding.EncodeToString(buf))
}

// Valid reports whether s is well-formed for kind k. It accepts generated IDs only;
// ids recovered from user input must pass through this check before any lookup.
func Valid(k Kind, s string) bool {
	prefix := string(k) + "_"
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := s[len(prefix):]
	if len(rest) != 26 {
		return false
	}
	for _, c := range rest {
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}
