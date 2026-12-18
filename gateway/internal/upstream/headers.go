// Package headers 构造三类上游请求头（common / chat / billing / refresh）。
// 规则来自 docs/api-reference.md §0/§4/§6。
// 2026-09-16：所有请求头从同一独立凭据快照读取，避免刷新时拼出新旧混合的鉴权头。
// 2026-11-14：域名后缀按标签边界匹配；ACP 已格式化 UUID 仍校验十六进制内容。
package upstream

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/session"
)

const (
	// defaultClientVersion 出站 WorkBuddy 客户端版本段（UA 的 `WorkBuddy/<ver>` 与
	// X-IDE-Version）。对齐官方 WorkBuddy Desktop 分发包版本
	// （/tmp/wb-ua-fp/step1-fingerprint.md §1.2：WORKBUDDY_CLIENT_VERSION = 桌面端
	// package.json version）。config upstream.client_version 可覆盖（空 = 内置默认）。
	//
	// 2026-10-07 双端重新抓包（国内 WorkBuddy / 国际 WorkBuddy AI，均为 5.7.6）：
	// 桌面端 last-launch.json 的 version、install-manifest.json 的 appVersion、
	// 以及 GUI 形态出站 UA 的 `WorkBuddy/<ver>` 段三者一致为 5.7.6
	// （CLIENT_INFO_PLATFORM_VERSION / CLIENT_INFO_PRODUCT_VERSION 注入）。
	//
	// 2026-10-17 双端再次抓包，官方已升级：
	//   国内 WorkBuddy  5.8.3 → UA `WorkBuddy/5.8.3 WorkBuddy/5.8.3 CLI/2.161.0`
	//   国际 WorkBuddyAI 5.8.4 → UA `WorkBuddy/5.8.4 workbuddy-ai/5.8.4 CLI/2.161.0`
	//
	// 2026-10-29 再抓（V5.9.3，_wb_capture_new 033/039）：
	//   国内 `WorkBuddy/5.9.3 WorkBuddy/5.9.3 CLI/2.165.0`
	//   国际 `WorkBuddy/5.9.3 workbuddy-ai/5.9.3 CLI/2.165.0`
	// 版本段过旧本身就是指纹：上游按 UA 解析客户端版本，5.8.x 已是上一个版本。
	// 注意国际版第二段是**小写连字符** `workbuddy-ai`（与首段 `WorkBuddy` 不同大小写），
	// 见 defaultWorkBuddyUAFor。
	//
	// 2026-12-15 双端安装包核对（用户当日更新的最新客户端）：
	//   CN     D:\Program Files\WorkBuddy\versions\5.13.1    appVersion 5.13.1
	//   global C:\Program Files\WorkBuddyAI\versions\5.12.5  appVersion 5.12.5
	// 内置 @genie/agent-cli：CN 2.185.0 / global 2.181.0。
	// 版本段过旧本身就是指纹：上游按 UA 解析客户端版本，5.12.3 已是旧版。
	defaultClientVersionCN     = "5.13.1"
	defaultClientVersionGlobal = "5.12.5"
	// defaultCliVersion 出站 UA 中 `CLI/<ver>` 段版本。对齐官方内置 CLI
	// （cli/package.json publishConfig.customPackage.version）。
	//
	// 2026-10-07 双端重新抓包：5.7.6 分发包内置 CLI 已升到 2.156.0
	// （CLIENT_INFO_USER_AGENT_EXTENSION = CLI/2.156.0，双端一致）。
	// 该值同时是 X-IDE-Version 之外唯一随包升级而变动的版本段。
	//
	// 2026-10-17 再次抓包：随 5.8.x 升级到 2.161.0（双端一致）。
	//
	// 2026-12-15：CN 5.13.1 内置 @genie/agent-cli 2.185.0，global 5.12.5 内置 2.181.0。
	defaultCliVersionCN     = "2.185.0"
	defaultCliVersionGlobal = "2.181.0"

	originRefererCN     = "https://www.codebuddy.cn"
	originRefererGlobal = "https://www.workbuddy.ai"
)

// originRefererFor 按账号 realm 返回 Origin/Referer 基础域：
// global → https://www.workbuddy.ai；cn（含全局开关未开）→ https://www.codebuddy.cn。
func originRefererFor(a *auth.Auth) string {
	if a != nil && a.IsGlobal() {
		return originRefererGlobal
	}
	return originRefererCN
}

// clientVersion 生效的 WorkBuddy 客户端版本：Client.ClientVersion 非空则取之，
// 否则按 realm 取内置默认（CN 5.13.1 / global 5.12.5）。
func (c *Client) clientVersion(a *auth.Auth) string {
	global := a != nil && a.IsGlobal()
	return c.clientVersionForRealm(global)
}

func (c *Client) clientVersionForRealm(global bool) string {
	if c != nil && c.ClientVersion != "" {
		return c.ClientVersion
	}
	if global {
		return defaultClientVersionGlobal
	}
	return defaultClientVersionCN
}

// cliVersion 生效的 CLI 版本：Client.CliVersion 非空则取之，否则按 realm 取内置默认
// （CN 2.185.0 / global 2.181.0）。
func (c *Client) cliVersion(a *auth.Auth) string {
	global := a != nil && a.IsGlobal()
	return c.cliVersionForRealm(global)
}

func (c *Client) cliVersionForRealm(global bool) string {
	if c != nil && c.CliVersion != "" {
		return c.CliVersion
	}
	if global {
		return defaultCliVersionGlobal
	}
	return defaultCliVersionCN
}

