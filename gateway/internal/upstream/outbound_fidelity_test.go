// outbound_fidelity_test.go 出站 chat 头与官方 CLI 5.13.1/5.12.5 的比对。
//
// 2026-12-19 依据安装版 CLI 源码与桌面 host 注入链重定基线（headers-audit.md）：
//   - 桌面宿主通过 CODEBUDDY_CUSTOM_HEADERS 注入 X-Client-Version/Platform/Product；
//   - CLI 模型请求带 X-Agent-Type=main、X-Agent-Runtime（裸 CLI=other、桌面本地
//     会话=local-agent）、X-Root-Request-ID；
//   - CN 5.13.1 带 X-Agent-Core=agent-cli、X-Feature-Module（桌面宿主下为空串）；
//     global 5.12.5 两者都没有；
//   - x-stainless 由 OpenAI Node SDK 7.39.0 生成（官方 Electron-as-Node 实测
//     runtime-version=v22.21.1）；
//   - X-Private-Data 按域：CN=false、global=true（抓包值，非缺省）；
//     X-Requested-With 与 x-codebuddy-request 两形态都发；
//     CLI 模型请求不发送 X-Device-Token；ACP 宿主转发 acp-connection-id/acp-session-token。
//
// 传输层自动头（Host/Content-Length/Connection/Accept-Encoding）不参与比对。
package upstream

import (
	"sort"
	"strings"
	"testing"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/session"
)

var officialChatBaseHeaders = []string{
	"accept",
	"acp-connection-id",
	"acp-session-token",
	"authorization",
	"b3",
	"baggage",
	"content-type",
	"traceparent",
	"user-agent",
	"x-agent-intent",
	"x-agent-purpose",
	"x-agent-runtime",
	"x-agent-type",
	"x-b3-parentspanid",
	"x-b3-sampled",
	"x-b3-spanid",
	"x-b3-traceid",
	"x-client-platform",
	"x-client-product",
	"x-client-version",
	"x-codebuddy-request",
	"x-conversation-id",
	"x-conversation-message-id",
	"x-conversation-request-id",
	"x-domain",
	"x-ide-name",
	"x-ide-type",
	"x-ide-version",
	"x-private-data",
	"x-product",
	"x-request-id",
	"x-requested-with",
	"x-root-request-id",
	"x-stainless-arch",
	"x-stainless-lang",
	"x-stainless-os",
	"x-stainless-package-version",
	"x-stainless-retry-count",
	"x-stainless-runtime",
	"x-stainless-runtime-version",
	"x-trace-id",
	"x-user-id",
}

var officialChatCNOnlyHeaders = []string{"x-agent-core", "x-feature-module"}

func officialChatMetaForTest() ChatMeta {
	return ChatMeta{
		ConversationID:        session.NewUUIDv4Hyphenated(),
		ConversationRequestID: session.NewMessageID(),
		ACPConnectionID:       session.NewUUIDv7Hyphenated(),
		ACPSessionToken:       "fixture-acp-session-token",
	}
}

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
			c := &Client{Presentation: "desktop"}
			c.ChatHeaders(req, tc.auth, "", officialChatMetaForTest())

			got := map[string]bool{}
			for k := range req.Header {
				got[strings.ToLower(k)] = true
			}
			allowed := map[string]bool{}
			require := append([]string{}, officialChatBaseHeaders...)
			if tc.name == "cn" {
				require = append(require, officialChatCNOnlyHeaders...)
			}
			for _, h := range require {
				allowed[h] = true
				if !got[h] {
					t.Errorf("[%s] 缺少官方头 %q", tc.name, h)
				}
			}
			// 非 CN 不应多出 CN 5.13.1 才有的 Core/Feature。
			if tc.name != "cn" {
				for _, h := range officialChatCNOnlyHeaders {
					if got[h] {
						t.Errorf("[%s] 多发了 CN-only 头 %q", tc.name, h)
					}
				}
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
			c.ChatHeaders(req, tc.auth, "", officialChatMetaForTest())
			if got := req.Header.Get("X-Domain"); got != tc.want {
				t.Errorf("X-Domain = %q want %q", got, tc.want)
			}
		})
	}
}

