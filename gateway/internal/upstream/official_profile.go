// official_profile.go 统一描述发往 WorkBuddy chat 端的官方客户端形态。
//
// 2026-12-19 以本机官方 CLI 5.13.1（CN，CLI 2.185.0）与 5.12.5（global，
// CLI 2.181.0）的真实模型请求抓包为基线：独立 CLI 与桌面宿主启动的 CLI 在
// 客户端身份头/UA/IDE 上不同，但模型请求的 agent、会话 ID、body 字段相同。
// 容器内没有桌面端 Turing Shield，也没有桌面宿主的 X-Client-* 注入环境，故
// 默认选择能完整复现的独立 CLI 形态；如需桌面宿主形态可显式配置 presentation=desktop
// （此时仍需外部提供 device_token 才能完全对齐桌面客户端）。
package upstream

import (
	"strconv"
	"strings"

	"workbuddy2api/internal/auth"
)

const (
	officialSDKArch           = "x64"
	officialSDKLanguage       = "js"
	officialSDKOS             = "Windows"
	officialSDKPackageVersion = "7.39.0"
	officialSDKRuntime        = "node"
	// 官方桌面以 Electron-as-Node 启动 CLI；两版实测 process.version 为 v22.21.1。
	// 本地抓包的 v24.15.0 是宿主机 node 的版本，不代表真实官方客户端。
	officialSDKRuntimeVersion = "v22.21.1"
	officialSDKRetryCount     = "0"
)

type officialProfile struct {
	Presentation  string
	Standalone    bool
	Global        bool
	AppVersion    string
	CLIVersion    string
	AgentType     string
	AgentRuntime  string
	AgentCoreSet  bool
	FeatureSet    bool
	FeatureValue  string
	Baggage       bool
	PrivateData   string
	ClientHeaders bool
	ClientProduct string
	GrowthEvent   bool
}

func (p officialProfile) userAgent(a *auth.Auth) string {
	if p.Standalone {
		platform := "WorkBuddy"
		if p.Global {
			platform = "workbuddy-ai"
		}
		return "CLI/" + p.CLIVersion + " " + platform + "/" + p.CLIVersion
	}
	// 桌面主链路（harness）两域 UA 第二段都是 WorkBuddy；global 的
	// workbuddy-ai 第二段只出现在独立 CLI / sidecar 抓包。
	platform := "WorkBuddy"
	return "WorkBuddy/" + p.AppVersion + " " + platform + "/" + p.AppVersion + " CLI/" + p.CLIVersion
}

// officialUserAgent honors an explicit client UA override, otherwise returns
// the selected official presentation. Used only by the chat path; other
// billing/model-list requests keep their existing UA.
func (c *Client) officialUserAgent(a *auth.Auth, p officialProfile) string {
	if c != nil && c.UserAgent != "" {
		return c.UserAgent
	}
	return p.userAgent(a)
}

func (p officialProfile) ideTypeName() string {
	if p.Standalone {
		return "CLI"
	}
	return "WorkBuddy"
}

func (p officialProfile) ideVersion() string {
	if p.Standalone {
		return p.CLIVersion
	}
	return p.AppVersion
}

// officialProfileFor returns the upstream chat profile for this client/account.
// The profile affects only chat model requests; billing/checkin/model-list paths
// keep their existing desktop-oriented headers.
func (c *Client) officialProfileFor(a *auth.Auth) officialProfile {
	global := a != nil && a.IsGlobal()
	return c.officialProfileForRealm(global)
}

func (c *Client) officialProfileForRealm(global bool) officialProfile {
	// 默认对齐独立 CLI（headless）：账号由 cmd/login 的 platform=CLI 设备授权
	// 流程签发，官方模型请求同链路不带 X-Client-*/ACP/growthEvent/Turing token。
	// 桌面宿主形态会携带 X-Device-Token 等宿主头，只有显式配置 presentation=desktop
	// 且宿主提供同设备 token 时才使用；空值/未知值一律回 CLI，避免“声称桌面
	// 客户端却缺少设备 token”这种高风险组合（2026-12-19 生产热更新后默认 desktop
	// 导致新一波 11140）。
	presentation := "cli"
	if c != nil && strings.TrimSpace(c.Presentation) != "" {
		presentation = strings.ToLower(strings.TrimSpace(c.Presentation))
	}
	if presentation != "desktop" {
		presentation = "cli"
	}
	cli := c.cliVersionForRealm(global)
	app := c.clientVersionForRealm(global)
	// Features introduced with the current CLI line. 5.13.1/CLI 2.185.0 sends
	// Agent-Core/Feature-Module/baggage; global 5.12.5/CLI 2.181.0 does not.
	features := versionAtLeast(cli, "2.185.0")
	// 独立 CLI 抓包：CN=false、global=true；桌面主链路（harness）两域默认 false。
	privateData := "false"
	if global && (presentation != "desktop") {
		privateData = "true"
	}
	standalone := presentation == "cli"
	featureSet := features && !global
	featureValue := "cli_local"
	if !standalone {
		// 桌面 renderer 普通本地会话的 telemetryClientInfo.featureModule。
		featureValue = "local-task"
	}
	// 2026-12-19 主机等价环境实测：两版本两形态的 X-Agent-Runtime 默认都是
	// other；只有桌面本地 transport 在 prompt meta 里写入 local-agent 时才变。
	agentRuntime := "other"
	if !standalone {
		agentRuntime = "local-agent"
	}
	// 裸 CLI 只有 CN 5.13.1 发 baggage；global 5.12.5 裸 CLI 没有，桌面宿主
	// 才补。桌面宿主两域都发。
	baggage := !standalone || !global
	p := officialProfile{
		Presentation:  presentation,
		Standalone:    standalone,
		Global:        global,
		AppVersion:    app,
		CLIVersion:    cli,
		AgentType:     "main",
		AgentRuntime:  agentRuntime,
		AgentCoreSet:  features && !global,
		FeatureSet:    featureSet,
		FeatureValue:  featureValue,
		Baggage:       baggage,
		PrivateData:   privateData,
		ClientHeaders: !standalone,
		ClientProduct: "WorkBuddy",
		GrowthEvent:   !standalone,
	}
	if global {
		p.ClientProduct = "workbuddy-ai"
	}
	return p
}

// versionAtLeast compares dotted numeric versions; non-numeric suffixes stop
// the comparison at that component. Unknown shapes never satisfy the minimum,
// so an unrecognized CLI version falls back to the conservative old-client
// feature set rather than inventing newer official fields.
func versionAtLeast(current, minimum string) bool {
	a, okA := parseVersion(current)
	b, okB := parseVersion(minimum)
	if !okA || !okB {
		return false
	}
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func parseVersion(v string) ([]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(v)), "v")
	if v == "" {
		return nil, false
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		i := 0
		for i < len(part) && part[i] >= '0' && part[i] <= '9' {
			i++
		}
		if i == 0 {
			if len(out) == 0 {
				return nil, false
			}
			break
		}
		n, err := strconv.Atoi(part[:i])
		if err != nil {
			return nil, false
		}
		out = append(out, n)
		if i < len(part) {
			break
		}
	}
	return out, len(out) > 0
}