// defaultWorkBuddyUAFor 组装默认客户端出站 UA：
// `WorkBuddy/<clientVersion> WorkBuddy/<clientVersion> CLI/<cliVersion>`。
//
// 2026-12-15 双端最新客户端源码确证（CN 5.13.1 / global 5.12.5 的
// `buildVlmGatewayHeaders`，两个 realm 走同一份代码）：
//
//	t[`User-Agent`] = [`WorkBuddy/${n}`, `WorkBuddy/${n}`, ...(r ? [`CLI/${r}`] : [])].join(` `)
//
// 即第二段**恒为 `WorkBuddy`**，不再按 realm 分叉成 `workbuddy-ai`。旧实现在
// global 发 `workbuddy-ai`（来自 5.8.x 抓包），在当前版本上是官方不会产生的形态。
func (c *Client) defaultWorkBuddyUAFor(a *auth.Auth) string {
	version := c.clientVersion(a)
	platform := "WorkBuddy"
	if a != nil && a.IsGlobal() {
		platform = "workbuddy-ai"
	}
	return "WorkBuddy/" + version + " " + platform + "/" + version +
		" CLI/" + c.cliVersion(a)
}

// userAgent 返回当前出站 UA（客户端出站路径：chat/refresh/FetchModels）。
// 优先级：Client.UserAgent（config user_agent）显式覆盖 > 按账号 realm 的默认 WorkBuddy 三段式。
// 显式覆盖兼容既有覆盖逻辑：用户配了即以用户值为准（自定义品牌/版本），
// 未配则走官方桌面端默认形态（两 realm 同为 `WorkBuddy` 平台段）。
func (c *Client) userAgent(a *auth.Auth) string {
	if c != nil && c.UserAgent != "" {
		return c.UserAgent
	}
	return c.defaultWorkBuddyUAFor(a)
}

// billingUA 白名单类（billing/checkin/banner）出站 UA。
// 语义对齐官方 application-manifest.js:27590-27601（banner 白名单接口显式头组）：
// 这类接口用单段 `WorkBuddy/<clientVersion>`（不带 CLI 段——官方 banner 显式覆写 UA
// 为 `WorkBuddy/<pkgVer>`，RestOperations 层的 CLI 扩展段被业务层固化覆盖掉）。
// 默认（client_name 空）即生效（伪造官方桌面端指纹）；
// 显式 client_name="SaaS" 则不设 UA（还原旧行为，Go 默认 UA）。
func (c *Client) billingUA(a *auth.Auth) string {
	if c == nil || c.attributionClientName() == "SaaS" {
		return ""
	}
	return "WorkBuddy/" + c.clientVersion(a)
}

// resolveDeviceToken 解析本次请求的 X-Device-Token 取值。
// 优先级：auth.Auth.DeviceToken（每号）> Client.DeviceToken（config 全局）> 文件兜底。
// 三者皆空/读失败则返回空串（调用方不注入该头，优雅降级）。
// 为什么不放进 CommonHeaders：鉴权/刷新类头（refresh / FetchModels）给设备 token
// 无意义且可能被上游风控误判为异常客户端；只在 chat/billing 业务请求注入。
func (c *Client) resolveDeviceToken(a *auth.Auth) string {
	a = a.Snapshot()
	if a != nil && a.DeviceToken != "" {
		return a.DeviceToken
	}
	global := a != nil && a.IsGlobal()
	if global {
		if c != nil && c.DeviceTokenGlobal != "" {
			return c.DeviceTokenGlobal
		}
		if c != nil && c.DeviceTokenFileGlobal != "" {
			if tok := readDeviceTokenFile(c.DeviceTokenFileGlobal); tok != "" {
				return tok
			}
		}
	} else {
		if c != nil && c.DeviceTokenCN != "" {
			return c.DeviceTokenCN
		}
		if c != nil && c.DeviceTokenFileCN != "" {
			if tok := readDeviceTokenFile(c.DeviceTokenFileCN); tok != "" {
				return tok
			}
		}
	}
	if c != nil && c.DeviceToken != "" {
		return c.DeviceToken
	}
	if c != nil && c.DeviceTokenFile != "" {
		return readDeviceTokenFile(c.DeviceTokenFile)
	}
	return ""
}

// injectDeviceToken 在 req 注入 X-Device-Token 头（仅当取到非空 token）。
func (c *Client) injectDeviceToken(req *http.Request, a *auth.Auth) {
	if tok := c.resolveDeviceToken(a); tok != "" {
		req.Header.Set("X-Device-Token", tok)
	}
}

// deriveAccountStableID 按 uid + 用途盐稳定派生 36 hex 设备/会话标识。
// 跨重启稳定（固定盐 "wb2a:"，不随进程换——这是与 session 包 deriveSalt 的本质差异：
// 那是会话键维度的进程级随机盐，重启换新；本函数是账号维度，必须跨重启恒定）、
// 账号间互异（uid 不同则不同）、同 uid 同用途恒同值（幂等）。对齐 hub
// wb_fingerprint.py:derive_id 的 md5(salt:uid)[:36] 语义。
// 用 sha256（非 md5）——项目既有派生（session/ids.go、cache_key.go）全用 sha256，
// 保持一致；截 36 hex 与 hub 的 [:36] 同形态（提供更长熵）。
//
// 两个用途：
//   - purpose="machine" → X-Machine-ID（设备级，跨会话稳定）
//   - purpose="session" → X-Session-ID（账号固定会话，跨重启稳定——hub 语义）
func deriveAccountStableID(uid, purpose string) string {
	sum := sha256.Sum256([]byte("wb2a:" + purpose + ":" + uid))
	return hex.EncodeToString(sum[:18]) // 36 hex chars
}

// injectAccountStableHeaders 在 req 注入 X-Machine-ID / X-Session-ID：按 uid 稳定
// 派生，跨重启固定、账号间互异。对齐官方桌面端「每账号一台固定虚拟设备」语义，
// 防多号被上游按设备指纹缺失/漂移关联风控。uid 为空时不注入（匿名请求无设备
// 标识，上游不要求）。
func (c *Client) injectAccountStableHeaders(req *http.Request, a *auth.Auth) {
	if a == nil || a.UID == "" {
		return
	}
	req.Header.Set("X-Machine-ID", deriveAccountStableID(a.UID, "machine"))
	req.Header.Set("X-Session-ID", deriveAccountStableID(a.UID, "session"))
}