// TestOutboundPrivateDataByRealm 官方抓包：CN=false、global=true；private-data=true。
func TestOutboundPrivateDataByRealm(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth *auth.Auth
	}{
		{"cn", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.codebuddy.cn"}},
		{"global", &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.workbuddy.ai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mustRequest(t)
			c := &Client{Presentation: "cli"}
			c.ChatHeaders(req, tc.auth, "", officialChatMetaForTest())
			want := "false"
			if tc.name == "global" {
				want = "true"
			}
			if got := req.Header.Get("X-Private-Data"); got != want {
				t.Errorf("普通会话 X-Private-Data = %q want %q", got, want)
			}
			meta := officialChatMetaForTest()
			meta.PrivateData = true
			req = mustRequest(t)
			c.ChatHeaders(req, tc.auth, "", meta)
			if got := req.Header.Get("X-Private-Data"); got != "true" {
				t.Errorf("private-data 会话 X-Private-Data = %q want true", got)
			}
		})
	}
}

// TestOutboundCLIAbsentHeaders 旧桌面 VLM/历史网关头在 CLI 模型请求中必须缺席。
func TestOutboundCLIAbsentHeaders(t *testing.T) {
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.codebuddy.cn"}, "",
		ChatMeta{
			GatewayRequestID:      "3f2b1c4d5e6f708192a3b4c5d6e7f809",
			ConversationID:        session.NewUUIDv4Hyphenated(),
			ConversationRequestID: session.NewMessageID(),
			ACPConnectionID:       session.NewUUIDv7Hyphenated(),
			ACPSessionToken:       "fixture-acp-session-token",
		})

	for _, hdr := range []string{
		"X-Device-Token",
		"X-Gateway-Request-ID",
		"X-Machine-ID",
		"X-Session-ID",
	} {
		if got := req.Header.Get(hdr); got != "" {
			t.Errorf("%s = %q want absent", hdr, got)
		}
	}
}

