// device_token.go X-Device-Token 的文件兜底读取（与桌面端共用状态文件）。
//
// 容器内无桌面端 Turing Shield SDK，无法像 Python fork（xiaofan6ya/converter.py）那样
// 现取 token。这里提供另一条路径：宿主把桌面端生成的 device token 落 /app/data/device_token
// （或任意挂载路径），网关定期读取注入。读取频率限 60 秒一次缓存（官方 Turing
// SDK 约 300 秒刷新，缓存必须短于刷新周期），>8KB 或读失败则忽略
// （优雅降级不注入，不影响主流程）。
package upstream

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

var errDeviceTokenTooLarge = errors.New("device token file too large")

// deviceTokenFile 文件读取缓存 TTL。官方桌面 SDK 默认约 300 秒刷新 token；
// 网关缓存必须短于刷新周期，否则会把已刷新的 token 再推迟最多 5 分钟才读到。
// 60 秒足够减少重复读盘，又不会明显滞后。
const deviceTokenFileTTL = 60 * time.Second

// deviceTokenFileMaxLen token 文件最大字节数。2026-12-19 由本机官方 Turing SDK
// 生成的真实 token 长度为 1222 字节，旧的 1KB 上限会把有效 token 全部拒绝；
// 放宽到 8KB，仍然拒绝明显被误用的超大文件。
const deviceTokenFileMaxLen = 8192

// deviceTokenFileCache 缓存 device token 文件读取结果（path → token+读取时刻）。
type deviceTokenFileEntry struct {
	token   string
	readAt  time.Time
	lastErr error
}

type deviceTokenFileCache struct {
	mu      sync.Mutex
	entries map[string]deviceTokenFileEntry
}

var dtFileCache = &deviceTokenFileCache{entries: map[string]deviceTokenFileEntry{}}

// readDeviceTokenFile 读取并缓存 device token 文件；5 分钟内复用上次结果。
// 返回空串表示无可用 token（文件未配置 / 读失败 / 内容过长 / 空白）。
func readDeviceTokenFile(path string) string {
	if path == "" {
		return ""
	}
	dtFileCache.mu.Lock()
	defer dtFileCache.mu.Unlock()
	if entry, ok := dtFileCache.entries[path]; ok && time.Since(entry.readAt) < deviceTokenFileTTL {
		return entry.token
	}
	tok, err := readTrimmedFile(path, deviceTokenFileMaxLen)
	if err != nil {
		// 读失败：清空该路径缓存 token，避免注入过期/错误的值。
		dtFileCache.entries[path] = deviceTokenFileEntry{readAt: time.Now(), lastErr: err}
		return ""
	}
	dtFileCache.entries[path] = deviceTokenFileEntry{token: tok, readAt: time.Now()}
	return tok
}

// readTrimmedFile 读文件并 trim 首尾空白，超过 maxLen 返回错误（拒绝过长内容）。
func readTrimmedFile(path string, maxLen int) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > int64(maxLen) {
		return "", errDeviceTokenTooLarge
	}
	// #nosec G304 -- 设备令牌文件路径来自管理员配置
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}
