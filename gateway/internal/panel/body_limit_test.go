package panel

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	gatewayserver "workbuddy2api/internal/server"
)

func bodyLimitHarness(t *testing.T, env bool) (*harness, Credentials) {
	t.Helper()
	h := newHarness(t)
	doc := h.writeCredentials()
	if err := os.WriteFile(h.server.opts.ConfigPath, []byte(`{"schedule":{"checkin_enabled":true},"server":{"max_body_mb":8,"outbound_image_budget_mb":7},"fixture":"preserve"}`), 0600); err != nil {
		t.Fatal(err)
	}
	h.server.gateway.Management.Handler = gatewayserver.NewHandler(gatewayserver.Config{MaxBodyBytes: 8 << 20, MaxBodyFromEnv: env}).InternalHandler()
	return h, doc
}

func TestBodyLimitPanelPersistsAndApplies(t *testing.T) {
	h, doc := bodyLimitHarness(t, false)
	before, _ := os.Stat(h.server.opts.ConfigPath)
	w := h.postJSON(doc, "/api/settings/body-limit", map[string]any{"max_body_mb": 32})
	result := decode(t, w)
	if w.Code != 200 || result["saved"] != true || result["applied"] != true || result["effective_mb"] != float64(32) {
		t.Fatalf("write failed: %s", w.Body.String())
	}
	raw, err := os.ReadFile(h.server.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err = json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	section := config["server"].(map[string]any)
	if section["max_body_mb"] != float64(32) || section["outbound_image_budget_mb"] != float64(7) || config["fixture"] != "preserve" || config["schedule"].(map[string]any)["checkin_enabled"] != true {
		t.Fatal("persistent config not preserved")
	}
	after, _ := os.Stat(h.server.opts.ConfigPath)
	if before.Mode() != after.Mode() {
		t.Fatal("configuration permissions changed")
	}
	if strings.Index(string(raw), `"schedule"`) > strings.Index(string(raw), `"server"`) {
		t.Fatal("configuration keys reordered")
	}
	// Recreate the running handler from the saved setting, as on restart.
	h.server.gateway.Management.Handler = gatewayserver.NewHandler(gatewayserver.Config{MaxBodyBytes: int64(section["max_body_mb"].(float64)) << 20}).InternalHandler()
	w = h.do("GET", "/api/settings/body-limit", "", map[string]string{"Cookie": CookieName + "=" + h.token(doc)})
	result = decode(t, w)
	if w.Code != 200 || result["configured_mb"] != float64(32) || result["effective_mb"] != float64(32) {
		t.Fatal("restart did not preserve limit")
	}
}

func TestBodyLimitPanelRejectsWithoutWriting(t *testing.T) {
	for _, env := range []bool{false, true} {
		h, doc := bodyLimitHarness(t, env)
		before, _ := os.ReadFile(h.server.opts.ConfigPath)
		if env {
			w := h.postJSON(doc, "/api/settings/body-limit", map[string]any{"max_body_mb": 32})
			if w.Code != 409 {
				t.Fatal("environment lock bypassed")
			}
		} else {
			for _, value := range []any{nil, 0, -1, 257, 8.5, "32", true} {
				w := h.postJSON(doc, "/api/settings/body-limit", map[string]any{"max_body_mb": value})
				if w.Code != 400 {
					t.Fatalf("invalid input status=%d", w.Code)
				}
			}
			if w := h.postJSON(doc, "/api/settings/body-limit", map[string]any{"max_body_mb": 32, "extra": 1}); w.Code != 400 {
				t.Fatal("unknown field accepted")
			}
		}
		after, _ := os.ReadFile(h.server.opts.ConfigPath)
		if string(before) != string(after) {
			t.Fatal("rejected write modified config")
		}
	}
}

func TestBodyLimitPanelAuthAndOrigin(t *testing.T) {
	h, doc := bodyLimitHarness(t, false)
	for _, method := range []string{"GET", "POST"} {
		w := h.do(method, "/api/settings/body-limit", `{"max_body_mb":32}`, map[string]string{"X-Admin-Request": "1"})
		if w.Code != 401 {
			t.Fatalf("unauthenticated access status=%d", w.Code)
		}
	}
	for _, headers := range []map[string]string{
		{"Cookie": CookieName + "=" + h.token(doc)},
		{"Cookie": CookieName + "=" + h.token(doc), "X-Admin-Request": "1", "Origin": "https://untrusted.example"},
	} {
		if w := h.do("POST", "/api/settings/body-limit", `{"max_body_mb":32}`, headers); w.Code != 403 {
			t.Fatalf("write guard status=%d", w.Code)
		}
	}
}

func TestBodyLimitPanelApplyFailureDoesNotClaimCurrentValue(t *testing.T) {
	h, doc := bodyLimitHarness(t, false)
	h.server.gateway.Management.Handler = nil
	h.transport.replies["GET /runtime/body-limit"] = stubReply{200, `{"ok":true,"effective_mb":8,"environment_mb":null}`}
	h.transport.replies["POST /runtime/body-limit"] = stubReply{503, `{"ok":false}`}
	w := h.postJSON(doc, "/api/settings/body-limit", map[string]any{"max_body_mb": 32})
	result := decode(t, w)
	if w.Code != 503 || result["saved"] != true || result["applied"] != false || result["effective_mb"] != nil || result["configured_mb"] != float64(32) {
		t.Fatal("unconfirmed update claimed success or stale effective value")
	}
	raw, _ := os.ReadFile(h.server.opts.ConfigPath)
	if !strings.Contains(string(raw), `"max_body_mb": 32`) {
		t.Fatal("saved state was not retained")
	}
}

func TestBodyLimitPanelSaveFailureDoesNotApply(t *testing.T) {
	h, doc := bodyLimitHarness(t, false)
	posts := 0
	h.server.gateway.Management.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
		}
		// Simulate a filesystem becoming unwritable after the config read.
		if err := os.Remove(h.server.opts.ConfigPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(h.server.opts.ConfigPath, 0700); err != nil {
			t.Fatal(err)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "effective_mb": 8, "environment_mb": nil})
	})
	w := h.postJSON(doc, "/api/settings/body-limit", map[string]any{"max_body_mb": 32})
	if w.Code != 500 || posts != 0 || decode(t, w)["error"] != "body_limit_save_failed" {
		t.Fatal("failed save was applied")
	}
}
