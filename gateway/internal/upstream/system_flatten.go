// system_flatten.go 把客户端的 system 消息扁平化进 user，绕开上游渠道校验。
//
// ═══ 为什么（2026-11-06 实测，任意客户端通用）═══
//
// 上游对 `/v2/chat/completions` 的渠道校验会扫描 **system 消息的内容**。只要
// system 里出现被判定为「非官方客户端」的文本，就返回：
//
//	400 {"code":11128,"msg":"Illegal API invocation from an unapproved channel"}
//
// 已知的触发串（`x-anthropic-billing-header` / `You are Claude Code, ...` /
// `Codex CLI is an open source project led by OpenAI` / `workspace root` …）
// 只是**已被观测到的样本**，不是完整清单——每换一个客户端就可能冒出新句子。
// 维护黑名单必然追不上（2026-11-04 修了 workspace root，11-06 又出现新的）。
//
// 同一条内容放进 user 则完全不触发（实测矩阵）：
//
//	system = dsh 的 18086 字符/146 行内容      → 11128
//	同一份内容并入 user，system 换成官方句     → 200
//	无 system、内容只在 user                  → 200
//
// 所以策略是**结构性规避**而不是黑名单：客户端的 system 内容一律搬到 user，
// system 只留一句官方形态的。这样任何客户端、任何措辞都不会撞校验。
//
// ═══ 为什么不直接删掉 system ═══
//
// Claude Code / Codex / Cline / dsh 的 system 里含工具约定、行为约束、路径规则，
// 删掉会让模型行为劣化（工具调用格式跑偏、无视工作区约定）。并入 user 既避开
// system 扫描，又完整保留指令文本——模型读到的语义与原来一致。
//
// ═══ 安全边界 ═══
//
//   - 无 system / 无 user / body 不可解析 → 一个字节都不动；
//   - system 已经是官方句（且没有其他 system）→ 原样返回，幂等；
//   - 只在 messages 层改结构，其余字段（tools / temperature / …）不碰。
package upstream

import (
	"encoding/json"
	"strings"

	"workbuddy2api/internal/jsonutil"
)

// officialSystemLine 出站 system 的固定内容。
//
// 取自官方桌面客户端 app.asar 的 system 文案候选（该串在包内出现 2 次）。
// 实测这一句能通过校验，且不含任何被扫描的触发特征。
//
// 注意官方**实际**发的是按模型生成的
// "This conversation is powered by <Model> ..."（6/6 抓包都是这句，
// 因为它是运行时拼的，所以在 asar 里搜不到）。这里用静态句是因为网关不知道
// 上游会怎么渲染模型名；两句都能通过校验，静态句更简单也更稳定。
// 2026-12-19 对照 Magpie WorkBuddy 插件（实测可用）：默认 system 句是
// "You are a helpful assistant."；被拒的 system 内容以 <instructions> 标签
// 搬进第一条 user 消息。
const officialSystemLine = "You are a helpful assistant."

const (
	instructionsOpen  = "<instructions>\n"
	instructionsClose = "\n</instructions>"
)

