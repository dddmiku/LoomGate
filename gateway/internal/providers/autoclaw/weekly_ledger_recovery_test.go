package autoclaw

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"workbuddy2api/internal/accountvault"
)

func TestWeeklyLedgerRefreshLostResponseIsNotReplayedAfterVaultReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault")
	v, err := accountvault.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { v.Close() }()
	profile, err := json.Marshal(stored{AccessToken: "fixture-model-access", RefreshToken: "fixture-canonical-refresh", DeviceID: "acg-fixture-existing-device"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := v.Put(accountvault.Account{ID: "autoclaw-ledger-fixture", Provider: "autoclaw", Enabled: true}, profile, 0)
	if err != nil {
		t.Fatal(err)
	}
	reads, exchanges := 0, 0
	client := &http.Client{Transport: refreshTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case weeklyLedgerPath:
			reads++
			return creditResponse(r, http.StatusOK, `{"code":410000}`)
		case refreshPt:
			exchanges++
			_, saved := readRefreshState(t, v, a.ID)
			if saved["refresh_pending"] != true {
				t.Error("ledger recovery submitted without durable intent")
			}
			return nil, errors.New("fixture refresh response lost")
		default:
			t.Error("ledger recovery entered an unexpected operation")
			return nil, errors.New("fixture unexpected request")
		}
	})}
	p := &Provider{Vault: v, Client: client}
	if _, err = p.WeeklyCredits(t.Context(), a.ID, "2026-11-30"); err == nil {
		t.Fatal("lost exchange response reported successful ledger recovery")
	}
	if err = v.Close(); err != nil {
		t.Fatal(err)
	}
	v, err = accountvault.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p = &Provider{Vault: v, Client: client}
	if _, err = p.WeeklyCredits(t.Context(), a.ID, "2026-11-30"); err == nil {
		t.Fatal("pending exchange was cleared by restart")
	}
	_, saved := readRefreshState(t, v, a.ID)
	if reads != 1 || exchanges != 1 || saved["refresh_pending"] != true {
		t.Fatalf("ambiguous exchange replayed or lost its intent: reads=%d exchanges=%d", reads, exchanges)
	}
}

func TestWeeklyLedgerRecoveryUsesBoundedOfficialRefreshProtocol(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		ledgerCode, refreshCode, retryCode int
		wantReads, wantRefresh, wantAgent  int
		wantError                          bool
	}{
		{"normal", 410000, 0, 0, 2, 1, 0, false},
		{"explicit_fallback", 410000, 400002, 0, 2, 1, 1, false},
		{"refresh_auth_rejection", 410000, 410000, 0, 1, 1, 0, true},
		{"refresh_other_rejection", 410000, 500000, 0, 1, 1, 0, true},
		{"second_ledger_rejection", 410000, 0, 410000, 2, 1, 0, true},
		{"non_auth_ledger_rejection", 500000, 0, 0, 1, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, refreshes, agents := 0, 0, 0
			renewed := "Bearer " + weeklyToken()
			p, id := weeklyProvider(t, true, func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("X-Channel") != "official" || r.Header.Get("X-Authorization") != "" {
					t.Error("ledger recovery used model authentication headers")
				}
				switch r.URL.Path {
				case weeklyLedgerPath:
					reads++
					code := tc.ledgerCode
					if reads > 1 {
						code = tc.retryCode
						if r.Header.Get("Authorization") != renewed || r.URL.Query().Get("cursor") != "" {
							t.Error("ledger retry did not start from the replacement credential")
						}
					}
					body, _ := json.Marshal(map[string]any{"code": code, "data": map[string]any{"entries": []any{}}})
					return creditResponse(r, http.StatusOK, string(body))
				case refreshPt, agentRefreshPath:
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" {
						t.Error("unexpected credential exchange request")
					}
					var payload map[string]string
					if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["refresh_token"] != "fixture-rotation-token" || payload["device_id"] != "acg-fixture-existing-device" || payload["source_id"] != "autoclaw" {
						t.Error("exchange did not use the canonical stored credential")
					}
					if r.URL.Path == refreshPt {
						refreshes++
						if tc.refreshCode != 0 {
							body, _ := json.Marshal(map[string]int{"code": tc.refreshCode})
							return creditResponse(r, http.StatusOK, string(body))
						}
					} else {
						agents++
					}
					body, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]string{"access_token": renewed, "refresh_token": "fixture-next-refresh"}})
					return creditResponse(r, http.StatusOK, string(body))
				default:
					t.Error("ledger recovery entered an activation operation")
					return nil, errors.New("fixture unexpected request")
				}
			})
			r, err := p.WeeklyCredits(t.Context(), id, ActivityWeek(time.Now()))
			if (err != nil) != tc.wantError || r.Found || reads != tc.wantReads || refreshes != tc.wantRefresh || agents != tc.wantAgent {
				t.Fatalf("unexpected recovery result: error=%v found=%v reads=%d refresh=%d agent=%d", err != nil, r.Found, reads, refreshes, agents)
			}
		})
	}
}
