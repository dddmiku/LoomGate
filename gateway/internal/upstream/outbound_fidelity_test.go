// outbound_fidelity_test.go 出站头与官方客户端的逐字段比对。
//
// 目的：把「严格伪装」变成可回归的断言。基线来自**最新客户端源码**
// （2026-12-15，CN WorkBuddy 5.13.1 / global WorkBuddy AI 5.12.5 的
// `main/server.js` 中 `applyGatewayHeaders` + `applyTraceHeaders`）：
//
//	Accept / Content-Type / x-requested-with
//	X-Conversation-ID / X-Conversation-Request-ID / X-Conversation-Message-ID
//	X-Request-ID / acp-connection-id
//	X-Agent-Intent / X-Agent-Purpose / x-codebuddy-request
//	X-IDE-Type / X-IDE-Name / X-IDE-Version / X-Private-Data / X-Product
//	traceparent / b3 / X-B3-TraceId / X-B3-ParentSpanId / X-B3-SpanId / X-B3-Sampled / X-Trace-ID
//	Authorization / X-User-Id / X-Domain（认证拦截器追加）
//
// 该源码里**没有** x-stainless-* / X-Agent-Type / X-Agent-Runtime /
// X-Root-Request-ID / baggage —— 旧基线来自 5.9.x 抓包，已过期。
//
// 断言两条：
//  1. 官方发出的每个业务头，网关都必须发（缺失即指纹差异）；
//  2. 网关不得发出官方没有的头（多发即指纹差异）。
//
// 传输层自动头（Host/Content-Length/Connection/Accept-Encoding）由 HTTP 栈生成，
// 不参与比对；Content-Encoding 单独断言必须为 gzip。
package upstream

import (
	"net/http"
	"sort"
	"strings"
	"testing"

	"workbuddy2api/internal/auth"
)

// officialChatHeaders 官方 chat 请求携带的全部业务头（小写）。
// 两个 realm 完全相同——2026-10-29 V5.9.3 抓包 033/039 逐字段一致，
// 唯一按域变化的是取值（X-Domain / X-Private-Data / UA 平台段）。
var officialChatHeaders = []string{
	"accept",
	"acp-connection-id",
	"authorization",
	"b3",
	"content-type",
	"traceparent",
	"user-agent",
	"x-agent-intent",
	"x-agent-purpose",
	"x-b3-parentspanid",
	"x-b3-sampled",
	"x-b3-spanid",
	"x-b3-traceid",
	"x-codebuddy-request",
	"x-conversation-id",
	"x-conversation-message-id",
	"x-conversation-request-id",
	"x-device-token", // 无 token 时允许缺（见下方豁免）
	"x-domain",
	"x-ide-name",
	"x-ide-type",
	"x-ide-version",
	"x-private-data",
	"x-product",
	"x-request-id",
	"x-requested-with",
	"x-trace-id",
	"x-user-id",
}

// deviceTokenOptional 无 device token 时必须整头省略（发空值更可疑）。
var deviceTokenOptional = map[string]bool{"x-device-token": true}

func TestOutboundHeadersMatchOfficialBaseline(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth *auth.Auth
	}{
		{"cn", &auth.Auth{AccessToken: "at", UID: "11111111-2222-3333-4444-555555555555", Domain: "www.codebuddy.cn"}},
		{"global", &auth.Auth{AccessToken: "at", UID: "11111111-2222-3333-4444-555555555555", Domain: "www.workbuddy.ai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mustRequest(t)
			c := &Client{}
			c.ChatHeaders(req, tc.auth, "", ChatMeta{GatewayRequestID: "3f2b1c4d5e6f708192a3b4c5d6e7f809"})

			got := map[string]bool{}
			for k := range req.Header {
				got[strings.ToLower(k)] = true
			}

			// 1) 官方有、网关必须也有
			for _, want := range officialChatHeaders {
				if got[want] {
					continue
				}
				if deviceTokenOptional[want] {
					continue
				}
				t.Errorf("[%s] 缺少官方头 %q（网关未发，属指纹差异）", tc.name, want)
			}

			// 2) 网关不得多发官方没有的头
			allowed := map[string]bool{}
			for _, k := range officialChatHeaders {
				allowed[k] = true
			}
			extra := make([]string, 0, 4)
			for k := range got {
				if !allowed[k] {
					extra = append(extra, k)
				}
			}
			sort.Strings(extra)
			if len(extra) > 0 {
				t.Errorf("[%s] 多发官方没有的头：%v", tc.name, extra)
			}
		})
	}
}

// TestOutboundDomainMatchesChatHost X-Domain 必须等于 chat 上游域，不是登录域。
func TestOutboundDomainMatchesChatHost(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth *auth.Auth
		want string
	}{
		{"cn-login-domain", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.codebuddy.cn"}, "www.workbuddy.cn"},
		{"cn-empty-domain", &auth.Auth{UID: "u", AccessToken: "at"}, "www.workbuddy.cn"},
		{"cn-workbuddy-domain", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.workbuddy.cn"}, "www.workbuddy.cn"},
		{"global", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.workbuddy.ai"}, "www.workbuddy.ai"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mustRequest(t)
			c := &Client{}
			c.ChatHeaders(req, tc.auth, "", ChatMeta{})
			if got := req.Header.Get("X-Domain"); got != tc.want {
				t.Errorf("X-Domain = %q want %q", got, tc.want)
			}
		})
	}
}