// TestOutboundHeaderValues 检查易被误改的官方取值。
func TestOutboundHeaderValues(t *testing.T) {
	cn := mustRequest(t)
	c := &Client{Presentation: "desktop"}
	c.ChatHeaders(cn, &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.codebuddy.cn"}, "", officialChatMetaForTest())
	if got, want := cn.Header.Get("User-Agent"), "WorkBuddy/5.13.1 WorkBuddy/5.13.1 CLI/2.185.0"; got != want {
		t.Errorf("CN UA = %q want %q", got, want)
	}
	if got := cn.Header.Get("X-Agent-Type"); got != "main" {
		t.Errorf("X-Agent-Type = %q want main", got)
	}
	if got := cn.Header.Get("X-Agent-Runtime"); got != "local-agent" {
		t.Errorf("X-Agent-Runtime = %q want local-agent", got)
	}
	if got := cn.Header.Get("X-Agent-Core"); got != "agent-cli" {
		t.Errorf("X-Agent-Core = %q want agent-cli", got)
	}
	if _, ok := cn.Header["X-Feature-Module"]; !ok {
		t.Error("CN 5.13.1 应发送 X-Feature-Module（桌面宿主下为空串）")
	}
	if got := cn.Header.Get("X-Client-Product"); got != "WorkBuddy" {
		t.Errorf("CN X-Client-Product = %q want WorkBuddy", got)
	}
	if got := cn.Header.Get("x-stainless-runtime-version"); got != "v22.21.1" {
		t.Errorf("x-stainless-runtime-version = %q want v22.21.1", got)
	}

	gl := mustRequest(t)
	c.ChatHeaders(gl, &auth.Auth{UID: "u", AccessToken: "at", Domain: "www.workbuddy.ai"}, "", officialChatMetaForTest())
	if got, want := gl.Header.Get("User-Agent"), "WorkBuddy/5.12.5 workbuddy-ai/5.12.5 CLI/2.181.0"; got != want {
		t.Errorf("global UA = %q want %q", got, want)
	}
	if got := gl.Header.Get("X-Client-Product"); got != "workbuddy-ai" {
		t.Errorf("global X-Client-Product = %q want workbuddy-ai", got)
	}
	if got := gl.Header.Get("X-Agent-Core"); got != "" {
		t.Errorf("global X-Agent-Core = %q want absent", got)
	}
	if _, ok := gl.Header["X-Feature-Module"]; ok {
		t.Error("global 5.12.5 不应发送 X-Feature-Module")
	}
}

// TestOutboundStandaloneCLIProfile 是服务端生产默认形态（presentation=cli）：
// 完整对齐官方独立 CLI；没有桌面宿主的 X-Client-*/ACP/growthEvent/Turing 头。
func TestOutboundStandaloneCLIProfile(t *testing.T) {
	hostOnly := map[string]bool{
		"acp-connection-id": true,
		"acp-session-token": true,
		"x-client-platform": true,
		"x-client-product":  true,
		"x-client-version":  true,
	}
	for _, tc := range []struct {
		name string
		auth *auth.Auth
	}{
		{"cn", &auth.Auth{AccessToken: "at", UID: "u", Domain: "www.codebuddy.cn"}},
		{"global", &auth.Auth{AccessToken: "at", UID: "u", Domain: "www.workbuddy.ai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mustRequest(t)
			c := &Client{Presentation: "cli", ClientName: "WorkBuddy", DeviceToken: "must-not-leak-in-cli"}
			c.ChatHeaders(req, tc.auth, "", officialChatMetaForTest())
			got := map[string]bool{}
			for k := range req.Header {
				got[strings.ToLower(k)] = true
			}
			require := append([]string{}, officialChatBaseHeaders...)
			if tc.name == "cn" {
				require = append(require, officialChatCNOnlyHeaders...)
			}
			for _, h := range require {
				if hostOnly[h] {
					continue
				}
				if h == "baggage" && tc.name == "global" {
					continue
				}
				if !got[h] {
					t.Errorf("[%s] 缺少独立 CLI 头 %q", tc.name, h)
				}
			}
			for h := range hostOnly {
				if got[h] {
					t.Errorf("[%s] 独立 CLI 不应发送桌面宿主头 %q", tc.name, h)
				}
			}
			for _, h := range []string{"x-device-token"} {
				if got[h] {
					t.Errorf("[%s] 独立 CLI 不应发送 %q", tc.name, h)
				}
			}
			if got := req.Header.Get("User-Agent"); !strings.HasPrefix(got, "CLI/") {
				t.Errorf("[%s] UA = %q want CLI prefix", tc.name, got)
			}
			if got := req.Header.Get("X-IDE-Type"); got != "CLI" {
				t.Errorf("[%s] X-IDE-Type = %q want CLI", tc.name, got)
			}
			if got := req.Header.Get("X-Agent-Runtime"); got != "other" {
				t.Errorf("[%s] X-Agent-Runtime = %q want other", tc.name, got)
			}
			if tc.name == "global" && got["baggage"] {
				t.Error("[global] 独立 CLI 5.12.5 不应发送 baggage")
			}
			if tc.name == "cn" && req.Header.Get("X-Feature-Module") != "cli_local" {
				t.Errorf("CN 独立 CLI X-Feature-Module = %q want cli_local", req.Header.Get("X-Feature-Module"))
			}
		})
	}
}

// TestOutboundEmptyPresentationDefaultsToApp 生产配置没有 presentation 字段时
// 默认形态对齐 Magpie WorkBuddy 插件实测可用形态：WorkBuddy UA、
// X-IDE=WorkBuddy、X-Agent-Runtime=local-agent、X-Private-Data=true，
// 不发 X-Client-*/Core/Feature/baggage/trace/device token。
func TestOutboundEmptyPresentationDefaultsToApp(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth *auth.Auth
		ua   string
	}{
		{"cn", &auth.Auth{AccessToken: "at", UID: "u", Domain: "www.codebuddy.cn"}, chatCNAppUA},
		{"global", &auth.Auth{AccessToken: "at", UID: "u", Domain: "www.workbuddy.ai"}, chatGlobalAppUA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mustRequest(t)
			c := &Client{} // Presentation 为空即生产旧 config
			c.ChatHeaders(req, tc.auth, "", officialChatMetaForTest())
			if got := req.Header.Get("User-Agent"); got != tc.ua {
				t.Errorf("UA = %q want %q", got, tc.ua)
			}
			if got := req.Header.Get("X-Agent-Runtime"); got != "local-agent" {
				t.Errorf("X-Agent-Runtime = %q want local-agent", got)
			}
			if got := req.Header.Get("X-Client-Product"); got != "" {
				t.Errorf("默认 App 形态不应发送 X-Client-Product，得到 %q", got)
			}
			if got := req.Header.Get("X-Device-Token"); got != "" {
				t.Errorf("默认 App 形态不应发送 X-Device-Token，得到 %q", got)
			}
			if req.Header.Get("X-Agent-Core") != "" {
				t.Errorf("默认 App 形态不应发送 X-Agent-Core")
			}
			if _, ok := req.Header["X-Feature-Module"]; ok {
				t.Errorf("默认 App 形态不应发送 X-Feature-Module")
			}
			if got := req.Header.Get("X-Private-Data"); got != "true" {
				t.Errorf("X-Private-Data = %q want true", got)
			}
			if got := req.Header.Get("X-Stainless-Timeout"); got != "1200" {
				t.Errorf("X-Stainless-Timeout = %q want 1200", got)
			}
			if req.Header.Get("X-Root-Request-ID") != "" {
				t.Error("默认 App 形态不应发送 X-Root-Request-ID")
			}
			if tc.name == "global" {
				if _, ok := req.Header["baggage"]; ok {
					t.Error("默认 App 形态不应发送 baggage")
				}
			}
		})
	}
	if p := (&Client{}).officialProfileForRealm(false); p.Presentation != "app" || !p.AppCompat || p.GrowthEvent {
		t.Errorf("默认 profile = %+v want app without CN growthEvent", p)
	}
	if p := (&Client{}).officialProfileForRealm(true); p.Presentation != "app" || !p.GrowthEvent {
		t.Errorf("默认 global profile = %+v want app with growthEvent", p)
	}
	if p := (&Client{Presentation: "desktop"}).officialProfileForRealm(true); p.Presentation != "desktop" || p.PrivateData != "false" || p.FeatureValue != "local-task" {
		t.Errorf("desktop profile = %+v want explicit desktop values", p)
	}
}

