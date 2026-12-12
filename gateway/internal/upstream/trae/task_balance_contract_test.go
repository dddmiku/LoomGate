package trae

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// These fixtures reproduce only the observed entitlement schema. All values are
// synthetic; no account identifiers or captured upstream data are used.
func syntheticBalanceCreditPack(end int64) map[string]any {
	return map[string]any{
		"entitlement_base_info": map[string]any{
			"product_type": 2,
			"end_time":     end,
			"product_extra": map[string]any{
				"package_extra": map[string]any{
					"quota": map[string]any{"credits_limit": 500},
				},
			},
		},
		"expire_time": end,
		"usage":       map[string]any{"credits_amount": 100},
	}
}

func syntheticBalanceResponse() map[string]any {
	return map[string]any{
		"is_credits_billing":      true,
		"is_dollar_usage_billing": false,
		"usage_summary": map[string]any{
			"total_amount": 1000, "consumed_amount": 200,
		},
		"user_entitlement_pack_list": []any{
			syntheticBalanceCreditPack(time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC).Unix()),
		},
	}
}

func TestTaskCreditsAcceptsUnwrappedEntitlementResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != entUsagePath {
			t.Error("balance used an unexpected endpoint or method")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["require_usage"] != true || body["req_source"] != float64(1) {
			t.Error("balance request did not follow the entitlement contract")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(syntheticBalanceResponse())
	}))
	defer server.Close()

	got, err := (&TaskClient{HTTP: server.Client(), Origin: server.URL}).Credits(context.Background(), syntheticTaskAuth())
	if err != nil {
		t.Fatalf("valid unwrapped entitlement failed: %v", err)
	}
	if got.Total != 1000 || got.Consumed != 200 || got.Remaining != 800 || len(got.Packs) != 1 || got.Packs[0].Remaining != 400 {
		t.Fatal("valid entitlement did not retain its balance and pack remaining")
	}
}

func TestTaskBalanceEnvelopeDoesNotConfirmCheckin(t *testing.T) {
	for _, code := range []string{"missing", "null", "string"} {
		t.Run(code, func(t *testing.T) {
			body := syntheticBalanceResponse()
			body["enable"], body["checked_in"] = true, false
			switch code {
			case "null":
				body["code"] = nil
			case "string":
				body["code"] = "0"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(body)
			}))
			defer server.Close()
			client := &TaskClient{HTTP: server.Client(), Origin: server.URL}
			if _, err := client.Status(context.Background(), syntheticTaskAuth()); err == nil {
				t.Fatal("billing envelope confirmed checkin status without a business code")
			}
			if _, err := client.Claim(context.Background(), syntheticTaskAuth()); err == nil {
				t.Fatal("billing envelope confirmed checkin claim without a business code")
			}
		})
	}
}