// CommonHeaders 设置所有 API 共享的请求头。
func (c *Client) CommonHeaders(req *http.Request, a *auth.Auth) {
	a = a.Snapshot()
	req.Header.Set("Content-Type", "application/json")
	// Accept 非流式默认 application/json（D6：去掉宽松的 text/plain, */*）。
	// chat 路径在 ChatHeaders 覆盖为流式 event-stream。
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	// Origin / Referer 只给非 chat 的业务接口（登录/刷新/计费/模型列表等）。
	//
	// 官方 chat 抓包（global 005742_0068 / CN 005747_0101）里**没有**这两个头：
	// 桌面端发 chat 走的是 Node SDK（x-stainless-* 指纹），SDK 默认不带浏览器
	// 语义的 Origin/Referer；而登录/刷新链路走的是网页端 XHR，才带这两个头。
	// 2026-10-17 生产 dump 实测：网关在 chat 上同时发 Origin+Referer 且带
	// x-stainless-*，是「SDK 客户端却自称浏览器」的矛盾组合，属可疑指纹。
	// chat 路径由 ChatHeaders 在调用 CommonHeaders 之后删除（见 stripBrowserHeaders）。
	if !isChatPath(req.URL.Path) {
		origin := originRefererFor(a)
		req.Header.Set("Origin", origin)
		req.Header.Set("Referer", origin+"/")
	}
	// User-Agent 用官方桌面端三段式（两 realm 同形，见 defaultWorkBuddyUAFor）。
	req.Header.Set("User-Agent", c.userAgent(a))
	// X-CodeBuddy-Request: 1（官方客户端风控闸门头，所有 API 请求必带，D1）。
	req.Header.Set("X-CodeBuddy-Request", "1")
	// Accept-Language 按 realm 切（D5）：CN zh-CN，global en-US。官方客户端按账号域
	// 发对应语言标识，对齐避免上游风控按语言缺失误判。
	req.Header.Set("Accept-Language", acceptLanguageFor(a))
	// X-Machine-ID / X-Session-ID：按 uid 稳定派生的账号级设备头（见
	// injectAccountStableHeaders）。**官方 chat 抓包里没有这两个头**（只在 hub /
	// 登录链路出现），chat 路径由 ChatHeaders 删除，其余接口保留。
	c.injectAccountStableHeaders(req, a)
}

// isChatPath 判断出站路径是否为 chat/completions（各类入口前缀均覆盖）。
func isChatPath(path string) bool {
	return strings.HasSuffix(path, "/chat/completions")
}

// stripBrowserHeaders 从 chat 出站请求里删除官方桌面端不发的头。
//
// 官方 chat 请求由 @openai Node SDK 发出，形态是「SDK 客户端」：带 x-stainless-*、
// 不带 Origin/Referer（浏览器语义）、不带网关自有派生头（X-Machine-ID /
// X-Session-ID）。2026-10-17 生产 dump 实测网关把这两类混在一起发，正是
// global 域持续被 11128 拒绝的可疑点之一。
//
// 2026-10-31 逐字段比对（官方 _wb_capture2 / _wb_capture_new vs 生产 dump）后追加：
//   - Accept-Language：官方 chat 请求**不发**（浏览器语义，SDK 不带）；
//   - X-Gateway-Request-ID：网关自有头，官方没有。它进上游等于自报「这是转发来的」。
//
// 保留 X-Device-Token（官方必发，见 injectDeviceToken）。
func stripBrowserHeaders(req *http.Request) {
	req.Header.Del("Origin")
	req.Header.Del("Referer")
	req.Header.Del("X-Machine-ID")
	req.Header.Del("X-Session-ID")
	req.Header.Del("Accept-Language")
	req.Header.Del("X-Gateway-Request-ID")
}

// acceptLanguageFor 按账号 realm 返回 Accept-Language：global → en-US，cn → zh-CN。
func acceptLanguageFor(a *auth.Auth) string {
	if a != nil && a.IsGlobal() {
		return "en-US"
	}
	return "zh-CN"
}

// chatDomainFor 返回 chat 出站应携带的 X-Domain。
//
// 语义（2026-10-31 双版本抓包实证）：X-Domain 是**请求目标站点域**，与 chat 请求
// 的 URL Host 一致，而不是账号 SSO 登录域。官方桌面端：
//
//	CN     chat → https://www.workbuddy.cn/v2/chat/completions，X-Domain: www.workbuddy.cn
//	global chat → https://www.workbuddy.ai/v2/chat/completions，X-Domain: www.workbuddy.ai
//
// 账号 auth 文件里的 domain 是登录入口（CN 为 www.codebuddy.cn），不能直接当
// X-Domain 用。这里按 realm 归一：
//   - global → www.workbuddy.ai（固定，见 injectGlobalChatHeaders）
//   - cn     → 账号域已是 workbuddy.cn 系则原样用，否则**无条件**归一为
//     www.workbuddy.cn（官方客户端不看账号有没有登录域，一律发这个值）
//
// 恒返回非空：官方 CN chat 请求 100% 带 X-Domain，缺了就是自造形态。
func chatDomainFor(a *auth.Auth) string {
	if a == nil {
		return "www.workbuddy.cn"
	}
	if a.IsGlobal() {
		return "www.workbuddy.ai"
	}
	// CN：保留私有部署可能写入的 workbuddy.cn 原值，其余一律归一。
	if host := hostOfDomain(a.Domain); host == "workbuddy.cn" || strings.HasSuffix(host, ".workbuddy.cn") {
		return host
	}
	return "www.workbuddy.cn"
}

// hostOfDomain 从 domain 取值里剥掉协议与路径，返回纯主机名（小写）。
// auth 文件里的 domain 形态不统一：`www.codebuddy.cn`、`https://api.trae.com.cn`、
// 空串都出现过。非域名形态（如 trae 的 URL）返回空串，调用方据此回落。
func hostOfDomain(domain string) string {
	d := strings.TrimSpace(strings.ToLower(domain))
	if d == "" {
		return ""
	}
	if i := strings.Index(d, "://"); i >= 0 {
		d = d[i+3:]
	}
	if i := strings.IndexByte(d, '/'); i >= 0 {
		d = d[:i]
	}
	// 只有含点的才算主机名；纯 token 一律视为无效。
	if !strings.Contains(d, ".") {
		return ""
	}
	return d
}

