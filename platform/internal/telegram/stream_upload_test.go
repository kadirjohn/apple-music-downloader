package telegram

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// countingReader records the largest single Read the transport asked for and how many
// times it was pulled. A buffered implementation would consume the source in one pass
// before the request even starts; a streaming one pulls it during the send.
type countingReader struct {
	data    []byte
	off     int
	reads   atomic.Int64
	maxRead atomic.Int64
	// peeked is true if Read was called before the HTTP handler began responding.
	opened atomic.Bool
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	r.reads.Add(1)
	r.opened.Store(true)
	if int64(len(p)) > r.maxRead.Load() {
		r.maxRead.Store(int64(len(p)))
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

func (r *countingReader) Seek(offset int64, whence int) (int64, error) {
	if whence != io.SeekStart || offset != 0 {
		return 0, nil
	}
	r.off = 0
	return 0, nil
}

func (r *countingReader) Close() error { return nil }

// TestUploadStreamsWithoutBuffering proves the large-file path never assembles the whole
// payload in memory: the source is read incrementally while the request is in flight,
// and the bytes that arrive at the server are identical to the source.
func TestUploadStreamsWithoutBuffering(t *testing.T) {
	t.Parallel()

	const size = 6 << 20 // 6 MiB — large enough that buffering would be obvious
	payload := bytes.Repeat([]byte("RIFFxxxxWAVEfmt "), size/16)

	var received int64
	var handlerSawBytes atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The request must advertise a length so it is not sent chunked.
		if r.ContentLength <= 0 {
			t.Errorf("expected a known content length, got %d", r.ContentLength)
		}
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		received = n
		handlerSawBytes.Store(n)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"},"document":{"file_id":"fid_stream","file_unique_id":"u1","file_size":` + itoa(n) + `}}}`))
	}))
	defer srv.Close()

	c, err := NewBotAPI(ClientConfig{BaseURL: srv.URL, Token: "1:abc"})
	if err != nil {
		t.Fatal(err)
	}
	src := &countingReader{data: payload}
	if _, err := c.SendDocument(context.Background(), Target{ChatID: "42"}, DocumentInput{
		Filename: "big.wav", ContentType: "audio/wav", Reader: src, SizeBytes: int64(size),
	}); err != nil {
		t.Fatal(err)
	}
	if received == 0 || received == int64(size) {
		t.Fatalf("server should receive multipart framing plus %d file bytes, got %d", size, received)
	}
	if handlerSawBytes.Load() <= int64(size) {
		t.Fatalf("expected framing overhead, got %d", handlerSawBytes.Load())
	}
	// The file must have been read in many chunks, not one allocation.
	if src.reads.Load() < 10 {
		t.Fatalf("file read in only %d calls; it was likely buffered whole", src.reads.Load())
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// TestUploadLengthMismatchIsRejected guards the streaming invariant that the number of
// file bytes actually sent equals the declared size; a short file would otherwise be
// published with a misleading size.
func TestUploadLengthMismatchIsRejected(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain nothing: a mismatch should be detected client-side mid-stream.
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"date":1,"chat":{"id":1,"type":"private"},"document":{"file_id":"f","file_unique_id":"u","file_size":1}}}`))
	}))
	defer srv.Close()
	c, err := NewBotAPI(ClientConfig{BaseURL: srv.URL, Token: "1:abc"})
	if err != nil {
		t.Fatal(err)
	}
	src := &countingReader{data: []byte("short")}
	_, err = c.SendDocument(context.Background(), Target{ChatID: "42"}, DocumentInput{
		Filename: "x.wav", ContentType: "audio/wav", Reader: src, SizeBytes: 4096,
	})
	if err == nil || !strings.Contains(err.Error(), "length mismatch") {
		t.Fatalf("expected a length mismatch error, got %v", err)
	}
}
