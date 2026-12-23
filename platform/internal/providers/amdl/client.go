// Package amdl is a deliberately narrow, read-only client for the operator's private
// AMDL engine.
//
// It exists so the admin panel can display engine health alongside the platform's own
// metrics. It is NOT a proxy: callers cannot pass arbitrary paths, methods or bodies.
// Only the fixed diagnostic routes below are reachable, and every response is reduced
// to an allow-listed, redacted shape before it leaves the process.
package amdl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Client talks to the private AMDL HTTP API.
type Client struct {
	base string
	http *http.Client
}

// New builds a client for the configured internal base URL.
func New(baseURL string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("amdl: invalid base URL")
	}
	return &Client{base: u.Scheme + "://" + u.Host, http: &http.Client{Timeout: 10 * time.Second}}, nil
}

// Status is the redacted diagnostic summary shown to operators.
type Status struct {
	Reachable    bool   `json:"reachable"`
	BuildVersion string `json:"build_version,omitempty"`
	UptimeSec    int64  `json:"uptime_seconds,omitempty"`
	QueueDepth   int64  `json:"queue_depth,omitempty"`
	WorkerPool   int64  `json:"worker_pool,omitempty"`
	// AuthRequired: the private engine reports at least one account needing sign-in.
	AuthRequired bool   `json:"auth_required,omitempty"`
	Error        string `json:"error,omitempty"`
}

// Status performs the fixed health + system reads.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var st Status
	var health struct {
		Status string `json:"status"`
	}
	if err := c.get(ctx, "/api/v1/health", &health); err != nil {
		return st, err
	}
	st.Reachable = health.Status != "" && health.Status != "error"
	var sys struct {
		Version string `json:"version"`
		Build   string `json:"build"`
		Uptime  int64  `json:"uptime_seconds"`
		Queue   struct {
			Depth int64 `json:"depth"`
		} `json:"queue"`
		Workers struct {
			Pool int64 `json:"pool"`
		} `json:"workers"`
	}
	if err := c.get(ctx, "/api/v1/system", &sys); err == nil {
		if sys.Version != "" {
			st.BuildVersion = sys.Version
		} else {
			st.BuildVersion = sys.Build
		}
		st.UptimeSec = sys.Uptime
		st.QueueDepth = sys.Queue.Depth
		st.WorkerPool = sys.Workers.Pool
	}
	return st, nil
}

// get performs an allow-listed GET and decodes a bounded JSON body.
func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("amdl: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

// AllowedPaths documents the only routes this client may call.
var AllowedPaths = []string{
	"/api/v1/health",
	"/api/v1/system",
	"/api/v1/accounts",
	"/api/v1/stats",
	"/api/v1/logs",
	"/api/v1/downloads",
	"/api/v1/downloads/events",
}
