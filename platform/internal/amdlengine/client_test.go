package amdlengine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSubmitDecodesNoURLAcceptedDetails(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"code":"no_urls_accepted","details":{"accepted":0,"rejected":1,"results":[{"url":"https://music.apple.com/us/song/42","status":"invalid","error":{"code":"decryptor_unavailable","message":"login required"}}]}}}`))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	batch, err := client.Submit(context.Background(), "https://music.apple.com/us/song/42")
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if len(batch.Results) != 1 || batch.Results[0].Error == nil || batch.Results[0].Error.Code != "decryptor_unavailable" {
		t.Fatalf("unexpected batch: %+v", batch)
	}
}