// TestOutboundPrivateDataIsAlwaysTrue X-Private-Data 两 realm 恒为 true。
//
// 2026-12-15 最新客户端源码确证：CN 5.13.1 与 global 5.12.5 的 `applyGatewayHeaders`
// 共用同一份 `DU` 表，其中固定为 [`X-Private-Data`,`true`]。5.9.x 的
// 「CN=false / global=true」结论已过期。
func TestOutboundPrivateDataIsAlwaysTrue(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth *auth.Auth
	}{
		{"cn", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.codebuddy.cn"}},
		{"global", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.workbuddy.ai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mustRequest(t)
			c := &Client{}
			c.ChatHeaders(req, tc.auth, "", ChatMeta{})
			if got := req.Header.Get("X-Private-Data"); got != "true" {
				t.Errorf("X-Private-Data = %q want true（当前客户端两 realm 同值）", got)
			}
		})
	}
}

// TestOutboundOmitsStaleHeaders 当前客户端版本不发送的头必须缺席。
//
// 基线：2026-12-15 的 CN 5.13.1 / global 5.12.5 `applyGatewayHeaders` +
// `applyTraceHeaders`。下列头来自 5.9.x 抓包，在当前版本的客户端源码里
// 全仓 grep 命中 0——保留它们等于自报「非当前版本客户端」。
func TestOutboundOmitsStaleHeaders(t *testing.T) {
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.codebuddy.cn"}, "",
		ChatMeta{GatewayRequestID: "3f2b1c4d5e6f708192a3b4c5d6e7f809"})

	for _, hdr := range []string{
		"baggage",
		"X-Root-Request-ID",
		"X-Agent-Type",
		"X-Agent-Runtime",
		"x-stainless-arch",
		"x-stainless-lang",
		"x-stainless-os",
		"x-stainless-package-version",
		"x-stainless-retry-count",
		"x-stainless-runtime",
		"x-stainless-runtime-version",
	} {
		if got := req.Header.Get(hdr); got != "" {
			t.Errorf("%s = %q want empty（当前客户端版本不发送该头）", hdr, got)
		}
	}
}

// TestOutboundIDsAreUUIDv7 出站 ID 必须是 UUIDv7（前 48 位 = 毫秒时间戳）。
//
// 2026-12-15 起消息级两头（X-Conversation-Message-ID / X-Request-ID）与
// X-Conversation-ID、acp-connection-id 同为**带横线** UUID；其余 ID 头仍是 32 hex。
func TestOutboundIDsAreUUIDv7(t *testing.T) {
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, &auth.Auth{UID: "u", AccessToken: "at"}, "", ChatMeta{})

	check := func(hdr, v string, dashed bool) {
		if dashed {
			if !uuidRe.MatchString(v) {
				t.Errorf("%s = %q want UUID form", hdr, v)
				return
			}
			v = strings.ReplaceAll(v, "-", "")
		}
		if len(v) != 32 {
			t.Errorf("%s = %q want 32 hex", hdr, v)
			return
		}
		if v[12] != '7' {
			t.Errorf("%s = %q 版本位=%c want '7'（UUIDv7）", hdr, v, v[12])
		}
		if !strings.ContainsRune("89ab", rune(v[16])) {
			t.Errorf("%s = %q 变体位=%c want 8/9/a/b", hdr, v, v[16])
		}
	}

	for _, hdr := range []string{
		"X-Conversation-Request-ID", "X-Trace-ID", "X-B3-TraceId",
	} {
		check(hdr, req.Header.Get(hdr), false)
	}
	for _, hdr := range []string{
		"X-Conversation-ID", "X-Conversation-Message-ID", "X-Request-ID", "acp-connection-id",
	} {
		check(hdr, req.Header.Get(hdr), true)
	}
}

// TestOutboundAcceptIsPlainJSON 官方 chat Accept 恒为 application/json。
func TestOutboundAcceptIsPlainJSON(t *testing.T) {
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, &auth.Auth{UID: "u", AccessToken: "at"}, "", ChatMeta{})
	if got := req.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept = %q want application/json", got)
	}
	if got := req.Header.Get("Accept-Language"); got != "" {
		t.Errorf("Accept-Language = %q want empty（官方 chat 不发）", got)
	}
}

// TestGzipBodyRoundTrip gzipBody 产出可解压且内容一致。
func TestGzipBodyRoundTrip(t *testing.T) {
	raw := []byte(`{"model":"x","messages":[{"role":"user","content":"` + strings.Repeat("a", 5000) + `"}]}`)
	gz, err := gzipBody(raw)
	if err != nil {
		t.Fatalf("gzipBody: %v", err)
	}
	if len(gz) >= len(raw) {
		t.Errorf("压缩后 %d 字节未小于原文 %d（可压缩内容应显著变小）", len(gz), len(raw))
	}
	req, _ := http.NewRequest("POST", "https://x.invalid", nil)
	req.Body = http.NoBody
	_ = req
	// 用同一辅助解压回来核对
	plain := gunzipForTest(t, gz)
	if string(plain) != string(raw) {
		t.Errorf("解压后与原文不一致：%d vs %d 字节", len(plain), len(raw))
	}
}