// TestOutboundIDsAreOfficialShape 逐个检查 ID 头形态：
// conversation id = dashed UUID；request/message/root = 32 hex v7；
// trace/span 是独立的随机值；ACP connection id = dashed v7。
func TestOutboundIDsAreOfficialShape(t *testing.T) {
	meta := officialChatMetaForTest()
	req := mustRequest(t)
	c := &Client{Presentation: "desktop"}
	c.ChatHeaders(req, &auth.Auth{UID: "u", AccessToken: "at"}, "", meta)

	conv := req.Header.Get("X-Conversation-ID")
	if !uuidRe.MatchString(conv) {
		t.Errorf("X-Conversation-ID = %q want dashed UUID", conv)
	}
	convReq := req.Header.Get("X-Conversation-Request-ID")
	if !session.IsUUIDv7(convReq) {
		t.Errorf("X-Conversation-Request-ID = %q want 32 hex v7", convReq)
	}
	if got := req.Header.Get("X-Root-Request-ID"); got != convReq {
		t.Errorf("X-Root-Request-ID = %q want %q", got, convReq)
	}
	for _, hdr := range []string{"X-Request-ID", "X-Conversation-Message-ID"} {
		if v := req.Header.Get(hdr); !session.IsUUIDv7(v) {
			t.Errorf("%s = %q want 32 hex v7", hdr, v)
		}
	}
	if req.Header.Get("X-Request-ID") != req.Header.Get("X-Conversation-Message-ID") {
		t.Error("X-Request-ID 与 X-Conversation-Message-ID 应同值")
	}
	traceID := req.Header.Get("X-Trace-ID")
	if len(traceID) != 32 || !isHex32(traceID) {
		t.Errorf("X-Trace-ID = %q want random 32 hex", traceID)
	}
	if len(req.Header.Get("X-B3-SpanId")) != 16 || len(req.Header.Get("X-B3-ParentSpanId")) != 16 {
		t.Errorf("B3 span/parent = %q/%q want 16 hex", req.Header.Get("X-B3-SpanId"), req.Header.Get("X-B3-ParentSpanId"))
	}
	if acp := req.Header.Get("acp-connection-id"); !uuidRe.MatchString(acp) {
		t.Errorf("acp-connection-id = %q want dashed UUID", acp)
	}
}

// TestOutboundAcceptIsPlainJSON 官方 chat Accept 恒为 application/json。
func TestOutboundAcceptIsPlainJSON(t *testing.T) {
	req := mustRequest(t)
	c := &Client{}
	c.ChatHeaders(req, &auth.Auth{UID: "u", AccessToken: "at"}, "", officialChatMetaForTest())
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
	plain := gunzipForTest(t, gz)
	if string(plain) != string(raw) {
		t.Errorf("解压后与原文不一致：%d vs %d 字节", len(plain), len(raw))
	}
}
