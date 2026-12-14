package trae

import (
	"regexp"
	"testing"

	"workbuddy2api/internal/auth"
)

// 2026-12-11 上游实测：Trae CN 模型网关拒收旧的 16 位 / 32-hex 设备形态，
// 返回业务码 4011；同一账号换成客户端形态后立即 200。这里锁定聊天头与签到头
// 都使用 15 位 device_id（首位非 0）与 64 位 hex machine_id，且按账号稳定。
func TestTraeCNHeadersUseClientDeviceShape(t *testing.T) {
	a := &auth.Auth{UID: "1467216630920908", Domain: "https://api.trae.com.cn"}
	h := BuildHeaders(a)
	device := h.Get("x-device-id")
	machine := h.Get("x-machine-id")
	if !regexp.MustCompile(`^[1-9][0-9]{14}$`).MatchString(device) {
		t.Fatalf("x-device-id=%q，应为 15 位纯数字且首位非 0", device)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(machine) {
		t.Fatalf("x-machine-id=%q，应为 64 位小写 hex", machine)
	}
	if again := BuildHeaders(a).Get("x-device-id"); again != device {
		t.Fatalf("同一账号的设备号必须稳定：%q vs %q", device, again)
	}
	other := BuildHeaders(&auth.Auth{UID: "2081842786229369", Domain: "https://api.trae.com.cn"})
	if other.Get("x-device-id") == device {
		t.Fatal("不同账号不应共用同一个设备号")
	}
	if checkinDeviceID(a.UID) != device {
		t.Fatalf("签到设备应复用聊天设备：%q vs %q", checkinDeviceID(a.UID), device)
	}
}