// injectCodeBuddyRequest 在 req 注入 X-CodeBuddy-Request: 1。
// billing 域未走 CommonHeaders，单独注入保证全出站覆盖。
func (c *Client) injectCodeBuddyRequest(req *http.Request) {
	req.Header.Set("X-CodeBuddy-Request", "1")
}

// injectGlobalChatHeaders global 账号的 chat 专属声明头：
//   - X-Domain: www.workbuddy.ai  显式声明国际版域（与请求 URL Host 一致）
//
// 2026-10-31 按官方抓包修正：**不再发 X-No-Enterprise-Id**。官方 V5.9.3 的
// global chat 请求（_wb_capture_new 039）里没有这个头——它是网关早期从
// 「个人账号无企业 ID，显式声明」的推测加上的，官方从不发。多发一个官方没有
// 的头与少发同样属于指纹差异（见 outbound_fidelity_test.go 的基线断言）。
func (c *Client) injectGlobalChatHeaders(req *http.Request, a *auth.Auth) {
	if a == nil || !a.IsGlobal() {
		return
	}
	req.Header.Set("X-Domain", "www.workbuddy.ai")
}

// ChatMeta 一次 chat 出站的会话头族元数据（issue #35：后台按 X-Conversation-Request-ID
// 聚合请求，官方客户端一次 user send 内所有 tool call/重试/换号复用同一个 ID）。
// handler 在轮转循环外生成 conversationID / conversationRequestID，循环内每次出站
// 复用同值；TraceID 透传入站值（空 = 回落 conversationRequestID）。
// messageID（消息级，每条独立）由 ChatHeaders 内部生成，无需外部可见。
type ChatMeta struct {
	CallerID              string // Authenticated caller ID; never an API secret.
	GatewayRequestID      string // Gateway-generated request id; shared by all attempts.
	ConversationID        string // X-Conversation-ID：body 提取的入站值，空则不发（透传优先，不伪造）
	ConversationRequestID string // X-Conversation-Request-ID / X-Root-Request-ID：聚合主键，必发
	TraceID               string // X-Trace-ID：入站透传值，空则回落 conversationRequestID
	ACPConnectionID       string // acp-connection-id：仅当调用方确有 ACP 连接标识时透传；普通 CLI/Codex 不发
	ACPSessionToken       string // acp-session-token：桌面 ACP 注入 CLI 的会话令牌；不记录日志
	PrivateData           bool   // 仅 private-data 会话发送 X-Private-Data:true；普通主会话缺席
}

// ChatHeaders 在 common 之上加 chat 专属的账号头。
// 缺省字段用 X-No-* 约定（与 CodeBuddy 官方 CLI 一致）。
// clientIP 为本次请求的客户端 IP（按参数传递，不读共享字段——避免并发串扰）；
// PassthroughIP=false 或 clientIP 为空时不注入 IP 头。
// meta 为会话头族元数据（CN/global 同构，纯新增，不改既有头），见 injectConversationHeaders。
func (c *Client) ChatHeaders(req *http.Request, a *auth.Auth, clientIP string, meta ChatMeta) {
	if meta.GatewayRequestID != "" {
		req.Header.Set("X-Gateway-Request-ID", sanitizeHeaderValue(meta.GatewayRequestID))
	}
	a = a.Snapshot()
	profile := c.officialProfileFor(a)
	c.CommonHeaders(req, a)
	// chat 路径裁剪成官方 SDK 形态（删 Origin/Referer/X-Machine-ID/X-Session-ID），
	// 见 stripBrowserHeaders 注释。
	stripBrowserHeaders(req)
	// Magpie WorkBuddy 插件实测工作形态不发 x-codebuddy-request；cli/desktop
	// 形态保留 CommonHeaders 设置的该头。
	if profile.AppCompat {
		req.Header.Del("X-CodeBuddy-Request")
	}
	// chat 流式 Accept 覆盖 CommonHeaders 的非流式默认（D6）。
	//
	// 2026-10-31 修正：官方 chat 请求的 Accept **恒为 `application/json`**，
	// 从不发 `text/event-stream`（_wb_capture2 四份 + _wb_capture_new 两份，
	// 6/6 一致）。SSE 由上游按请求体 stream=true 决定，与 Accept 无关。
	// 此前网关发 `application/json, text/event-stream` 是官方没有的形态。
	req.Header.Set("Accept", "application/json")
	// Chat 的 UA/IDE/X-Product/X-Agent-* 必须来自同一官方形态（CLI/桌面宿主），
	// 不能把桌面 VLM 的 UA 与 CLI 的会话头混用。非 chat 路径仍由 CommonHeaders
	// 保持原有桌面形态。
	req.Header.Set("User-Agent", c.officialUserAgent(a, profile))
	if a.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.AccessToken)
	} else {
		req.Header.Set("X-No-Authorization", "1")
	}
	if a.UID != "" {
		req.Header.Set("X-User-Id", a.UID)
	} else {
		req.Header.Set("X-No-User-Id", "1")
	}
	// 安全红线：绝不在 chat 请求里携带 X-Refresh-Token。
	// 企业与域头按 realm 分发。
	//
	// 2026-10-31 逐字段比对官方抓包后修正：CN 桌面端 chat 请求**不发**
	// X-No-Enterprise-Id（该头只在 global 客户端出现，见 injectGlobalChatHeaders）。
	// 此前 CN 分支在无企业 ID 时发它，凭空多出一个官方 CN 客户端没有的头。
	// 企业账号仍发真实 X-Enterprise-Id（私有部署/企业版场景，官方同形）。
	if a != nil && !a.IsGlobal() {
		if a.EnterpriseID != "" {
			req.Header.Set("X-Enterprise-Id", a.EnterpriseID)
		}
		// X-Domain 必须发 chat 上游域，**不是**账号登录域。
		//
		// 官方抓包实证（_wb_capture2 的 005747_0101 / 005755_0150，V5.9.3 的
		// _wb_capture_new 033）：CN 桌面端 chat 请求的 X-Domain 恒为
		// `www.workbuddy.cn`，与请求 URL 的 Host 完全一致。而 auth 文件里的
		// domain 是**登录域** `www.codebuddy.cn`（SSO 入口），把它当 X-Domain 发出去
		// 就是「用 codebuddy.cn 的域声明访问 workbuddy.cn 的 chat 接口」——一个官方
		// 客户端绝不会产生的组合。
		req.Header.Set("X-Domain", chatDomainFor(a))
	} else {
		c.injectGlobalChatHeaders(req, a)
	}
	// 用量归属头：真实桌面端发 X-Agent-Purpose="conversation" + X-IDE-Name/Type/X-Product
	// 识别 client，避免上游用量统计里 client/agentPurpose 为空。来源 xiaofan6ya/converter.py。
	// 默认（ClientName 空）即伪造 WorkBuddy 桌面端头组（见 injectAttribution）；
	// 显式 ClientName="SaaS" 还原旧行为（仅 X-Product="SaaS"）。
	c.injectAttribution(req, a, profile)
	// 意图/角色头与 SDK 指纹头：官方 CLI 每条模型请求固定携带（见两个 injector 注释，
	// 取值来自 2026-09-17 国际版客户端抓包）。补齐后网关出站头组与官方客户端同形。
	c.injectAgentIntentHeaders(req, profile)
	c.injectSDKFingerprintHeaders(req, profile)
	// ACP/隐私声明头：仅桌面 ACP 宿主链路转发；普通主会话按官方默认不发
	// X-Private-Data。见 injectACPHeaders 注释。
	c.injectACPHeaders(req, a, meta, profile)
	c.injectClientIdentityHeaders(req, profile)
	// 客户端 IP 透传：仅当 PassthroughIP=true 且本次请求 clientIP 参数非空（见 handler 设置）。
	// 缺省 false（反代安全边界：不把内网/代理 IP 暴露给上游）。
	c.injectClientIP(req, clientIP)
	// 官方 CLI 的 /v2/chat/completions 模型请求不携带 X-Device-Token（该头属于
	// 桌面 auth-state/Turing 路径）；只有 desktop 形态（桌面宿主 RPC 注入）才带。
	if profile.ClientHeaders {
		c.injectDeviceToken(req, a)
	}
	// 会话头族（对话/请求/消息/B3 链路）：纯新增，CN/global 同构，见 injectConversationHeaders。
	c.injectConversationHeaders(req, meta, profile, a)
}

