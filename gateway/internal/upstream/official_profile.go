// official_profile.go 统一描述发往 WorkBuddy chat 端的官方客户端形态。
//
// 2026-12-19 以本机官方 CLI 5.13.1（CN，CLI 2.185.0）与 5.12.5（global，
// CLI 2.181.0）抓包为基线，并以 Magpie opencode-workbuddy-auth 0.2.76 的
// 实测可用形态作为默认 App 形态：WorkBuddy UA、X-IDE=WorkBuddy、
// X-Agent-Runtime=local-agent、X-Private-Data=true，不发 X-Client-*/ACP/
// X-Agent-Core/X-Feature-Module/baggage/trace；presentation=cli 保留独立 CLI
// 抓包形态，presentation=desktop 保留桌面宿主形态（需外部 device_token）。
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
	AppCompat     bool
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
	platform := "WorkBuddy"
	if p.Global {
		// 国际版桌面 CLI（Magpie WorkBuddy 插件实测工作形态）第二段是 workbuddy-ai。
		platform = "workbuddy-ai"
	}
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
	// 默认对齐 Magpie WorkBuddy 插件实测可用的桌面 CLI 请求形态：
	// UA 以 WorkBuddy/<app> 开头、X-IDE 为 WorkBuddy、X-Agent-Runtime=local-agent、
	// X-Private-Data=true，不发 X-Client-*/ACP/Core/Feature/baggage/trace。
	// presentation 可选 app（默认）、cli（独立 CLI 抓包）、desktop（桌面宿主，
	// 需要同设备 X-Device-Token）。
	presentation := "app"
	if c != nil && strings.TrimSpace(c.Presentation) != "" {
		presentation = strings.ToLower(strings.TrimSpace(c.Presentation))
	}
	if presentation != "desktop" && presentation != "cli" {
		presentation = "app"
	}
	isApp := presentation == "app"
	desktop := presentation == "desktop"
	cli := c.cliVersionForRealm(global)
	app := c.clientVersionForRealm(global)
	// Features introduced with the current CLI line. 5.13.1/CLI 2.185.0 sends
	// Agent-Core/Feature-Module/baggage; global 5.12.5/CLI 2.181.0 does not.
	features := versionAtLeast(cli, "2.185.0")
	// Magpie 插件固定 true；独立 CLI 抓包 CN=false、global=true；桌面主链路两域 false。
	privateData := "false"
	if isApp {
		privateData = "true"
	} else if global && (presentation != "desktop") {
		privateData = "true"
	}
	standalone := presentation == "cli"
	featureSet := features && !global && !isApp
	featureValue := ""
	if standalone {
		featureValue = "cli_local"
	} else if desktop {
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
	baggage := false
	if !isApp {
		baggage = !standalone || !global
	}
	p := officialProfile{
		Presentation:  presentation,
		Standalone:    standalone,
		AppCompat:     isApp,
		Global:        global,
		AppVersion:    app,
		CLIVersion:    cli,
		AgentType:     "main",
		AgentRuntime:  agentRuntime,
		AgentCoreSet:  features && !global && !isApp,
		FeatureSet:    featureSet,
		FeatureValue:  featureValue,
		Baggage:       baggage,
		PrivateData:   privateData,
		ClientHeaders: desktop,
		ClientProduct: "WorkBuddy",
		GrowthEvent:   (isApp && global) || desktop,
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
