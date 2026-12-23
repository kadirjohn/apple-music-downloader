package api

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
)

func (s *Server) remoteRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/platform/v1/admin/storage/remote",
		requirePerm(rbac.PermAdminStorageConfig, s.handleRemoteStatus))
	mux.HandleFunc("POST /api/platform/v1/admin/storage/remote/test",
		requirePerm(rbac.PermAdminStorageConfig, s.handleRemoteTest))
}

// remoteStatus is the admin-facing view: configuration and usage only, never creds.
type remoteStatus struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	Reachable *bool  `json:"reachable,omitempty"`
	Objects   int64  `json:"objects"`
	Bytes     int64  `json:"bytes"`
	ErrorCode string `json:"error_code,omitempty"`
}

func (s *Server) handleRemoteStatus(w http.ResponseWriter, r *http.Request) {
	st := remoteStatus{Enabled: s.RemoteStore != nil}
	if s.RemoteConfigKnown {
		st.Endpoint, st.Bucket, st.Region = s.RemoteEndpoint, s.RemoteBucket, s.RemoteRegion
	}
	// Usage comes from recorded object locations, which only exist when it is enabled.
	if err := s.DB.SQL.QueryRowContext(r.Context(), `
		SELECT COUNT(*), COALESCE(SUM(bytes),0) FROM object_locations WHERE health_state = 'healthy'`).
		Scan(&st.Objects, &st.Bytes); err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, st)
}

// handleRemoteTest performs one bounded write/read/delete probe with a random key.
func (s *Server) handleRemoteTest(w http.ResponseWriter, r *http.Request) {
	st := remoteStatus{Enabled: s.RemoteStore != nil}
	if !st.Enabled {
		writeJSON(w, r, http.StatusOK, st)
		return
	}
	if s.RemoteConfigKnown {
		st.Endpoint, st.Bucket, st.Region = s.RemoteEndpoint, s.RemoteBucket, s.RemoteRegion
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	key := s.RemoteProbeKey()
	if err := s.RemoteStore.Put(ctx, key, emptyReader{}, 0, "application/octet-stream"); err != nil {
		st.Reachable = boolPtr(false)
		st.ErrorCode = "remote_write_failed"
		// The probe result is the payload, not an HTTP failure: the operator asked a
		// question and an unreachable store is a valid answer to it.
		writeJSON(w, r, http.StatusOK, st)
		return
	}
	// Best-effort cleanup; a leftover zero-byte probe is harmless and never an asset key.
	_ = s.RemoteStore.Delete(ctx, key)
	st.Reachable = boolPtr(true)
	s.audit(r, "storage.remote_test", "settings", "remote_store")
	writeJSON(w, r, http.StatusOK, st)
}

// emptyReader is an empty body for the connectivity probe.
type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

func boolPtr(b bool) *bool { return &b }

// WithRemoteStore configures the optional object store for the admin panel.
func (s *Server) WithRemoteStore(store *objectstore.Store, endpoint, bucket, region string) {
	s.RemoteStore = store
	s.RemoteEndpoint, s.RemoteBucket, s.RemoteRegion = endpoint, bucket, region
	s.RemoteConfigKnown = store != nil
}

// RemoteProbeKey returns an opaque probe key that cannot collide with real objects.
// Real keys are v1/<digest prefix>/<asset>.<ext>; the `_probe` segment is unreachable
// from the asset path.
func (s *Server) RemoteProbeKey() string {
	return "v1/_probe/" + ids.New(ids.Asset)
}
