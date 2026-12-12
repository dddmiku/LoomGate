package upstream

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"workbuddy2api/internal/auth"
)

func TestTaskBuddyRequiresConsistentPositiveIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, data, wantError string
		wantID                int64
	}{
		{"observed_instance_id", `{"buddy":{"instance_id":17,"name":"Synthetic Buddy","personality":"fixture","rarity":"fixture","soul_desc":"fixture","base_static_url":"https://assets.example.invalid/static","base_animated_url":"https://assets.example.invalid/animated","full_animated_url":"https://assets.example.invalid/full","thumbnail_url":"https://assets.example.invalid/thumbnail","appearance":{"eye":null,"hat":null,"body_accessory":null,"effect":null}},"poll_interval_seconds":300}`, "", 17},
		{"instance_id_only", `{"buddy":{"instance_id":17}}`, "", 17},
		{"legacy_id", `{"buddy":{"id":17}}`, "", 17},
		{"matching_ids", `{"buddy":{"instance_id":17,"id":17}}`, "", 17},
		{"large_integer", `{"buddy":{"instance_id":9223372036854775807}}`, "", 9223372036854775807},
		{"explicit_no_buddy", `{"buddy":null}`, "", 0},
		{"missing_buddy", `{}`, "buddy_state_missing", 0},
		{"missing_identity", `{"buddy":{"name":"Synthetic Buddy"}}`, "buddy_state_invalid", 0},
		{"unknown_identity", `{"buddy":{"buddy_id":17}}`, "buddy_state_invalid", 0},
		{"empty_buddy", `{"buddy":{}}`, "buddy_state_invalid", 0},
		{"array_buddy", `{"buddy":[]}`, "buddy_state_invalid", 0},
		{"string_buddy", `{"buddy":"fixture"}`, "buddy_state_invalid", 0},
		{"null_instance_id", `{"buddy":{"instance_id":null}}`, "buddy_state_invalid", 0},
		{"zero_instance_id", `{"buddy":{"instance_id":0}}`, "buddy_state_invalid", 0},
		{"negative_instance_id", `{"buddy":{"instance_id":-1}}`, "buddy_state_invalid", 0},
		{"string_instance_id", `{"buddy":{"instance_id":"17"}}`, "buddy_state_invalid", 0},
		{"fractional_instance_id", `{"buddy":{"instance_id":17.5}}`, "buddy_state_invalid", 0},
		{"decimal_instance_id", `{"buddy":{"instance_id":17.0}}`, "buddy_state_invalid", 0},
		{"overflow_instance_id", `{"buddy":{"instance_id":9223372036854775808}}`, "buddy_state_invalid", 0},
		{"boolean_instance_id", `{"buddy":{"instance_id":true}}`, "buddy_state_invalid", 0},
		{"object_instance_id", `{"buddy":{"instance_id":{}}}`, "buddy_state_invalid", 0},
		{"array_instance_id", `{"buddy":{"instance_id":[]}}`, "buddy_state_invalid", 0},
		{"conflicting_ids", `{"buddy":{"instance_id":17,"id":18}}`, "buddy_state_invalid", 0},
		{"null_instance_with_valid_id", `{"buddy":{"instance_id":null,"id":17}}`, "buddy_state_invalid", 0},
		{"bad_instance_with_valid_id", `{"buddy":{"instance_id":"17","id":17}}`, "buddy_state_invalid", 0},
		{"null_id_with_valid_instance", `{"buddy":{"instance_id":17,"id":null}}`, "buddy_state_invalid", 0},
		{"zero_id_with_valid_instance", `{"buddy":{"instance_id":17,"id":0}}`, "buddy_state_invalid", 0},
		{"bad_id_with_valid_instance", `{"buddy":{"instance_id":17,"id":"17"}}`, "buddy_state_invalid", 0},
		{"bad_name", `{"buddy":{"instance_id":17,"name":17}}`, "buddy_state_invalid", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != buddyInfoPath {
					t.Errorf("unexpected Buddy read: %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"code":0,"data":`+tc.data+`}`)
			}))
			defer s.Close()
			c := &Client{HTTP: s.Client(), ChatBaseCN: s.URL}
			buddy, err := c.TaskBuddy(context.Background(), &auth.Auth{UID: "synthetic-cn", Domain: "copilot.tencent.com"})
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError || buddy != nil {
					t.Fatalf("unknown Buddy became a usable profile: buddy=%v error=%v", buddy != nil, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantID == 0 {
				if buddy != nil {
					t.Fatal("explicit null became an existing Buddy")
				}
			} else if buddy == nil || buddy.ID != tc.wantID {
				t.Fatal("valid Buddy identity was lost")
			}
		})
	}
}