// injectConversationHeaders 注入官方客户端会话头族（issue #35 后台聚合）。
// 头族分四层，各司其职：
//   - X-Conversation-ID：会话级，多轮稳定（body 的 conversationId）。**必发**——
//     入站给了就透传，没给就按 messageID 生成带横线 UUID；官方客户端无条件发，
//     缺失会被上游判 11128（2026-10-17 实测）。
//   - X-Conversation-Request-ID：**对话轮级聚合主键**，必发。一次 user send 内的
//     所有 tool call/重试/换号/降级复用同一个 → 后台按它聚合成一条（不再碎片化）。
//   - X-Conversation-Message-ID = X-Request-ID：消息级，每条独立（32 位 hex）。
//   - X-Root-Request-ID：= conversationRequestID（根请求追踪）。
//   - X-Trace-ID：入站透传或 = conversationRequestID。
//   - X-B3-TraceId / X-B3-SpanId / X-B3-Sampled：链路族。B3 规范只认 16/32 hex
//     TraceId 与 16 hex SpanId；入站 conversationRequestID 非法时 TraceId 回落
//     messageID（恒 32 hex），SpanId 取 messageID[:16]（每消息新）。
func (c *Client) injectConversationHeaders(req *http.Request, meta ChatMeta, profile officialProfile, a *auth.Auth) {
	convReqID := strings.TrimSpace(meta.ConversationRequestID)
	if !session.IsUUIDv7(convReqID) {
		convReqID = session.NewMessageID()
	}
	messageID := session.NewMessageID()
	conversationID := officialConversationID(meta.ConversationID)
	req.Header.Set("X-Conversation-ID", conversationID)
	req.Header.Set("X-Conversation-Request-ID", convReqID)
	// 官方 CLI 5.13.1/5.12.5：X-Request-ID 与 X-Conversation-Message-ID 同值，
	// 均为小写 32 hex UUIDv7、无横线；Conversation-ID 才是带横线 UUID。
	req.Header.Set("X-Conversation-Message-ID", messageID)
	req.Header.Set("X-Request-ID", messageID)
	if profile.AppCompat {
		// Magpie WorkBuddy 插件（实测可用形态）只发会话/轮次/消息四个 ID，
		// 不发 X-Root-Request-ID、trace/B3 和 baggage。
		return
	}
	req.Header.Set("X-Root-Request-ID", convReqID)
	// 官方 trace/span 是随机独立值，不能从 conversationRequestId/messageID
	// 派生（上游可直接把确定性关系当指纹）。每次出站生成新的 trace/span。
	traceID := randomHex(16)
	spanID := randomHex(8)
	parentSpanID := randomHex(8)
	req.Header.Set("X-Trace-ID", traceID)
	req.Header.Set("X-B3-TraceId", traceID)
	req.Header.Set("X-B3-SpanId", spanID)
	req.Header.Set("X-B3-ParentSpanId", parentSpanID)
	req.Header.Set("X-B3-Sampled", "1")
	req.Header.Set("traceparent", "00-"+traceID+"-"+spanID+"-01")
	req.Header.Set("b3", traceID+"-"+spanID+"-1-"+parentSpanID)
	// 官方桌面宿主 5.13.1：session_id + workbuddy.client_platform=pc + request_id；
	// 5.12.5：只有 session_id + request_id。独立 CLI 的 global 5.12.5 无 baggage。
	if profile.Baggage {
		baggage := "codebuddy.session_id=" + conversationID
		if a == nil || !a.IsGlobal() {
			baggage += ",workbuddy.client_platform=pc"
		}
		baggage += ",codebuddy.conversation_request_id=" + convReqID
		req.Header.Set("baggage", baggage)
	}
}

