package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

type bodyLimitContextKey struct{}

// Each request takes one limit snapshot before decompression. A settings write
// changes subsequent requests, including every protocol and provider adapter.
func (h *Handler) bodyLimit(r *http.Request) int64 {
	if n, ok := r.Context().Value(bodyLimitContextKey{}).(int64); ok {
		return n
	}
	return h.maxBodyBytes.Load()
}
func (h *Handler) snapshotBodyLimit(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), bodyLimitContextKey{}, h.maxBodyBytes.Load()))
}
func (h *Handler) requestBodyLimit(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var body struct {
			MaxBodyMB *int `json:"max_body_mb"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF || body.MaxBodyMB == nil || *body.MaxBodyMB < 1 || *body.MaxBodyMB > 256 {
			_ = writeJSON(w, 400, map[string]any{"ok": false, "error": "invalid_request", "message": "请求体上限必须为 1–256 MB 的整数。"})
			return
		}
		if h.cfg.MaxBodyFromEnv {
			_ = writeJSON(w, 409, map[string]any{"ok": false, "error": "body_limit_environment_override", "message": "WB2A_MAX_BODY_MB 正在覆盖配置，请修改启动环境并重启网关。"})
			return
		}
		h.maxBodyBytes.Store(int64(*body.MaxBodyMB) << 20)
	}
	var override any
	if h.cfg.MaxBodyFromEnv {
		override = h.cfg.MaxBodyBytes >> 20
	}
	_ = writeJSON(w, 200, map[string]any{"ok": true, "effective_mb": h.maxBodyBytes.Load() >> 20, "environment_mb": override})
}
