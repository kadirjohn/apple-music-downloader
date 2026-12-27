package guest

import (
	_ "embed"
	"sync"
)

//go:embed schema.sql
var schemaText string

var (
	schemaOnce sync.Once
	schemaSrc  string
)

// schemaSQL returns the embedded workspace DDL. The file is loaded once; it is a
// compile-time asset, so a failure to read it is an impossible state and does not
// need a runtime error path.
func schemaSQL() (string, error) {
	schemaOnce.Do(func() { schemaSrc = schemaText })
	return schemaSrc, nil
}
