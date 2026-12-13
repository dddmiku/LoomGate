package hotupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the production client, redirects and streamed body. The 60s
// metadata budget is scaled to 200ms; the asset takes about 600ms while every
// chunk arrives well inside the idle watchdog's budget.
func TestAssetDownloadOutlivesMetadataTimeout(t *testing.T) {
	content := []byte(strings.Repeat("synthetic-payload", 24))
	hash := sha256.Sum256(content)
	digest := hex.EncodeToString(hash[:])
	var authenticated, redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/fixture/release/releases/assets/1" {
			if r.Header.Get("Authorization") != "Bearer synthetic-credential" {
				t.Error("repository asset request lost authentication")
			}
			authenticated.Add(1)
			http.Redirect(w, r, "/asset", http.StatusFound)
			return
		}
		if r.URL.Path == "/asset" && (r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "") {
			t.Error("redirected request retained credentials")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.WriteHeader(http.StatusOK)
		chunk := len(content) / 24
		for offset := 0; offset < len(content); offset += chunk {
			if _, err := w.Write(content[offset : offset+chunk]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}))
	defer server.Close()
	client := NewClient("fixture/release", "synthetic-credential")
	if client.HTTP.Timeout != 60*time.Second {
		t.Fatalf("metadata timeout changed: %v", client.HTTP.Timeout)
	}
	client.APIBase = server.URL
	client.HTTP.Timeout = 200 * time.Millisecond
	client.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error {
		redirected.Add(1)
		return nil
	}
	oldIdle := assetIdleTimeout
	assetIdleTimeout = 2 * time.Second
	defer func() { assetIdleTimeout = oldIdle }()
	target := filepath.Join(t.TempDir(), "asset")
	var written int64
	started := time.Now()
	got, err := client.fetchAsset(t.Context(), server.URL+"/repos/fixture/release/releases/assets/1", target,
		int64(len(content)), digest, func(n, _ int64) { written = n })
	t.Logf("elapsed=%v written=%d/%d", time.Since(started), written, len(content))
	if err != nil || got != digest || written != int64(len(content)) {
		t.Errorf("live asset must cross the metadata timeout: written=%d err=%v", written, err)
	}
	if authenticated.Load() != 1 || redirected.Load() != 1 {
		t.Error("download skipped its repository/redirect contract")
	}
	if client.HTTP.Timeout != 200*time.Millisecond {
		t.Fatal("asset request mutated the shared metadata client")
	}
	request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/metadata", nil)
	response, err := client.do(request)
	if err == nil {
		_, err = io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	if err == nil {
		t.Error("metadata body unexpectedly escaped its client timeout")
	}
}

func TestAssetDownloadStillHonorsCallerCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "408")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	client := NewClient("fixture/release", "")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	dir := t.TempDir()
	_, err := client.fetchAsset(ctx, server.URL, filepath.Join(dir, "asset"), 408, "", nil)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("caller cancellation was lost: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("canceled download committed bytes or retained a part: %v", err)
	}
}
