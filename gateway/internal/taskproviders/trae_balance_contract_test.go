package taskproviders

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/pool"
	"workbuddy2api/internal/taskengine"
	"workbuddy2api/internal/upstream/trae"
)

var traeBalanceContractNow = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

// The observed schema is reproduced with synthetic values only. The upstream
// shape capture is deliberately not a fixture, because its pack list is capped.
func syntheticTraeBalanceSnapshot() map[string]any {
	featureQuota := map[string]any{
		"enable_solo_agent": true, "enable_solo_builder": true,
		"enable_solo_coder": true, "enable_solo_lite": true,
		"enable_solo_web": true, "no_bonus_quota": true,
		"solo_agent_parallel_limit": 2,
	}
	end := traeBalanceContractNow.Add(30 * 24 * time.Hour).Unix()
	subscription := map[string]any{
		"entitlement_base_info": map[string]any{
			"product_type": 0, "end_time": end,
			"product_extra": map[string]any{
				"subscription_extra": map[string]any{"period_type": 0, "quota": featureQuota},
			},
			"quota": featureQuota,
		},
		"expire_time": end, "usage": map[string]any{}, "status": 1,
	}
	credit := func(end int64) map[string]any {
		return map[string]any{
			"entitlement_base_info": map[string]any{
				"product_type": 2, "end_time": end,
				"product_extra": map[string]any{
					"package_extra": map[string]any{"quota": map[string]any{"credits_limit": 500}},
				},
				"quota": map[string]any{"credits_limit": 500},
			},
			"expire_time": end, "usage": map[string]any{"credits_amount": 100}, "status": 1,
		}
	}
	return map[string]any{
		"is_credits_billing": true, "is_dollar_usage_billing": false,
		"total_balance": 800, "total_quota": 1000,
		"usage_summary": map[string]any{"total_amount": 1000, "consumed_amount": 200, "consumption_ratio": 0.2},
		"user_entitlement_pack_list": []any{
			subscription,
			credit(traeBalanceContractNow.Add(time.Hour).Unix()),
			credit(traeBalanceContractNow.Add(72 * time.Hour).Unix()),
		},
	}
}

type traeBalanceReplayResult struct {
	run               taskengine.Run
	credits, expiring int64
	requests          int32
}

