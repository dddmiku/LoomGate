// official_fields.go 补齐已观察的官方 chat 请求中调用方未提供的顶层字段。
// ═══ 更新日志 ═══
// 2026-11-14：growthEvent 输入长度按官方 UTF-16 文本口径计算，排除平台 system 和图片。
// 2026-11-14：区分抓包样本与源码条件分支，不将样本缺字段推成全客户端不存在。
//
// ═══ 为什么需要（2026-11-04）═══
//
// 6 份官方抓包（5.8.3 / 5.8.4 / 5.9.3，CN + AI 两域）逐份解析，顶层键集合逐字相同：
//
//	model, messages, tools, temperature, max_tokens, stream, stream_options,
//	reasoning_effort, verbosity, extra_vars, reasoning_summary
//
// 补齐前的网关典型出站字段为：
//
//	max_tokens, messages, model, prompt_cache_key, reasoning_effort,
//	store, stream, stream_options, thinking, tools
//
// 相比样本，补齐前少了 temperature / verbosity / reasoning_summary / extra_vars 四个。
// 所查 6 份抓包未见 prompt_cache_key / thinking，不代表客户端全源码没有这些字段。
// 已读官方源码存在 DeepSeek 条件注入 thinking 的分支（codebuddy-lite-wb.mjs:1016），
// 因此不能仅据抓包缺字段就删除这些功能字段。
//
// 历史单变量回放中，删掉额外三个字段仍被拒（见 workspace_root_test.go），
// 不能仅据字段集合认定 11128 根因。补齐缩小样本中观察到的形态差异；
// 是否改变上游拒绝概率需另行实测。
//
// 反向证据（不该擅自删的）：`thinking` 是 DeepSeek 思维链开关，删掉会改变模型行为；
// `prompt_cache_key` 在历史特定前缀实验中带来约 17× 费用下降，并非当前所有请求的保证。
// 两者均有既有功能用途，不能仅据样本缺失删除。
package upstream

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"workbuddy2api/internal/jsonutil"
	"workbuddy2api/internal/session"
)

// 已观察样本的取值（6/6 一致，见文件头），不代表所有模型配置或未来版本。
const (
	// officialTemperature 所查样本为 1。客户端不给 temperature 时才补，
	// 调用方显式指定（含 0）一律尊重——0 是合法且有意义的值。
	officialTemperature = 1.0
	// officialVerbosity 所查样本为 "high"。
	officialVerbosity = "high"
	// officialReasoningSummary 所查样本为 "auto"。
	officialReasoningSummary = "auto"
)