// officialConversationID accepts a dashed or 32-hex UUID in the official
// session-id form. The official X-Conversation-ID is conventionally a UUIDv4
// (only X-Conversation-Request-ID is v7); this helper preserves any valid UUID
// and replaces non-UUID caller/session hashes with a fresh UUIDv4.
func officialConversationID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if len(raw) == 32 && isHex32(raw) {
		return uuidFormatted(raw)
	}
	if len(raw) == 36 && raw[8] == '-' && raw[13] == '-' && raw[18] == '-' && raw[23] == '-' {
		plain := raw[0:8] + raw[9:13] + raw[14:18] + raw[19:23] + raw[24:36]
		if isHex32(plain) {
			return raw
		}
	}
	return session.NewUUIDv4Hyphenated()
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// normalizeChatMeta makes conversation/request IDs official-shaped once per
// inbound request, before both body preparation and header injection. Those
// two paths must not independently generate different IDs.
func normalizeChatMeta(meta ChatMeta) ChatMeta {
	if !session.IsUUIDv7(strings.TrimSpace(meta.ConversationRequestID)) {
		meta.ConversationRequestID = session.NewMessageID()
	}
	meta.ConversationID = officialConversationID(meta.ConversationID)
	return meta
}

// randomHex returns n random bytes as lowercase hex. On the (practically
// impossible) crypto/rand failure it falls back to the UUIDv7 generator rather
// than emitting an empty or fixed trace header.
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err == nil {
		return hex.EncodeToString(b)
	}
	seed := session.NewMessageID()
	out := make([]byte, 0, n*2)
	for len(out) < n*2 {
		out = append(out, seed...)
		seed = session.NewMessageID()
	}
	return string(out[:n*2])
}

// uuidFormatted 把 32 hex 渲染成官方 X-Conversation-ID 的带横线 UUID 形态
// （8-4-4-4-12）。入参不是 32 hex 时返回空串，由调用方决定回落。
func uuidFormatted(raw string) string {
	if len(raw) != 32 {
		return ""
	}
	for i := 0; i < 32; i++ {
		c := raw[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return ""
		}
	}
	lower := strings.ToLower(raw)
	return lower[0:8] + "-" + lower[8:12] + "-" + lower[12:16] + "-" + lower[16:20] + "-" + lower[20:32]
}

