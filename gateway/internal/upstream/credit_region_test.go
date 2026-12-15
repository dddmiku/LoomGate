package upstream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"workbuddy2api/internal/auth"
)

// billingRegionStub 模拟「billing 读积分 + 属性域三端点」的组合桩。
//
// global 账号缺注册地时，billing 只回泛化 500（code=10000），报文里没有任何
// region 线索——这正是生产 5efc9074 的形态（2026-12-15 容器内实测）。
type billingRegionStub struct {
	mu sync.Mutex

	needsRegion  bool // 账号是否缺注册地（register 报 register region required）
	registered   bool // 是否已提交过账号属性
	billingFails bool // billing 在补登记前是否返回 500
	billingAlwaysFails bool // billing 无论如何都返回 500（模拟真实上游故障）

	billingHits      int
	registerHits     int
	areaHits         int
	loginAccountHits int
}

func (s *billingRegionStub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "get-user-resource"):
			s.billingHits++
			if s.billingAlwaysFails || (s.billingFails && !s.registered) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":10000,"msg":"API request failed with status code: 500","requestId":"fixture"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"Response":{"Data":{"TotalCount":1,"Accounts":[` +
				`{"PackageName":"p","CycleCapacitySize":500,"CycleCapacityRemain":120,"CycleCapacityUsed":380}]}}}}`))
		case r.URL.Path == registerPath:
			s.registerHits++
			if s.needsRegion && !s.registered {
				_, _ = w.Write([]byte(`{"code":500,"msg":"register failed:register region required"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":200,"msg":"register success"}`))
		case r.URL.Path == userAreaInfoPath:
			s.areaHits++
			_, _ = w.Write([]byte(`{"code":0,"msg":"OK","data":"{\"code\":0,\"msg\":\"ok\",\"data\":{\"IOS2\":\"SG\",\"IOS3\":\"SGP\",\"enName\":\"Singapore\",\"name\":\"新加坡\",\"code\":\"65\"}}"}`))
		case r.URL.Path == loginAccountPath:
			s.loginAccountHits++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, _ = w.Write([]byte(`{"code":0,"msg":"OK"}`))
			s.registered = true
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"msg":"not found"}`))
		}
	})
}

func newBillingRegionStub(t *testing.T, st *billingRegionStub) (*Client, *auth.Auth) {
	t.Helper()
	server := httptest.NewServer(st.handler())
	t.Cleanup(server.Close)
	auth.SetGlobalEnabled(true)
	c := &Client{
		HTTP:              server.Client(),
		ChatHTTP:          server.Client(),
		GlobalEnabled:     true,
		ChatBaseCN:        server.URL,
		BillingBaseCN:     server.URL,
		ChatBaseGlobal:    server.URL,
		BillingBaseGlobal: server.URL,
	}
	return c, &auth.Auth{UID: "u1", AccessToken: "tok", Domain: "www.workbuddy.ai"}
}

// TestResourceUsageRepairsMissingRegion 缺注册地导致 billing 500 时，补全注册地
// 并重试一次，面板不再显示「读取失败」。
func TestResourceUsageRepairsMissingRegion(t *testing.T) {
	st := &billingRegionStub{needsRegion: true, billingFails: true}
	c, a := newBillingRegionStub(t, st)

	usage, err := c.ResourceUsage(a, 0)
	if err != nil {
		t.Fatalf("ResourceUsage: %v", err)
	}
	if usage.Remain != 120 || usage.Packages != 1 {
		t.Fatalf("usage=%+v want remain=120 packages=1", usage)
	}
	if st.loginAccountHits != 1 {
		t.Errorf("login-account hits=%d want 1（补交账号属性一次）", st.loginAccountHits)
	}
	if st.billingHits != 2 {
		t.Errorf("billing hits=%d want 2（失败 + 修复后重试一次）", st.billingHits)
	}
}

// TestUserResourceDetailedRepairsMissingRegion 同一修复要覆盖保活/任务引擎走的
// 明细读取路径（UserResourceDetailed / Context 也会遇到同一 500）。
func TestUserResourceDetailedRepairsMissingRegion(t *testing.T) {
	st := &billingRegionStub{needsRegion: true, billingFails: true}
	c, a := newBillingRegionStub(t, st)

	remain, buckets, err := c.UserResourceDetailed(a, 0)
	if err != nil {
		t.Fatalf("UserResourceDetailed: %v", err)
	}
	if remain != 120 || buckets.Total() != 120 {
		t.Fatalf("remain=%d buckets=%+v want 120", remain, buckets)
	}
}

// TestUserResourceDetailedContextRepairsMissingRegion 严格路径（任务引擎/保活）
// 同样要享受这次修复，否则面板显示积分但后台任务仍报 500。
func TestUserResourceDetailedContextRepairsMissingRegion(t *testing.T) {
	st := &billingRegionStub{needsRegion: true, billingFails: true}
	c, a := newBillingRegionStub(t, st)

	remain, _, err := c.UserResourceDetailedContext(context.Background(), a, 0)
	if err != nil {
		t.Fatalf("UserResourceDetailedContext: %v", err)
	}
	if remain != 120 {
		t.Fatalf("remain=%d want 120", remain)
	}
}

// TestCreditRegionRepairSkipsRealServerError 已登记账号遇到真实 5xx（非注册地
// 问题）：register 探测返回 success → 不写账号属性、不重试，原错误照常上抛。
func TestCreditRegionRepairSkipsRealServerError(t *testing.T) {
	// 已登记账号遇到真实 5xx：register 探测返回 success（无区域问题）。
	st := &billingRegionStub{billingAlwaysFails: true}
	c, a := newBillingRegionStub(t, st)

	if _, err := c.ResourceUsage(a, 0); err == nil {
		t.Fatal("真实 5xx 应继续报错，不能静默吞掉")
	} else if !strings.Contains(err.Error(), "http 500") {
		t.Fatalf("应保留原始 500 错误，got %v", err)
	}
	if st.loginAccountHits != 0 {
		t.Errorf("已登记账号不应补写账号属性，hits=%d", st.loginAccountHits)
	}
	if st.billingHits != 1 {
		t.Errorf("未修复成功不应重试积分读取，billing hits=%d", st.billingHits)
	}
}

// TestCreditRegionRepairSkipsNonGlobal 非 global 账号不走属性域探测。
func TestCreditRegionRepairSkipsNonGlobal(t *testing.T) {
	st := &billingRegionStub{needsRegion: true, billingFails: true}
	c, _ := newBillingRegionStub(t, st)
	cn := &auth.Auth{UID: "cn1", AccessToken: "tok", Domain: "www.codebuddy.cn"}

	if _, err := c.ResourceUsage(cn, 0); err == nil {
		t.Fatal("CN 账号应原样返回 billing 错误")
	}
	if st.registerHits != 0 || st.areaHits != 0 {
		t.Errorf("CN 账号不应打属性域端点: register=%d area=%d", st.registerHits, st.areaHits)
	}
}

// TestCreditRegionRepairRespectsContext 调用方已取消就不再补登记重试，避免任务
// 取消后仍额外打上游写接口。取消发生在第一次 billing 失败时（模拟调用方超时）。
func TestCreditRegionRepairRespectsContext(t *testing.T) {
	st := &billingRegionStub{needsRegion: true, billingFails: true}
	c, a := newBillingRegionStub(t, st)
	base := c.HTTP.Transport
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	c.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(r)
		once.Do(cancel) // 第一次 billing 失败返回前取消
		return resp, err
	})}

	if _, _, err := c.UserResourceDetailedContext(ctx, a, 0); err == nil {
		t.Fatal("已取消上下文应返回错误")
	}
	if st.loginAccountHits != 0 {
		t.Errorf("上下文已取消不应补写账号属性，hits=%d", st.loginAccountHits)
	}
}

// roundTripFunc 把函数适配成 http.RoundTripper。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