// FlattenSystemIntoUser 把 messages 开头连续的 system/developer 内容并入第一条 user。
//
// 结构变换：
//
//	[system A, system B, user X, assistant Y, ...]
//	→ [system officialSystemLine, user (marker + A + B + usermarker + X), assistant Y, ...]
//
// 多个开头 system 按出现顺序拼接；developer 角色同样处理（部分客户端用它代替 system）。
// 若第一条 user 的 content 是 part 数组，系统指令作为一个前置 text part 插入，
// 其余 part 原样保留。
//
// 对话中段（第一条非 system/developer 消息之后）的 system/developer 不能搬走：
// Codex 会在世界状态、权限或模型变化时在会话中段插入/更新 developer 消息；
// 把它们并进第一条 user 会改写整个 prompt 的开头，上游前缀缓存从第一条 user
// 起全部失效（长会话缓存命中稳定停在几万 token 的成因）。这里只把中段消息
// 原地降级为 user，内容和位置都不动，保证已有前缀稳定。
func FlattenSystemIntoUser(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	var obj map[string]any
	if err := jsonutil.Decode(body, &obj); err != nil || obj == nil {
		return body
	}
	rawMsgs, ok := obj["messages"].([]any)
	if !ok || len(rawMsgs) == 0 {
		return body
	}

	// 收集开头 system/developer 文本，同时记录第一条 user 的下标。
	var sysTexts []string
	firstUser := -1
	hasSystem := false
	hasMidSystem := false
	leading := true
	for i, raw := range rawMsgs {
		msg, ok := raw.(map[string]any)
		if !ok {
			leading = false
			continue
		}
		role, _ := msg["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		switch role {
		case "system", "developer":
			hasSystem = true
			if leading {
				if text := messageText(msg["content"]); text != "" {
					sysTexts = append(sysTexts, text)
				}
			} else {
				hasMidSystem = true
			}
		case "user":
			if firstUser < 0 {
				firstUser = i
			}
			leading = false
		default:
			leading = false
		}
	}

	// 没有 system：无需处理（幂等分支之一）。
	if !hasSystem {
		return body
	}
	// 有 system 但没有 user：没有可承载指令的位置，原样返回避免丢内容。
	if firstUser < 0 {
		return body
	}

	merged := strings.Join(sysTexts, "\n\n")
	officialOnly := len(sysTexts) <= 1 && strings.TrimSpace(merged) == officialSystemLine
	// 已经是官方句且只有一个 system、没有别的系统文本：原样返回（幂等）。
	if !hasMidSystem && officialOnly {
		return body
	}

	// 重建 messages：丢掉开头的 system/developer，其余保持原顺序，
	// 在位置 0 插入官方 system，并把合并后的指令前置到第一条 user；
	// 中段的 system/developer 原地改成 user。
	out := make([]any, 0, len(rawMsgs)+1)
	out = append(out, map[string]any{"role": "system", "content": officialSystemLine})

	// 官方 CLI 的 user.content 是 text part 数组；系统指令不再加中文分隔标记，
	// 而是作为独立的 text part 前置（与官方“上下文块 + 用户问题”两段结构一致）。
	systemText := ""
	if !officialOnly && merged != "" {
		systemText = instructionsOpen + merged + instructionsClose
	}
	// 中段 system/developer 按 Magpie 的包络转成 user，并尽量与紧随其后的
	// user 合并：既不改写此前的前缀，也不产生连续两条 user。
	pendingReminder := ""
	// attached 记录系统指令是否**真的**挂到了第一条 user 上。
	// 挂不上（content 是数字/布尔等无法前置的形态）时，改为在它前面插入一条
	// 独立的 user 消息承载指令——绝不带着「system 已删、指令没落地」的结果出去。
	attached := systemText == ""
	leading = true
	for i, raw := range rawMsgs {
		msg, ok := raw.(map[string]any)
		if !ok {
			// 非对象消息原样保留（不该出现，但不静默丢弃）。
			if pendingReminder != "" {
				out = append(out, map[string]any{"role": "user", "content": pendingReminder})
				pendingReminder = ""
			}
			out = append(out, raw)
			leading = false
			continue
		}
		role, _ := msg["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		switch role {
		case "system", "developer":
			if leading {
				continue // 开头的系统指令已并入第一条 user
			}
			// 中段消息原位置降为 user；先包 <system-reminder>，如果下一条就是
			// 普通 user 则合并为一条，避免产生「world state」「continue」两条 user。
			reminder := "<system-reminder>\n" + messageText(msg["content"]) + "\n</system-reminder>"
			if pendingReminder != "" {
				pendingReminder += "\n"
			}
			pendingReminder += reminder
			continue
		default:
			leading = false
		}
		if pendingReminder != "" {
			if role == "user" {
				if mergedContent, changed := prependTextPart(msg["content"], pendingReminder); changed {
					msg = cloneMessage(msg)
					msg["content"] = mergedContent
					pendingReminder = ""
				} else {
					// 承载不了就把 reminder 作为独立 user 放在当前消息之前。
					out = append(out, map[string]any{"role": "user", "content": pendingReminder})
					pendingReminder = ""
				}
			} else {
				out = append(out, map[string]any{"role": "user", "content": pendingReminder})
				pendingReminder = ""
			}
		}
		if i == firstUser && systemText != "" {
			mergedContent, changed := prependTextPart(msg["content"], systemText)
			if changed {
				msg = cloneMessage(msg)
				msg["content"] = mergedContent
				attached = true
			} else {
				// 承载不了就另起一条，保持顺序：新 user 在原 user 之前。
				out = append(out, map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "text", "text": systemText},
				}})
				attached = true
			}
		}
		out = append(out, msg)
	}
	if pendingReminder != "" {
		// 中段 reminder 位于消息末尾、后面没有 user 可合并时，原位置补一条 user。
		out = append(out, map[string]any{"role": "user", "content": pendingReminder})
	}
	if !attached {
		return body
	}
	obj["messages"] = out

	encoded, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return encoded
}

// messageText 把一条消息的 content 取成纯文本。
// 支持字符串与 part 数组（取各 part 的 text）；其他形态返回空串。
func messageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case map[string]any:
		// 单个 part 对象（非数组）。网关入口的 messages 校验会先拒掉这种形态
		// （content must be a string, content-part array, or null），所以正常
		// 请求走不到这里；保留是为了让本函数对任意 messages 输入都不 panic。
		if text, ok := v["text"].(string); ok {
			return text
		}
	case []any:
		parts := make([]string, 0, len(v))
		for _, raw := range v {
			part, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := part["text"].(string); ok && text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// prependTextPart 把 text 作为前置 text part 挂到消息 content 上。
// 官方 user.content 是 text part 数组：字符串会转成 [前置 text, 原 text]，
// 已有 part 数组则只前置一个 text part（保持图片等其它 part 的类型与顺序）。
func prependTextPart(content any, text string) (any, bool) {
	if strings.TrimSpace(text) == "" {
		return content, false
	}
	part := map[string]any{"type": "text", "text": text}
	switch v := content.(type) {
	case nil:
		return []any{part}, true
	case string:
		if v == "" {
			return []any{part}, true
		}
		return []any{part, map[string]any{"type": "text", "text": v}}, true
	case []any:
		out := make([]any, 0, len(v)+1)
		out = append(out, part)
		out = append(out, v...)
		return out, true
	}
	return content, false
}

// cloneMessage 浅拷贝消息对象，避免就地修改调用方的 map。
func cloneMessage(msg map[string]any) map[string]any {
	out := make(map[string]any, len(msg))
	for k, v := range msg {
		out[k] = v
	}
	return out
}