// validTraceID 判断 B3 TraceId 是否合法：16 或 32 位 hex（全新大小写均可）。
// 官方客户端生成的 conversationRequestId 是 32 位 hex（UUID 去横线），入站透传值
// 可能是任意形状（含横线/超长/非 hex），直接塞进 B3 头会破坏链路关联（issue #35）。
func validTraceID(s string) bool {
	if len(s) != 16 && len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// sanitizeHeaderValue 清掉头值里 Go 拒绝的字节，避免客户端可控字段直接进 HTTP 头。
//
// 背景（2026-10-02 第二轮体检发现）：conversation_id 来自请求体，在免鉴权部署里
// 客户端完全可控。若含 \r\n 或其它非法字节，net/http 在写请求时返回错误，整个
// /v1/chat/completions 以 transport error（503）失败，还会把该账号记一次失败
// ——客户端可以据此稳定地打掉自己的请求并消耗账号。
//
// 这里的处理是**丢弃**非法字节而不是报错：会话标识只是聚合用的旁路信息，不值得
// 让整条请求失败；清掉后仍保留可读前缀，聚合键的稳定性由网关自己生成的
// X-Conversation-Request-ID 保证（那个值不来自客户端）。
func sanitizeHeaderValue(value string) string {
	// 快路径：绝大多数值本就干净，不必分配。
	clean := true
	for i := 0; i < len(value); i++ {
		if !validHeaderByte(value[i]) {
			clean = false
			break
		}
	}
	if clean {
		return value
	}
	out := make([]byte, 0, len(value))
	for i := 0; i < len(value); i++ {
		if validHeaderByte(value[i]) {
			out = append(out, value[i])
		}
	}
	return string(out)
}

// validHeaderByte 报告 b 是否可以安全出现在 HTTP 头值里。
// 按 RFC 7230 field-value：可见 ASCII（0x21-0x7E）加空格与水平制表符；
// 其余（含 CR/LF/DEL/0x80+）一律丢弃——0x80+ 会被 net/http 按 latin-1 原样送出，
// 上游日志里会变成乱码。
func validHeaderByte(b byte) bool {
	if b == ' ' || b == '\t' {
		return true
	}
	return b >= 0x21 && b <= 0x7E
}

// attributionClientName 生效的用量归属名：ClientName 非空取之；
// 空默认 "WorkBuddy"（伪造官方桌面端指纹；显式配 "SaaS" 可还原旧行为）。
func (c *Client) attributionClientName() string {
	// ClientName=="WorkBuddy" 是配置默认值（Default() 会写），应让 officialProfile
	// 决定 CLI/桌面形态的 X-IDE-*；只有显式自定义（SaaS/MyEditor/...）才覆盖。
	if c != nil && c.ClientName != "" && c.ClientName != "WorkBuddy" {
		return c.ClientName
	}
	return "WorkBuddy"
}

// injectAttribution 注入用量归属头（X-Agent-Purpose / X-IDE-* / X-Product）。
// 仅在 chat/completions 路径生效（ChatHeaders 调用）。
//
// 默认（ClientName 空）即对齐官方 WorkBuddy 桌面端实发头组：X-Agent-Purpose="conversation"
// + X-IDE-Name/Type="WorkBuddy" + X-IDE-Version=client_version，而 X-Product 固定 "SaaS"。
// X-Product 的取值来自 2026-09-17 国际版客户端抓包原文（本机 CLI host 实发
// /v2/chat/completions）：`X-Product: SaaS`（部署形态 deploymentType），不是产品名。
// X-IDE-* 仍用产品名 `WorkBuddy`，与抓包中的 `X-IDE-Type: WorkBuddy` /
// `X-IDE-Name: WorkBuddy` 一致。显式 ClientName="SaaS" 还原旧行为（仅 X-Product="SaaS"，
// 不设 X-IDE-*）；配其他值则 X-IDE-* 三头跟随该值，X-Product 仍为 "SaaS"。
func (c *Client) injectAttribution(req *http.Request, a *auth.Auth, profile officialProfile) {
	if c != nil && c.ClientName != "" && c.ClientName != "WorkBuddy" {
		name := c.ClientName
		if name == "SaaS" {
			req.Header.Set("X-Product", "SaaS")
			return
		}
		req.Header.Set("X-Agent-Purpose", "conversation")
		req.Header.Set("X-IDE-Name", name)
		req.Header.Set("X-IDE-Type", name)
		req.Header.Set("X-IDE-Version", c.clientVersion(a))
		req.Header.Set("X-Product", "SaaS")
		return
	}
	req.Header.Set("X-Agent-Purpose", "conversation")
	req.Header.Set("X-IDE-Name", profile.ideTypeName())
	req.Header.Set("X-IDE-Type", profile.ideTypeName())
	req.Header.Set("X-IDE-Version", profile.ideVersion())
	req.Header.Set("X-Product", "SaaS")
}

// injectAgentIntentHeaders 注入官方 CLI 模型请求的 agent 身份头。
// 2026-12-19 官方 CLI 5.13.1/5.12.5 抓包：X-Agent-Intent=craft、X-Agent-Type=main、
// X-Agent-Runtime=local-agent（桌面本地 agent）/other（独立 CLI 默认），
// 5.13.1 另带 X-Agent-Core=agent-cli 与 X-Feature-Module（桌面宿主下为空串、
// 独立 CLI 下为 cli_local）；5.12.5 不带 Core/Feature。桌面 VLM 的
// applyGatewayHeaders 不发送这些头，不能拿它覆盖 CLI 模型请求的基线。
func (c *Client) injectAgentIntentHeaders(req *http.Request, profile officialProfile) {
	req.Header.Set("X-Agent-Intent", "craft")
	req.Header.Set("X-Agent-Type", profile.AgentType)
	req.Header.Set("X-Agent-Runtime", profile.AgentRuntime)
	if profile.AgentCoreSet {
		req.Header.Set("X-Agent-Core", "agent-cli")
	}
	if profile.FeatureSet {
		// Official host 5.13.1 sends the header with an empty value because its
		// IDE identity is WorkBuddy; standalone CLI sends cli_local. Keeping the
		// empty header matters: presence is part of the 5.13.1 shape.
		req.Header.Set("X-Feature-Module", profile.FeatureValue)
	}
}

// injectACPHeaders 注入官方客户端 chat 请求固定携带的 ACP/隐私声明头：
//
//	X-Private-Data:    CN=false / global=true
//	acp-connection-id: <UUIDv7>
//
// X-Private-Data 按域取值（2026-10-29 V5.9.3 抓包 _wb_capture_new 033/039）：
// CN 桌面端发 `false`、global 发 `true`；5.8.x 时代两域都是 `true`（_wb_capture2
// 的 005747_0101 / 005742_0068）。以最新版为准按 realm 分流。
//
// 2026-10-17 双域抓包（_wb_capture2，global 005742_0068 / CN 005747_0101）确认
// 这组头是缺了会被 11128 渠道校验拦下的头组之一（对照实验：裸头 11128
// "request illegal"，补齐官方头组后同一请求返回 "first message is not system
// prompt"——校验是分层的，头组不过关根本到不了 body 校验）。acp-connection-id
// 是 ACP 协议的连接标识，官方每进程一个 UUIDv7；网关按 gateway request 派生
// 稳定值（同一请求的全部尝试/换号共用一个连接 ID，与官方「一次会话连接一个 ID」
// 的语义对齐），不引入跨请求随机性。
//
// acp-connection-id 的取值：优先入站透传（客户端自己带 ACP 连接标识时原样转发），
// 缺省用 X-Gateway-Request-ID（ChatHeaders 已设；每次客户端请求唯一、
// 同请求内全部重试共享），形态为 32 hex——官方是带横线 UUIDv7，acpConnectionID
// 负责重排成官方形态。
func (c *Client) injectACPHeaders(req *http.Request, a *auth.Auth, meta ChatMeta, profile officialProfile) {
	// 官方抓包 CN 5.13.1 为 false、global 5.12.5 为 true；明确标记 private-data
	// 的会话强制 true。桌面宿主 A 主链路 global 可能为 false，但独立 CLI/宿主
	// 抓包均为 true，当前服务端默认形态按抓包与 11128 渠道实验保留该头。
	req.Header.Set("X-Private-Data", profile.PrivateData)
	if meta.PrivateData {
		req.Header.Set("X-Private-Data", "true")
	}
	// x-codebuddy-request / acp-connection-id / acp-session-token 由桌面 ACP 客户端
	// 发给 CLI 本地 ACP server，CLI 的 filterHeaders 再转发到模型请求。只有
	// desktop 形态才构造这组 ACP 宿主头；独立 CLI 基线没有它们。
	if profile.ClientHeaders {
		req.Header.Set("x-codebuddy-request", "1")
		if conn := sanitizeHeaderValue(meta.ACPConnectionID); conn != "" {
			req.Header.Set("acp-connection-id", acpConnectionID(conn))
		}
		if token := sanitizeHeaderValue(meta.ACPSessionToken); token != "" {
			req.Header.Set("acp-session-token", token)
		}
	}
}

// acpConnectionID 把 32 hex 渲染成官方 acp-connection-id 的带横线 UUID 形态。
//
// 官方抓包里该头恒为 8-4-4-4-12（如 01a145a5-ddd6-73b8-b103-f04d4cf5730e）。
// 网关的 GatewayRequestID / NewMessageID 都是无横线 32 hex；直接原样发送会让
// 头的**形态**与官方不同——头组校验若按值格式判断，无横线形态就不过关。
// 这里按标准 UUID 文本形式重排，保持「同一请求全部尝试共享同一个连接 ID」的语义。
func acpConnectionID(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	// 已经带横线的合法 UUID 原样保留（入站透传场景）。
	if len(value) == 36 && value[8] == '-' && value[13] == '-' && value[18] == '-' && value[23] == '-' {
		if uuid := uuidFormatted(strings.ReplaceAll(value, "-", "")); uuid != "" {
			return uuid
		}
	}
	hex32 := value
	if len(hex32) != 32 {
		// 非 32 hex（异常输入）：退回新生成的 32 hex，绝不发形态不符的值。
		hex32 = session.NewMessageID()
	}
	for i := 0; i < len(hex32); i++ {
		c := hex32[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			hex32 = strings.ToLower(session.NewMessageID())
			break
		}
	}
	return hex32[0:8] + "-" + hex32[8:12] + "-" + hex32[12:16] + "-" + hex32[16:20] + "-" + hex32[20:32]
}

// injectSDKFingerprintHeaders 对齐官方 5.13.1/5.12.5 CLI bundle 的 OpenAI SDK 输出。
// 独立 CLI 与桌面宿主启动的 CLI 都带这 7 个头；桌面 VLM main 进程的
// applyGatewayHeaders 不带，但它不是 /v2/chat/completions 的模型请求路径。
// 取值来自 2026-12-19 官方本地抓包（5.13.1/5.12.5 一致）。
func (c *Client) injectSDKFingerprintHeaders(req *http.Request, profile officialProfile) {
	req.Header.Set("x-stainless-arch", officialSDKArch)
	req.Header.Set("x-stainless-lang", officialSDKLanguage)
	req.Header.Set("x-stainless-os", officialSDKOS)
	req.Header.Set("x-stainless-package-version", officialSDKPackageVersion)
	req.Header.Set("x-stainless-retry-count", officialSDKRetryCount)
	req.Header.Set("x-stainless-runtime", officialSDKRuntime)
	req.Header.Set("x-stainless-runtime-version", officialSDKRuntimeVersion)
	if profile.AppCompat {
		req.Header.Set("X-Stainless-Timeout", "1200")
	}
}

// injectClientIdentityHeaders 模拟桌面宿主通过 CODEBUDDY_CUSTOM_HEADERS 注入的
// X-Client-* 头。独立 CLI 形态不发送这组头。
func (c *Client) injectClientIdentityHeaders(req *http.Request, profile officialProfile) {
	if !profile.ClientHeaders {
		return
	}
	req.Header.Set("X-Client-Version", profile.AppVersion)
	req.Header.Set("X-Client-Platform", "windows")
	req.Header.Set("X-Client-Product", profile.ClientProduct)
}

// injectClientIP 在 PassthroughIP 开启时把 clientIP 参数透传给上游。
// 三个等价头（X-Forwarded-For/X-Real-IP/X-Client-IP）一并设，与桌面端透传一致。
// 按**参数传递**而非读共享字段：避免并发请求交叉污染对方 IP（issue：ClientIP 竞态）。
func (c *Client) injectClientIP(req *http.Request, clientIP string) {
	if c == nil || !c.PassthroughIP || clientIP == "" {
		return
	}
	req.Header.Set("X-Forwarded-For", clientIP)
	req.Header.Set("X-Real-IP", clientIP)
	req.Header.Set("X-Client-IP", clientIP)
}

// ExtractClientIP 从入站请求提取客户端 IP 首段（X-Forwarded-For 首段，回落 X-Real-IP）。
// 供 handler 在 PassthroughIP 开启时按请求取值后传入 ChatStream（chat 路径专属，不跨请求）。
// 取不到返回空串（handler 据此跳过透传）。
func ExtractClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		for i := 0; i < len(xff); i++ {
			// 取逗号前首段并 trim 空白。
			if xff[i] == ',' {
				return strings.TrimSpace(xff[:i])
			}
		}
		return strings.TrimSpace(xff)
	}
	if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); real != "" {
		return real
	}
	return ""
}

