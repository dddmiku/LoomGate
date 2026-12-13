package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func fixtureGzip(t *testing.T, body []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func TestFixtureUpstreamJSONCompressionAndLimits(t *testing.T) {
	small := []byte(`{"messages":[{"role":"user","content":"fixture"}]}`)
	exact := append([]byte(`{}`), bytes.Repeat([]byte(" "), upstreamBodyLimit-2)...)
	over := append(append([]byte(nil), exact...), ' ')
	validGzip := fixtureGzip(t, small)
	badCRC := append([]byte(nil), validGzip...)
	badCRC[len(badCRC)-8] ^= 1
	wireOver := append(append([]byte(nil), validGzip...), bytes.Repeat([]byte(" "), upstreamBodyLimit+1-len(validGzip))...)
	for _, tc := range []struct {
		name, encoding string
		body, want     []byte
		errorContains  string
	}{
		{"plain", "", small, small, ""},
		{"identity", "identity", small, small, ""},
		{"gzip", "gzip", validGzip, small, ""},
		{"gzip-case", " GZip ", validGzip, small, ""},
		{"plain-exact-limit", "", exact, exact, ""},
		{"gzip-exact-decoded-limit", "gzip", fixtureGzip(t, exact), exact, ""},
		{"plain-wire-over", "", over, nil, "wire body exceeds"},
		{"gzip-wire-over", "gzip", wireOver, nil, "wire body exceeds"},
		{"gzip-decoded-over", "gzip", fixtureGzip(t, over), nil, "decoded body exceeds"},
		{"gzip-invalid-header", "gzip", small, nil, "invalid upstream gzip"},
		{"gzip-short-trailer", "gzip", validGzip[:len(validGzip)-1], nil, "invalid upstream gzip"},
		{"gzip-bad-crc", "gzip", badCRC, nil, "invalid upstream gzip"},
		{"gzip-trailing-garbage", "gzip", append(append([]byte(nil), validGzip...), []byte("trailing garbage")...), nil, "invalid upstream gzip"},
		{"gzip-not-json", "gzip", fixtureGzip(t, []byte("invalid")), nil, "invalid upstream JSON"},
		{"plain-trailing-json", "", []byte(`{} {}`), nil, "invalid upstream JSON"},
		{"unsupported", "br", small, nil, "unsupported upstream content encoding"},
		{"stacked", "gzip, gzip", validGzip, nil, "unsupported upstream content encoding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", upstreamOrigin, bytes.NewReader(tc.body))
			r.Header.Set("Content-Encoding", tc.encoding)
			body, err := readUpstreamJSON(r)
			if tc.errorContains != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errorContains) || body != nil {
					t.Fatalf("want %q with no body, got %v (%d bytes)", tc.errorContains, err, len(body))
				}
				return
			}
			if err != nil || !bytes.Equal(body, tc.want) {
				t.Fatalf("decoded body changed: %v (%d bytes)", err, len(body))
			}
		})
	}
}

type fixtureReadFailure struct{}

func (fixtureReadFailure) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (fixtureReadFailure) Close() error             { return nil }

func TestFixtureUpstreamReadFailure(t *testing.T) {
	r := httptest.NewRequest("POST", upstreamOrigin, nil)
	r.Body = fixtureReadFailure{}
	if body, err := readUpstreamJSON(r); err == nil || body != nil {
		t.Fatal("upstream body read error was accepted")
	}
}
