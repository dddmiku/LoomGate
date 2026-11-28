package autoclaw

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"workbuddy2api/internal/accountvault"
)

func weeklyToken() string {
	b, _ := json.Marshal(map[string]int64{"exp": time.Now().Add(time.Hour).Unix()})
	return "fixture." + base64.RawURLEncoding.EncodeToString(b) + ".fixture"
}
func weeklyProvider(t *testing.T, identity bool, call func(*http.Request) (*http.Response, error)) (*Provider, string) {
	t.Helper()
	v := mustProviderVault(t)
	s := stored{AccessToken: "fixture-model-access", RefreshToken: "fixture-rotation-token", DeviceID: "acg-fixture-existing-device", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	if identity {
		s.Identity = &activityIdentity{AccessToken: weeklyToken(), ExpiresAt: time.Now().Add(time.Hour).Unix()}
	}
	b, _ := json.Marshal(s)
	a, err := v.Put(accountvault.Account{ID: "autoclaw-weekly-fixture", Provider: "autoclaw", Enabled: true}, b, 0)
	if err != nil {
		t.Fatal(err)
	}
	return &Provider{Vault: v, Client: &http.Client{Transport: refreshTransport(call)}}, a.ID
}
func TestWeeklyReceiptRequiresCurrentActiveEventAndCompleteLedger(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		found, fail bool
	}{
		{"current", `{"code":0,"data":{"entries":[{"amount":10000,"occurred_at":"2026-11-29T00:25:33+08:00","wallet_expires_at":1795967999,"metadata":{"event_type":"autoclaw_user_active","grant_date":"2026-11-23"}}]}}`, true, false},
		{"daily_not_weekly", `{"code":0,"data":{"entries":[{"amount":300,"metadata":{"event_type":"checkin","grant_date":"2026-11-23"}}]}}`, false, false},
		{"previous_week", `{"code":0,"data":{"entries":[{"amount":10000,"metadata":{"event_type":"autoclaw_user_active","grant_date":"2026-11-16"}}]}}`, false, false},
		{"missing_entries", `{"code":0,"data":{}}`, false, true},
		{"missing_code", `{"data":{"entries":[]}}`, false, true},
		{"looping_cursor", `{"code":0,"data":{"entries":[],"next_page_token":"fixture-loop"}}`, false, true},
		{"bad_amount", `{"code":0,"data":{"entries":[{"amount":-1,"metadata":{"event_type":"autoclaw_user_active","grant_date":"2026-11-23"}}]}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p, id := weeklyProvider(t, false, func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.Path != weeklyLedgerPath || r.URL.Query().Get("flow_direction") != "income" {
					t.Error("unexpected request")
				}
				return creditResponse(r, 200, tc.body)
			})
			r, err := p.WeeklyCredits(t.Context(), id, "2026-11-23")
			if (err != nil) != tc.fail || r.Found != tc.found || calls > 2 {
				t.Fatalf("receipt found=%v error=%v calls=%d", r.Found, err, calls)
			}
		})
	}
}
func TestWeeklyIdentityUsesCanonicalRefreshIntentAndPreservesModel(t *testing.T) {
	var p *Provider
	var id string
	calls := []string{}
	refreshedToken := weeklyToken()
	p, id = weeklyProvider(t, false, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == weeklyLedgerPath {
			return creditResponse(r, 200, `{"code":0,"data":{"entries":[]}}`)
		}
		calls = append(calls, r.URL.Path)
		_, s, err := p.Vault.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		defer wipe(s)
		var state stored
		json.Unmarshal(s, &state)
		if r.URL.Path == refreshPt {
			if !state.RefreshPending || state.RefreshToken != "fixture-rotation-token" || r.Header.Get("X-Channel") != "official" {
				t.Error("missing durable intent or identity channel")
			}
			body, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]string{"access_token": "Bearer " + refreshedToken, "refresh_token": "fixture-next-token"}})
			return creditResponse(r, 200, string(body))
		}
		if r.URL.Path != loginInitializePath || state.RefreshPending || state.RefreshToken != "fixture-next-token" || state.Identity == nil || state.AccessToken != "fixture-model-access" {
			t.Error("state not persisted before activation")
		}
		if r.Header.Get("X-Authorization") != "" || r.Header.Get("X-Channel") != "official" || r.Header.Get("Authorization") != "Bearer "+refreshedToken {
			t.Error("wrong activity credential")
		}
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		if len(b) != 2 || b["device_id"] != state.DeviceID || b["source_id"] != "autoclaw" {
			t.Error("wrong activation body")
		}
		return creditResponse(r, 200, `{"code":0}`)
	})
	if err := p.ActivateWeekly(t.Context(), id, ActivityWeek(time.Now())); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls=%d", len(calls))
	}
}
func TestWeeklyRefreshUnknownIsDurableAndNotReplayed(t *testing.T) {
	calls := 0
	p, id := weeklyProvider(t, false, func(r *http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("private_fixture_payload")
	})
	for i := 0; i < 2; i++ {
		err := p.ActivateWeekly(t.Context(), id, ActivityWeek(time.Now()))
		if err == nil || strings.Contains(err.Error(), "private_fixture") {
			t.Fatal("unsafe or missing error")
		}
	}
	if calls != 1 {
		t.Fatalf("single-use refresh replayed: %d", calls)
	}
}
func TestWeeklyRefreshFallbackOnlyExplicit400002(t *testing.T) {
	for _, code := range []int{400002, 410000, 500000} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			calls := []string{}
			p, id := weeklyProvider(t, false, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == weeklyLedgerPath {
					return creditResponse(r, 200, `{"code":0,"data":{"entries":[]}}`)
				}
				calls = append(calls, r.URL.Path)
				if r.URL.Path == agentRefreshPath {
					b, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]string{"access_token": weeklyToken(), "refresh_token": "fixture-rotated"}})
					return creditResponse(r, 200, string(b))
				}
				if r.URL.Path == loginInitializePath {
					return creditResponse(r, 200, `{"code":0}`)
				}
				b, _ := json.Marshal(map[string]int{"code": code})
				return creditResponse(r, 200, string(b))
			})
			err := p.ActivateWeekly(t.Context(), id, ActivityWeek(time.Now()))
			if code == 400002 {
				if err != nil || len(calls) != 3 {
					t.Fatalf("fallback failed: %v %v", calls, err)
				}
			} else if err == nil || len(calls) != 1 {
				t.Fatalf("unexpected retry %v", calls)
			}
		})
	}
}

func TestWeeklyExplicitIdentityRejectionRecoversWithLatestTokenOnly(t *testing.T) {
	var p *Provider
	var id string
	initCalls, agentCalls := 0, 0
	p, id = weeklyProvider(t, true, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case weeklyLedgerPath:
			return creditResponse(r, 200, `{"code":0,"data":{"entries":[]}}`)
		case loginInitializePath:
			initCalls++
			if initCalls == 1 {
				return creditResponse(r, 200, `{"code":410000}`)
			}
			return creditResponse(r, 200, `{"code":0}`)
		case agentRefreshPath:
			agentCalls++
			_, raw, err := p.Vault.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			defer wipe(raw)
			var s stored
			json.Unmarshal(raw, &s)
			if !s.RefreshPending {
				t.Fatal("identity fallback lacked durable intent")
			}
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if body["refresh_token"] != s.RefreshToken {
				t.Fatal("fallback used stale token")
			}
			b, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]string{"access_token": weeklyToken(), "refresh_token": "fixture-agent-renewed"}})
			return creditResponse(r, 200, string(b))
		default:
			t.Fatal("unexpected request")
			return nil, errors.New("fixture")
		}
	})
	if err := p.ActivateWeekly(t.Context(), id, ActivityWeek(time.Now())); err != nil {
		t.Fatal(err)
	}
	if initCalls != 2 || agentCalls != 1 {
		t.Fatal("identity recovery request budget exceeded")
	}
}
func TestWeeklyExistingIdentityDoesNotRotateAndRejectsStalePeriod(t *testing.T) {
	calls := 0
	p, id := weeklyProvider(t, true, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == weeklyLedgerPath {
			return creditResponse(r, 200, `{"code":0,"data":{"entries":[]}}`)
		}
		calls++
		if r.URL.Path != loginInitializePath {
			t.Error("rotated existing identity")
		}
		return creditResponse(r, 200, `{"code":0}`)
	})
	if err := p.ActivateWeekly(t.Context(), id, "2000-01-03"); err == nil || calls != 0 {
		t.Fatal("stale period submitted")
	}
	if err := p.ActivateWeekly(t.Context(), id, ActivityWeek(time.Now())); err != nil || calls != 1 {
		t.Fatal("identity activation failed")
	}
}
func TestActivityWeekShanghaiBoundary(t *testing.T) {
	for _, tc := range []struct{ stamp, want string }{{"2026-11-29T15:59:59Z", "2026-11-23"}, {"2026-11-29T16:00:00Z", "2026-11-30"}, {"2027-01-01T00:00:00Z", "2026-12-28"}} {
		v, _ := time.Parse(time.RFC3339, tc.stamp)
		if ActivityWeek(v) != tc.want {
			t.Fatal(tc.stamp)
		}
	}
}
