// device.go — Trae 出站设备指纹。
//
// Trae2api-cn 用全局随机值 + 9074 风控时按账号轮换（_CHECKIN_DEVICE_IDS）。
// 网关侧按 UID 派生稳定哈希：同一账号跨请求/重启恒同值（等价于 Trae2api-cn 的
// "首次随机后固定"），且无需可变状态。
//
// 9074 的设备号轮换已实现（2026-10-11）：签到侧用 checkinDeviceIDGen(uid, gen)
// 按代数派生，命中 9074 时由 scheduler 把代数 +1 重试一次。实测同一账号同一 JWT，
// 第 0 代 9074、第 1 代立刻 success——该信号是设备维度而非账号维度。
package trae

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// deviceID 从 (uid, purpose) 派生一个稳定指纹值。
//
// 这里的 32 位 hex 值只用于 x-request-id；Trae CN 聊天/签到要求的
// 15 位 device 与 64 位 hex machine 由 traeCNDeviceID / traeCNMachineID 生成。
func deviceID(uid, purpose string) string {
	sum := sha256.Sum256([]byte("trae-device:" + purpose + ":" + uid))
	return hex.EncodeToString(sum[:16])
}

// traeCNDeviceID 返回 Trae CN 客户端的设备号形态：15 位纯数字（首位非 0）。
//
// 2026-12-11 上游实测（magpie-community/plugins#2354）：Trae CN 模型网关
// 拒绝插件旧的 16 位 device / 32 位 hex machine，返回业务码 4011（文案却是
// “requests have exceeded the rate limit”）。用同一份账号凭据、仅把设备头换成
// 客户端的 15 位 device / 64 位 hex machine，llm_utils_chat 立刻恢复 200。
//
// 网关按 UID 稳定派生：同一账号跨请求 / 重启不变，不同账号互不相同。
// 该值同时用于聊天头与签到头，保证两边看到的是同一台“设备”。
func traeCNDeviceID(uid string) string {
	sum := sha256.Sum256([]byte("trae-device:device:" + uid))
	var value uint64
	for i := 0; i < 16 && i < len(sum); i++ {
		value = value*256 + uint64(sum[i])
	}
	// 10^14..10^15-1：15 位且首位必然非 0。
	return fmt.Sprintf("%d", 100000000000000+value%900000000000000)
}

// traeCNMachineID 返回 Trae CN 客户端的机器码形态：64 位小写 hex（32 字节）。
func traeCNMachineID(uid string) string {
	sum := sha256.Sum256([]byte("trae-device:machine:" + uid))
	return hex.EncodeToString(sum[:])
}