// BillingHeaders billing 接口请求头。
// UA 语义（对齐官方白名单头组，application-manifest.js:27590-27601）：
//  1. 显式配置 c.UserAgent 优先（用户自定义值，全路径生效）；
//  2. 未配且归属名非 SaaS（含默认 WorkBuddy）→ 单段 `WorkBuddy/<clientVersion>`
//     （官方 banner/check-in 显式覆写 UA 的形态，不带 CLI 段）；
//  3. 显式 client_name="SaaS" → 不设置（Go 客户端自带默认 UA，还原旧行为）。
func (c *Client) BillingHeaders(req *http.Request, a *auth.Auth) {
	a = a.Snapshot()
	req.Header.Set("Authorization", "Bearer "+a.AccessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	c.injectCodeBuddyRequest(req)
	// Accept-Language 按 realm 切（D5）：billing 域未走 CommonHeaders，单独注入。
	req.Header.Set("Accept-Language", acceptLanguageFor(a))
	if c != nil && c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	} else if ua := c.billingUA(a); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if a.UID != "" {
		req.Header.Set("X-User-Id", a.UID)
	}
	if a.EnterpriseID != "" {
		req.Header.Set("X-Enterprise-Id", a.EnterpriseID)
		req.Header.Set("X-Tenant-Id", a.EnterpriseID)
	}
	if a.Domain != "" {
		req.Header.Set("X-Domain", a.Domain)
	}
	// 设备风控头：billing 域（report/travel/balance/checkin）同样注入（见 resolveDeviceToken）。
	c.injectDeviceToken(req, a)
}

// RefreshHeaders refresh 端点专属头（X-Refresh-Token 只允许出现在这里）。
func (c *Client) RefreshHeaders(req *http.Request, a *auth.Auth) {
	a = a.Snapshot()
	c.CommonHeaders(req, a)
	req.Header.Set("X-Refresh-Token", a.RefreshToken)
	if a.EnterpriseID != "" {
		req.Header.Set("X-Enterprise-Id", a.EnterpriseID)
	}
	// X-Auth-Refresh-Source 对齐官方客户端 refresh 渠道标识 "plugin"（D3）。
	req.Header.Set("X-Auth-Refresh-Source", "plugin")
}