func replayTraeBalanceSnapshot(t *testing.T, snapshot any, statusCode int) traeBalanceReplayResult {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/trae/api/v2/pay/ide_user_ent_usage" {
			t.Error("balance called an unexpected endpoint or method")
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
		w.WriteHeader(statusCode)
		json.NewEncoder(w).Encode(snapshot)
	}))
	defer server.Close()
	p := pool.New("")
	defer p.Close()
	account, err := auth.Parse([]byte(`{"uid":"synthetic-trae-balance-contract","realm":"trae","domain":"api.trae.cn","accessToken":"synthetic-only"}`))
	if err != nil {
		t.Fatal("synthetic account failed to parse")
	}
	p.Add(account)
	p.SetCreditsDetailed(account.UID, 900, 200)
	adapter, err := NewAccounts(p, nil, "trae", 2*time.Hour, AccountsOptions{
		TraeClient: &trae.TaskClient{HTTP: server.Client(), Origin: server.URL},
		Now:        func() time.Time { return traeBalanceContractNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	e := traeEngine(t, adapter, filepath.Join(t.TempDir(), "engine.json"))
	defer e.Close()
	submitted, err := e.Submit(taskengine.Request{ProviderID: "trae", TaskKey: "balance", AccountIDs: []string{account.UID}})
	if err != nil {
		t.Fatal(err)
	}
	run := waitModuleRun(t, e, submitted.ID)
	status, ok := p.Status(account.UID)
	if !ok {
		t.Fatal("balance removed its account from the pool")
	}
	return traeBalanceReplayResult{run: run, credits: status.Credits, expiring: status.CreditsExpiring, requests: requests.Load()}
}

func TestTraeBalanceUnwrappedMixedEntitlementsRefreshPool(t *testing.T) {
	got := replayTraeBalanceSnapshot(t, syntheticTraeBalanceSnapshot(), http.StatusOK)
	t.Logf("status=%s error_code=%s pool_credits=%d pool_expiring=%d requests=%d", got.run.Status, got.run.ErrorCode, got.credits, got.expiring, got.requests)
	if got.run.Status != taskengine.StatusSucceeded || got.credits != 800 || got.expiring != 400 || got.requests != 1 {
		t.Fatal("valid unwrapped mixed entitlements did not refresh balance and expiry")
	}
}

func TestTraeBalanceUnknownEntitlementsPreservePool(t *testing.T) {
	for _, mode := range []string{
		"billing_missing", "billing_false", "billing_null", "billing_string", "dollar_missing", "dollar_true", "dollar_null",
		"code_null", "code_string", "code_failure", "summary_missing", "summary_null", "summary_string", "summary_negative",
		"packs_missing", "packs_null", "packs_empty_with_balance", "subscription_only_with_balance", "bad_pack_after_valid",
		"type_null", "type_string", "type_unknown", "credit_has_subscription",
		"subscription_type_missing", "subscription_type_unknown", "subscription_null", "subscription_quota_empty", "subscription_quota_unknown",
		"subscription_feature_wrong_type", "subscription_limit_fraction", "subscription_usage_missing", "subscription_usage_null", "subscription_has_credit_usage",
		"subscription_has_package", "subscription_nested_credits", "subscription_base_credits", "subscription_expiry_invalid",
		"credit_usage_null", "credit_quota_missing", "credit_expiry_missing", "http_rejected",
	} {
		t.Run(mode, func(t *testing.T) {
			body := syntheticTraeBalanceSnapshot()
			packs := body["user_entitlement_pack_list"].([]any)
			sub := packs[0].(map[string]any)
			subBase := sub["entitlement_base_info"].(map[string]any)
			subExtra := subBase["product_extra"].(map[string]any)
			subQuota := subExtra["subscription_extra"].(map[string]any)["quota"].(map[string]any)
			credit := packs[1].(map[string]any)
			creditBase := credit["entitlement_base_info"].(map[string]any)
			creditExtra := creditBase["product_extra"].(map[string]any)
			summary := body["usage_summary"].(map[string]any)
			status := http.StatusOK
			switch mode {
			case "billing_missing":
				delete(body, "is_credits_billing")
			case "billing_false":
				body["is_credits_billing"] = false
			case "billing_null":
				body["is_credits_billing"] = nil
			case "billing_string":
				body["is_credits_billing"] = "true"
			case "dollar_missing":
				delete(body, "is_dollar_usage_billing")
			case "dollar_true":
				body["is_dollar_usage_billing"] = true
			case "dollar_null":
				body["is_dollar_usage_billing"] = nil
			case "code_null":
				body["code"] = nil
			case "code_string":
				body["code"] = "0"
			case "code_failure":
				body["code"] = 12345
			case "summary_missing":
				delete(body, "usage_summary")
			case "summary_null":
				body["usage_summary"] = nil
			case "summary_string":
				summary["total_amount"] = "1000"
			case "summary_negative":
				summary["consumed_amount"] = -1
			case "packs_missing":
				delete(body, "user_entitlement_pack_list")
			case "packs_null":
				body["user_entitlement_pack_list"] = nil
			case "packs_empty_with_balance":
				body["user_entitlement_pack_list"] = []any{}
			case "subscription_only_with_balance":
				body["user_entitlement_pack_list"] = packs[:1]
			case "bad_pack_after_valid":
				body["user_entitlement_pack_list"] = append(packs, nil)
			case "type_null":
				creditBase["product_type"] = nil
			case "type_string":
				creditBase["product_type"] = "2"
			case "type_unknown":
				creditBase["product_type"] = 3
			case "credit_has_subscription":
				creditExtra["subscription_extra"] = subExtra["subscription_extra"]
			case "subscription_type_missing":
				delete(subBase, "product_type")
			case "subscription_type_unknown":
				subBase["product_type"] = 3
			case "subscription_null":
				subExtra["subscription_extra"] = nil
			case "subscription_quota_empty":
				subExtra["subscription_extra"].(map[string]any)["quota"] = map[string]any{}
			case "subscription_quota_unknown":
				subQuota["unknown_amount"] = 100
			case "subscription_feature_wrong_type":
				subQuota["enable_solo_agent"] = 1
			case "subscription_limit_fraction":
				subQuota["solo_agent_parallel_limit"] = 1.5
			case "subscription_usage_missing":
				delete(sub, "usage")
			case "subscription_usage_null":
				sub["usage"] = nil
			case "subscription_has_credit_usage":
				sub["usage"] = map[string]any{"credits_amount": 1}
			case "subscription_has_package":
				subExtra["package_extra"] = creditExtra["package_extra"]
			case "subscription_nested_credits":
				subQuota["credits_limit"] = 100
			case "subscription_base_credits":
				subBase["quota"] = map[string]any{"credits_limit": 100}
			case "subscription_expiry_invalid":
				subBase["end_time"] = nil
			case "credit_usage_null":
				credit["usage"] = nil
			case "credit_quota_missing":
				delete(creditExtra["package_extra"].(map[string]any), "quota")
			case "credit_expiry_missing":
				delete(creditBase, "end_time")
				delete(credit, "expire_time")
			case "http_rejected":
				status = http.StatusServiceUnavailable
			}
			got := replayTraeBalanceSnapshot(t, body, status)
			inspectFailed := false
			for _, step := range got.run.Steps {
				if step.Stage == taskengine.StageInspect && step.Status == taskengine.StatusFailed && step.ErrorCode == "upstream_failed" {
					inspectFailed = true
				}
			}
			if got.run.Status != taskengine.StatusFailed || !inspectFailed || got.credits != 900 || got.expiring != 200 || got.requests != 1 {
				t.Fatalf("unknown snapshot did not fail atomically: status=%s inspect_failed=%v credits=%d expiring=%d requests=%d", got.run.Status, inspectFailed, got.credits, got.expiring, got.requests)
			}
		})
	}
}

func TestTraeBalanceRejectsUnknownBillingModeWithSuccessCode(t *testing.T) {
	for _, mode := range []string{"non_credit", "dollar", "dollar_null", "dollar_string", "dollar_missing"} {
		t.Run(mode, func(t *testing.T) {
			body := syntheticTraeBalanceSnapshot()
			body["code"] = 0
			switch mode {
			case "non_credit":
				body["is_credits_billing"] = false
			case "dollar":
				body["is_dollar_usage_billing"] = true
			case "dollar_null":
				body["is_dollar_usage_billing"] = nil
			case "dollar_string":
				body["is_dollar_usage_billing"] = "false"
			case "dollar_missing":
				delete(body, "is_dollar_usage_billing")
			}
			got := replayTraeBalanceSnapshot(t, body, http.StatusOK)
			if got.run.Status != taskengine.StatusFailed || got.credits != 900 || got.expiring != 200 {
				t.Fatal("unknown billing mode replaced the known credit balance")
			}
		})
	}
}

func TestTraeBalanceContractExpiryAndEmptySnapshots(t *testing.T) {
	for _, mode := range []string{
		"legacy_code_envelope", "zero_empty_list", "zero_subscription_only", "empty_credit_usage",
		"no_expiry", "fallback_expiry", "already_expired", "expiry_at_now", "expiry_at_window", "expiry_outside_window",
	} {
		t.Run(mode, func(t *testing.T) {
			body := syntheticTraeBalanceSnapshot()
			packs := body["user_entitlement_pack_list"].([]any)
			credit := packs[1].(map[string]any)
			base := credit["entitlement_base_info"].(map[string]any)
			wantRemaining, wantExpiring := int64(800), int64(400)
			switch mode {
			case "legacy_code_envelope":
				body["code"] = 0
				delete(body, "is_credits_billing")
				delete(body, "is_dollar_usage_billing")
				body["user_entitlement_pack_list"] = packs[1:]
				for _, raw := range packs[1:] {
					delete(raw.(map[string]any)["entitlement_base_info"].(map[string]any), "product_type")
				}
			case "zero_empty_list", "zero_subscription_only":
				body["usage_summary"] = map[string]any{"total_amount": 0, "consumed_amount": 0}
				body["total_balance"], body["total_quota"] = 0, 0
				body["user_entitlement_pack_list"] = []any{}
				if mode == "zero_subscription_only" {
					body["user_entitlement_pack_list"] = packs[:1]
				}
				wantRemaining, wantExpiring = 0, 0
			case "empty_credit_usage":
				credit["usage"] = map[string]any{}
				wantExpiring = 500
			case "no_expiry":
				base["end_time"] = 0
				delete(credit, "expire_time")
				wantExpiring = 0
			case "fallback_expiry":
				base["end_time"] = 0
			case "already_expired":
				base["end_time"] = traeBalanceContractNow.Add(-time.Second).Unix()
				wantExpiring = 0
			case "expiry_at_now":
				base["end_time"] = traeBalanceContractNow.Unix()
				wantExpiring = 0
			case "expiry_at_window":
				base["end_time"] = traeBalanceContractNow.Add(2 * time.Hour).Unix()
			case "expiry_outside_window":
				base["end_time"] = traeBalanceContractNow.Add(2*time.Hour + time.Second).Unix()
				wantExpiring = 0
			}
			got := replayTraeBalanceSnapshot(t, body, http.StatusOK)
			if got.run.Status != taskengine.StatusSucceeded || got.credits != wantRemaining || got.expiring != wantExpiring || got.requests != 1 {
				t.Fatalf("valid contract produced wrong balance/expiry: status=%s credits=%d expiring=%d requests=%d", got.run.Status, got.credits, got.expiring, got.requests)
			}
		})
	}
}
