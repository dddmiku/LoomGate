package autoclaw

import (
	"net/http"
	"testing"
)

func TestAccessCredentialUsesOneBearerPrefix(t *testing.T) {
	for _, tc := range []struct{ name, token, want string }{
		{"raw", "fixture.access.signature", "Bearer fixture.access.signature"},
		{"official_response", "Bearer fixture.access.signature", "Bearer fixture.access.signature"},
		{"case_and_space", "  bearer\tfixture.access.signature  ", "Bearer fixture.access.signature"},
		{"legacy_duplicate", "Bearer Bearer fixture.access.signature", "Bearer fixture.access.signature"},
		{"empty", "  ", ""},
		{"prefix_only", "Bearer ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := http.NewRequest(http.MethodPost, "https://fixture.invalid/userapi/v1/user-info", nil)
			setHeaders(r, tc.token, "")
			for _, name := range []string{"Authorization", "X-Authorization"} {
				if got := r.Header.Get(name); got != tc.want {
					t.Fatalf("%s got %q want %q", name, got, tc.want)
				}
			}
			setActivityHeaders(r, tc.token)
			if got := r.Header.Get("Authorization"); got != tc.want {
				t.Fatalf("activity Authorization got %q want %q", got, tc.want)
			}
			if r.Header.Get("X-Authorization") != "" {
				t.Fatal("activity request retained model-only auth header")
			}
			setWebHeaders(r, tc.token)
			if got := r.Header.Get("Authorization"); got != tc.want {
				t.Fatalf("web Authorization got %q want %q", got, tc.want)
			}
		})
	}
}
