package api_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The OpenAPI contract must describe exactly the routes the router serves. A stale
// contract is worse than none: integrators build against it and fail at runtime.
func TestOpenAPIMatchesRouter(t *testing.T) {
	t.Parallel()
	// Routes, as registered.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	routeRE := regexp.MustCompile(`HandleFunc\("(GET|POST|PUT|PATCH|DELETE|HEAD) ([^"]+)"`)
	served := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range routeRE.FindAllStringSubmatch(string(data), -1) {
			path := strings.TrimPrefix(m[2], "/api/platform/v1")
			if path == m[2] {
				continue // not under the platform namespace
			}
			served[strings.ToLower(m[1])+" "+path] = true
		}
	}
	if len(served) < 20 {
		t.Fatalf("route scan found only %d routes; the pattern is stale", len(served))
	}

	// Routes, as documented. The document is a flat list of quoted paths with methods.
	doc, err := os.ReadFile(filepath.Join("..", "..", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	pathRE := regexp.MustCompile(`(?m)^  "(/[^"]+)":$`)
	methodRE := regexp.MustCompile(`(?m)^    (get|post|put|patch|delete|head):$`)
	documented := map[string]bool{}
	lines := strings.Split(string(doc), "\n")
	var current string
	for _, line := range lines {
		if m := pathRE.FindStringSubmatch(line); m != nil {
			current = m[1]
			continue
		}
		if m := methodRE.FindStringSubmatch(line); m != nil && current != "" {
			documented[m[1]+" "+current] = true
		}
	}
	if len(documented) == 0 {
		t.Fatal("no documented routes parsed")
	}

	// These are served at the process root, not under the platform API prefix, so they
	// belong to operations docs rather than this contract.
	for _, infra := range []string{"get /healthz", "get /readyz", "get /metrics"} {
		delete(documented, infra)
		delete(served, infra)
	}

	var missing, extra []string
	for r := range served {
		if !documented[r] {
			missing = append(missing, r)
		}
	}
	for r := range documented {
		if !served[r] {
			extra = append(extra, r)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Fatalf("%d routes are implemented but undocumented:\n%s", len(missing), strings.Join(missing, "\n"))
	}
	if len(extra) > 0 {
		t.Fatalf("%d routes are documented but not implemented:\n%s", len(extra), strings.Join(extra, "\n"))
	}
}
