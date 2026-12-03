package panel

import (
	"encoding/json"
	"net/http"
)

func (s *Server) requestBodyLimit(w http.ResponseWriter, r *http.Request, body map[string]any) {
	s.lock.Lock()
	defer s.lock.Unlock()
	object, err := readConfigObject(s.opts.ConfigPath)
	if err != nil {
		writeJSON(w, 503, map[string]any{"ok": false, "error": "body_limit_config_unavailable", "message": "请求体配置读取失败，未修改设置。"})
		return
	}
	section := orderedChild(object, "server")
	configured := int64(32)
	if raw, exists := object.Get("server"); exists && raw != nil && section == nil {
		writeJSON(w, 503, map[string]any{"ok": false, "message": "server 配置不是对象，未修改设置。"})
		return
	}
	if section != nil {
		if raw, present := section.Get("max_body_mb"); present {
			n, ok := raw.(json.Number)
			if !ok {
				writeJSON(w, 503, map[string]any{"ok": false, "message": "已保存的请求体上限无效。"})
				return
			}
			configured, err = n.Int64()
			if err != nil || configured <= 0 {
				writeJSON(w, 503, map[string]any{"ok": false, "message": "已保存的请求体上限无效。"})
				return
			}
		}
	}
	code, runtime := s.gateway.Management.Request(r.Context(), http.MethodGet, "/runtime/body-limit", nil)
	effective, ok := bodyLimitInteger(runtime["effective_mb"])
	if code != 200 || runtime["ok"] != true || !ok {
		writeJSON(w, 503, map[string]any{"ok": false, "error": "body_limit_runtime_unavailable", "message": "当前生效上限未读取，未修改设置。"})
		return
	}
	override := runtime["environment_mb"]
	response := map[string]any{"ok": true, "configured_mb": configured, "effective_mb": effective, "environment_mb": override, "min_mb": 1, "max_mb": 256, "recommended_mb": 32}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, response)
		return
	}
	want, valid := bodyLimitInteger(body["max_body_mb"])
	if !valid || want < 1 || want > 256 || len(body) != 1 {
		writeJSON(w, 400, map[string]any{"ok": false, "message": "请求体上限必须为 1–256 MB 的整数。"})
		return
	}
	if override != nil {
		response["ok"] = false
		response["error"] = "body_limit_environment_override"
		response["message"] = "WB2A_MAX_BODY_MB 正在覆盖配置，请修改启动环境并重启网关。"
		writeJSON(w, 409, response)
		return
	}
	if section == nil {
		section = newOrderedObject()
		object.Set("server", section)
	}
	if configured != want {
		section.Set("max_body_mb", want)
		if writeConfigObject(s.opts.ConfigPath, object) != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": "body_limit_save_failed", "message": "配置无法保存，当前生效上限未改变。请检查配置文件是否只读。"})
			return
		}
	}
	response["configured_mb"] = want
	response["saved"] = true
	code, applied := s.gateway.Management.Request(r.Context(), http.MethodPost, "/runtime/body-limit", map[string]any{"max_body_mb": want})
	actual, valid := bodyLimitInteger(applied["effective_mb"])
	if code != 200 || applied["ok"] != true || !valid || actual != want {
		response["effective_mb"] = nil
		response["ok"] = false
		response["applied"] = false
		response["error"] = "body_limit_apply_unconfirmed"
		response["message"] = "配置已保存，当前进程应用结果未确认；请刷新核对，必要时重启网关。"
		writeJSON(w, 503, response)
		return
	}
	response["effective_mb"] = actual
	response["applied"] = true
	response["message"] = "已保存并生效，后续请求使用新的上限。"
	writeJSON(w, 200, response)
}
func bodyLimitInteger(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, e := n.Int64()
		return i, e == nil
	case float64:
		if n >= 1 && n <= 1<<30 && n == float64(int64(n)) {
			return int64(n), true
		}
	case int:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}