// ApplyOfficialChatFields 按 2026-12-19 官方 CLI 5.13.1/5.12.5 抓包补齐/清理
// 顶层字段。它现在承担四件事：
//  1. 去掉官方 chat 从不发送的提示缓存/会话元数据（prompt_cache_key、metadata、
//     conversation_id/conversationId、client_metadata）；
//  2. 补官方必发的 cache_retention、temperature，以及 reasoning 模型的
//     verbosity/reasoning_summary（只在调用方/thinking 路径已带 reasoning_effort 时）；
//  3. 重建完整 official extra_vars：harnessMetadata（schemaVersion/harnessVersion/
//     stepIndex/contextWindowId/agent.depth）、桌面宿主的 growthEvent（id 用会话 ID，
//     不是每请求随机 ID），以及仅尾部 user 请求才有的 initiator/interactionType；
//  4. 在当前尾部 user 消息上补 agent:"cli" 与 conversationRequestId。
//
// body 不可解析时原样返回。已有显式 temperature/verbosity/cache_retention 保留；
// extra_vars 整个替换为官方形状，因为历史实现的 growthEvent/initiator 半成品
// 本身就是本次要消除的不一致。
func ApplyOfficialChatFields(body []byte, modelName string, inputLength int, profile officialProfile, meta ChatMeta) []byte {
	if len(body) == 0 {
		return body
	}
	var obj map[string]any
	if err := jsonutil.Decode(body, &obj); err != nil || obj == nil {
		return body
	}
	changed := false
	// 官方语义元数据只走 HTTP 头；发到 Chat 顶层会让请求同时携带两套
	// 互不一致的会话标识。会话粘性已在 handler 解析原始 body 时完成。
	for _, key := range []string{"prompt_cache_key", "metadata", "conversation_id", "conversationId", "client_metadata"} {
		if _, ok := obj[key]; ok {
			delete(obj, key)
			changed = true
		}
	}
	// AppCompat（Magpie WorkBuddy 插件实测形态）只保留客户端原有的聊天参数，
	// 不额外补官方 CLI 抓包里的 temperature/verbosity/reasoning_summary/
	// cache_retention/harnessMetadata；global 只补插件同样发送的 growthEvent。
	if !profile.AppCompat {
		// temperature：所查样本为 1。只判「键不存在」，不判值——显式 0 必须保留。
		if _, ok := obj["temperature"]; !ok {
			obj["temperature"] = officialTemperature
			changed = true
		}
		// 5.12.5/5.13.1 对 supportsReasoning 的模型（本任务目标 deepseek-v4.1-flash）
		// 才带 reasoning_effort/verbosity/reasoning_summary；非 reasoning 模型不带后两项。
		if _, ok := obj["reasoning_effort"]; ok {
			if _, ok := obj["verbosity"]; !ok {
				obj["verbosity"] = officialVerbosity
				changed = true
			}
			if _, ok := obj["reasoning_summary"]; !ok {
				obj["reasoning_summary"] = officialReasoningSummary
				changed = true
			}
		}
		if _, ok := obj["cache_retention"]; !ok {
			obj["cache_retention"] = "long"
			changed = true
		}
	}

	// The complete official extra_vars object is rebuilt below regardless of
	// what a previous/other client put there. compute trailing-user and step
	// metadata from the final message list.
	convReqID := strings.TrimSpace(meta.ConversationRequestID)
	if !session.IsUUIDv7(convReqID) {
		convReqID = session.NewMessageID()
	}
	conversationID := strings.TrimSpace(meta.ConversationID)
	stepIndex := 0
	trailingUser := false
	if messages, ok := obj["messages"].([]any); ok && len(messages) > 0 {
		stepIndex = officialStepIndex(messages)
		if first, ok := messages[len(messages)-1].(map[string]any); ok {
			role, _ := first["role"].(string)
			trailingUser = role == "user"
		}
		// 当前 turn 的 user 消息带 agent / conversationRequestId（仅 CLI 抓包
		// 形态；AppCompat 插件形态不发这两个消息级字段）。
		for i := len(messages) - 1; !profile.AppCompat && i >= 0; i-- {
			message, ok := messages[i].(map[string]any)
			if !ok {
				continue
			}
			role, _ := message["role"].(string)
			if role != "user" {
				continue
			}
			if v, _ := message["agent"].(string); v == "" {
				message["agent"] = "cli"
				changed = true
			}
			if v, _ := message["conversationRequestId"].(string); v == "" {
				message["conversationRequestId"] = convReqID
				changed = true
			}
			break
		}
	} else if !profile.AppCompat {
		// No messages: still emit the official extra_vars object so a malformed
		// body is not silently made half-official.
		changed = true
	}

	model, _ := obj["model"].(string)
	if model == "" {
		model = modelName
	}
	if profile.AppCompat {
		// WorkBuddy AI 的插件形态会在 extra_vars 里补 growthEvent + initiator，
		// 保留调用方已有字段；中国版插件不碰 extra_vars。
		if profile.GrowthEvent {
			extraVars := map[string]any{}
			if existing, ok := obj["extra_vars"].(map[string]any); ok {
				for k, v := range existing {
					extraVars[k] = v
				}
			}
			eventID := conversationID
			if eventID == "" {
				eventID = randomUUIDv4()
			}
			extraVars["growthEvent"] = buildGrowthEventWithID(model, inputLength, eventID)
			if v, ok := extraVars["initiator"]; !ok || v == nil {
				extraVars["initiator"] = "user"
			}
			obj["extra_vars"] = extraVars
			changed = true
		}
	} else {
		contextWindowID := harnessContextWindowID(conversationID, convReqID)
		extraVars := map[string]any{
			"harnessMetadata": buildHarnessMetadata(profile.CLIVersion, stepIndex, contextWindowID, 0),
		}
		if profile.GrowthEvent {
			eventID := conversationID
			if eventID == "" {
				eventID = randomUUIDv4()
			}
			extraVars["growthEvent"] = buildGrowthEventWithID(model, inputLength, eventID)
		}
		if trailingUser {
			extraVars["initiator"] = "user"
			extraVars["interactionType"] = "prompt"
		}
		obj["extra_vars"] = extraVars
		changed = true
	}

	if !changed {
		return body
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// officialStepIndex counts assistant turns after the last user message in the
// final chat history. The official harnessMetadata resets to 0 on each new
// user request and increments for tool-loop continuity (0,1,2,...).
func officialStepIndex(messages []any) int {
	step := 0
	for i := len(messages) - 1; i >= 0; i-- {
		message, ok := messages[i].(map[string]any)
		if !ok {
			continue
		}
		role, _ := message["role"].(string)
		if role == "user" {
			break
		}
		if role == "assistant" {
			step++
		}
	}
	return step
}

// buildHarnessMetadata returns the JSON string official extra_vars embeds.
func buildHarnessMetadata(harnessVersion string, stepIndex int, contextWindowID string, depth int) string {
	payload := map[string]any{
		"schemaVersion":   1,
		"harnessVersion":  harnessVersion,
		"stepIndex":       stepIndex,
		"contextWindowId": contextWindowID,
		"agent":           map[string]any{"depth": depth},
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// harnessContextWindowID derives a stable UUID for one conversation's context
// window. It is deliberately distinct from X-Conversation-ID (the official
// capture has a separate contextWindowId) but stable across turns of the same
// conversation.
func harnessContextWindowID(conversationID, conversationRequestID string) string {
	seed := strings.TrimSpace(conversationID)
	if seed == "" {
		seed = strings.TrimSpace(conversationRequestID)
	}
	if seed == "" {
		return randomUUIDv4()
	}
	sum := sha256.Sum256([]byte("wb2a-harness-context:" + seed))
	var b [16]byte
	copy(b[:], sum[:16])
	// 官方 contextWindowId 是 UUIDv7：前 48 位取会话/轮次 ID 自带的毫秒时间戳，
	// 其余位由会话种子确定；这样格式与官方一致，又保持同一会话内稳定。
	plain := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(seed)), "-", "")
	if len(plain) == 32 && plain[12] == '7' {
		if stamp, err := hex.DecodeString(plain[:12]); err == nil && len(stamp) == 6 {
			copy(b[:6], stamp)
		}
	}
	b[6] = (b[6] & 0x0F) | 0x70
	b[8] = (b[8] & 0x3F) | 0x80
	raw := hex.EncodeToString(b[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32]
}

// buildGrowthEventWithID is the official desktop-host growthEvent shape. The
// event id is the session/conversation id, not a fresh per-request id (the
// previous synthetic random id was itself a detectable inconsistency).
func buildGrowthEventWithID(model string, inputLength int, eventID string) string {
	if eventID == "" {
		eventID = randomUUIDv4()
	}
	extra := map[string]any{
		"requestModelId":   model,
		"requestModelName": displayModelName(model),
		"mode":             "craft",
		"command":          "",
	}
	if inputLength >= 0 {
		extra["inputLength"] = inputLength
	}
	payload := []any{map[string]any{
		"eventCode": "chat_request_send",
		"id":        eventID,
		"extra":     extra,
	}}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// buildGrowthEvent kept for existing diagnostics/tests; it creates a fresh
// standalone UUID. The request path uses buildGrowthEventWithID(session id).
func buildGrowthEvent(model string, inputLength int) string {
	return buildGrowthEventWithID(model, inputLength, randomUUIDv4())
}

// officialInputLength 对齐官方 TelemetryUtils.getInputLengthFromItem 的文本长度。
// 必须在 FlattenSystemIntoUser 前取值，平台 system 不是用户输入；图片 URL、
// base64 和工具调用结构也不属于 text。复用 payload 已解码的对象，不增加解码开销。
func officialInputLength(obj map[string]any) int {
	if obj == nil {
		return -1
	}
	messages, ok := obj["messages"].([]any)
	if !ok {
		return -1
	}
	length := 0
	addText := func(text string) {
		for _, r := range text {
			length++
			if r > 0xffff {
				length++
			}
		}
	}
	for _, raw := range messages {
		message, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := message["role"].(string)
		if role == "system" || role == "developer" {
			continue
		}
		switch content := message["content"].(type) {
		case string:
			addText(content)
		case []any:
			for _, rawPart := range content {
				if part, ok := rawPart.(map[string]any); ok {
					if text, ok := part["text"].(string); ok {
						addText(text)
					}
				}
			}
		}
	}
	return length
}

// displayModelName 把模型 id 转成官方 growthEvent 里的展示名。
//
// "deepseek-v4.1-flash" -> "DeepSeek-V4.1-Flash"
//
// 首段遵循已知品牌大小写（DeepSeek / GLM / HY），未知品牌才退化为首字母大写；
// 其余段若以字母开头则首字母大写（v4.1 -> V4.1、flash -> Flash）。
// 纯数字段原样保留。
//
// 为什么需要品牌表：`deepseek` 首字母大写得 "Deepseek"，而官方抓包里是
// "DeepSeek"（033）/"Deepseek"（039）两种混用——它只是展示字段，但按品牌表
// 写更接近真实形态，也避免拼错已知品牌。
func displayModelName(model string) string {
	if model == "" {
		return ""
	}
	parts := strings.Split(model, "-")
	// 首段品牌大小写：先精确匹配，再按前缀匹配（hy3 -> HY3、deepseek-v4.1 已由
	// 精确分支处理）。按前缀从长到短试，避免 "h" 这类短键先命中。
	if brand, ok := modelBrandCase[strings.ToLower(parts[0])]; ok {
		parts[0] = brand
	} else if brand, rest, ok := prefixBrandCase(parts[0]); ok {
		parts[0] = brand + rest
	} else if parts[0] != "" {
		parts[0] = strings.ToUpper(parts[0][:1]) + parts[0][1:]
	}
	for i := 1; i < len(parts); i++ {
		part := parts[i]
		if part == "" {
			continue
		}
		// 后续段：字母开头才大写首字母（v4.1 -> V4.1，数字开头原样）
		if c := part[0]; (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, "-")
}

// modelBrandCase 已知模型系列的官方大小写写法。
var modelBrandCase = map[string]string{
	"deepseek": "DeepSeek",
	"glm":      "GLM",
	"hy":       "HY",
	"kimi":     "Kimi",
	"minimax":  "MiniMax",
	"mimo":     "MiMo",
	"step":     "Step",
}

// prefixBrandCase 处理「品牌名后直接跟型号」的写法（hy3 -> HY3、kimi2 -> Kimi2）。
// 按品牌名长度降序尝试，避免短品牌先命中；无匹配返回 ok=false。
func prefixBrandCase(segment string) (brand, rest string, ok bool) {
	lowered := strings.ToLower(segment)
	best := ""
	for key := range modelBrandCase {
		if strings.HasPrefix(lowered, key) && len(key) > len(best) && len(lowered) > len(key) {
			// 品牌名后面必须是数字或非字母，否则 "hymnal" 会被当成 HY 品牌。
			next := lowered[len(key)]
			if (next >= '0' && next <= '9') || next == '.' {
				best = key
			}
		}
	}
	if best == "" {
		return "", "", false
	}
	return modelBrandCase[best], segment[len(best):], true
}

// randomUUIDv4 生成带横线的 UUIDv4（官方 growthEvent 的 id 形态）。
// 失败时回落时间戳派生的 hex，保证字段非空——这个 id 只作展示/去重，
// 不承载任何鉴权语义。
func randomUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 极端情况：用纳秒时间戳填满，形态仍是 32 hex。
		ns := time.Now().UnixNano()
		for i := 0; i < 8; i++ {
			b[i] = byte(ns >> (8 * i))
			b[8+i] = byte(ns >> (8 * (7 - i)))
		}
	}
	b[6] = (b[6] & 0x0F) | 0x40 // 版本 4
	b[8] = (b[8] & 0x3F) | 0x80 // 变体 RFC 4122
	raw := hex.EncodeToString(b[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32]
}
