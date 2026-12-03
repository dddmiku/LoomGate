package server

import (
	"bytes"
	"compress/zlib"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"workbuddy2api/internal/inference"
)

func setTestBodyLimit(t *testing.T, h *Handler, raw string, want int) {
	t.Helper()
	w := httptest.NewRecorder()
	h.InternalHandler().ServeHTTP(w, httptest.NewRequest("POST", "/runtime/body-limit", strings.NewReader(raw)))
	if w.Code != want {
		t.Fatalf("limit update: status=%d want=%d body=%s", w.Code, want, w.Body.String())
	}
}

func TestBodyLimitHotUpdateAcrossProtocols(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1beta/models/fixture:dynamic:generateContent"} {
		for _, encoding := range []string{"", "gzip", "zstd", "deflate"} {
			t.Run(path+"/"+encoding, func(t *testing.T) {
				p := &fixtureProvider{complete: true}
				h := NewHandler(Config{Pool: testPoolWith(), APIKey: "synthetic-key", MaxBodyBytes: 8 << 20, Inference: map[string]inference.Provider{"fixture": p}})
				content := strings.Repeat("x", 9<<20)
				body := `{"model":"fixture:dynamic","max_tokens":128,"messages":[{"role":"user","content":"` + content + `"}]}`
				if path == "/v1/responses" {
					body = `{"model":"fixture:dynamic","input":"` + content + `"}`
				}
				if strings.HasPrefix(path, "/v1beta/") {
					body = `{"contents":[{"role":"user","parts":[{"text":"` + content + `"}]}]}`
				}
				wire := []byte(body)
				if encoding == "gzip" || encoding == "zstd" {
					wire = encodedRequest(t, encoding, wire)
				}
				if encoding == "deflate" {
					var b bytes.Buffer
					z := zlib.NewWriter(&b)
					_, _ = z.Write(wire)
					_ = z.Close()
					wire = b.Bytes()
				}
				send := func(want int) {
					r := httptest.NewRequest("POST", path, bytes.NewReader(wire))
					r.Header.Set("Authorization", "Bearer synthetic-key")
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("Content-Encoding", encoding)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, r)
					if w.Code != want {
						t.Fatalf("request status=%d want=%d body=%.500s", w.Code, want, w.Body.String())
					}
				}
				send(413)
				if p.calls.Load() != 0 {
					t.Fatal("oversized input reached provider")
				}
				setTestBodyLimit(t, h, `{"max_body_mb":32}`, 200)
				send(200)
				if p.calls.Load() != 1 {
					t.Fatal("accepted input did not reach provider")
				}
				setTestBodyLimit(t, h, `{"max_body_mb":8}`, 200)
				send(413)
				if p.calls.Load() != 1 {
					t.Fatal("lowered limit did not reject input")
				}
			})
		}
	}
}

func TestBodyLimitManagementGuards(t *testing.T) {
	h := NewHandler(Config{Pool: testPoolWith(), APIKey: "synthetic-key", MaxBodyBytes: 8 << 20})
	for _, method := range []string{"GET", "POST"} {
		r := httptest.NewRequest(method, "/runtime/body-limit", strings.NewReader(`{"max_body_mb":32}`))
		r.Header.Set("Authorization", "Bearer synthetic-key")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatal("public key reached management endpoint")
		}
	}
	for _, raw := range []string{`{}`, `null`, `{"max_body_mb":null}`, `{"max_body_mb":8.5}`, `{"max_body_mb":0}`, `{"max_body_mb":257}`, `{"max_body_mb":"32"}`, `{"max_body_mb":32,"extra":1}`, `{"max_body_mb":32} {}`} {
		setTestBodyLimit(t, h, raw, 400)
	}
	if h.maxBodyBytes.Load() != 8<<20 {
		t.Fatal("invalid write changed limit")
	}
	setTestBodyLimit(t, h, `{"max_body_mb":32}`+strings.Repeat(" ", 4096), 400)
	if h.maxBodyBytes.Load() != 8<<20 {
		t.Fatal("oversized management input changed limit")
	}
	h = NewHandler(Config{Pool: testPoolWith(), MaxBodyBytes: 8 << 20, MaxBodyFromEnv: true})
	setTestBodyLimit(t, h, `{"max_body_mb":32}`, 409)
	w := httptest.NewRecorder()
	h.InternalHandler().ServeHTTP(w, httptest.NewRequest("GET", "/runtime/body-limit", nil))
	if !strings.Contains(w.Body.String(), `"environment_mb":8`) || h.maxBodyBytes.Load() != 8<<20 {
		t.Fatal("environment override lost")
	}
}

type gatedBodyLimitReader struct {
	io.Reader
	entered chan struct{}
	resume  chan struct{}
	started bool
}

func (b *gatedBodyLimitReader) Read(p []byte) (int, error) {
	if !b.started {
		b.started = true
		close(b.entered)
		<-b.resume
	}
	return b.Reader.Read(p)
}

// Freeze at the actual input read, update through management, and verify that
// Responses-to-Chat translation retains the original request's limit.
func TestBodyLimitInFlightRequestKeepsSnapshot(t *testing.T) {
	p := &fixtureProvider{complete: true}
	h := NewHandler(Config{Pool: testPoolWith(), APIKey: "synthetic-key", MaxBodyBytes: 32 << 20, Inference: map[string]inference.Provider{"fixture": p}})
	body := `{"model":"fixture:dynamic","input":"` + strings.Repeat("x", 9<<20) + `"}`
	gate := &gatedBodyLimitReader{Reader: strings.NewReader(body), entered: make(chan struct{}), resume: make(chan struct{})}
	r := httptest.NewRequest("POST", "/v1/responses", gate)
	r.Header.Set("Authorization", "Bearer synthetic-key")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(w, r) }()
	<-gate.entered
	setTestBodyLimit(t, h, `{"max_body_mb":8}`, http.StatusOK)
	close(gate.resume)
	<-done
	if w.Code != 200 || p.calls.Load() != 1 {
		t.Fatalf("in-flight limit changed: status=%d", w.Code)
	}
}
