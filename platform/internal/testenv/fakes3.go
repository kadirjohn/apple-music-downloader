package testenv

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
)

// FakeS3 is a minimal path-style S3 that honours Range requests, which is what the
// remote delivery path needs: a real object store answers a ranged GET with 206 and
// exactly the requested bytes, so the fake must too or the test proves nothing.
type FakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	ranged  int
	whole   int
}

// NewFakeS3 starts a fake store and returns it with its server URL.
func NewFakeS3() (*FakeS3, *httptest.Server) {
	f := &FakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	return f, srv
}

// Put stores an object directly, for tests that seed ahead of time.
func (f *FakeS3) Put(key string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = append([]byte(nil), data...)
}

// Get returns a copy of a stored object.
func (f *FakeS3) Get(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	return append([]byte(nil), b...), ok
}

// RangedReports counts the requests answered with 206, so a test can prove the range
// was honoured at the store rather than by reading everything and discarding bytes.
func (f *FakeS3) RangedReports() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ranged
}

func (f *FakeS3) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Path is /<bucket>/<key...>
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
	if len(parts) < 2 {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	key := parts[1]

	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.objects[key] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodHead, http.MethodGet:
		data, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"`+strconv.Itoa(len(data))+`"`)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			return
		}
		if spec := r.Header.Get("Range"); spec != "" {
			start, end, ok := parseFakeRange(spec, int64(len(data)))
			if !ok {
				w.Header().Set("Content-Range", "bytes */"+strconv.Itoa(len(data)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			f.ranged++
			chunk := data[start : end+1]
			w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+
				strconv.FormatInt(end, 10)+"/"+strconv.Itoa(len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(chunk)
			return
		}
		f.whole++
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// parseFakeRange understands `bytes=a-b`, `bytes=a-` and `bytes=-n`.
func parseFakeRange(spec string, size int64) (start, end int64, ok bool) {
	spec = strings.TrimPrefix(strings.TrimSpace(spec), "bytes=")
	lo, hi, found := strings.Cut(spec, "-")
	if !found || strings.Contains(hi, ",") {
		return 0, 0, false
	}
	if lo == "" {
		n, err := strconv.ParseInt(hi, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, true
	}
	start, err := strconv.ParseInt(lo, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	if hi == "" {
		return start, size - 1, true
	}
	end, err = strconv.ParseInt(hi, 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}
	if end >= size {
		end = size - 1
	}
	return start, end, true
}
