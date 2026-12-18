package pool

import (
	"strings"
	"time"
)

// DefaultAccountFaultQuarantine 是账号级 11140 后该 realm+model 的默认熔断时长。
// 该值只保护账号池不被连续送死，不代表上游封禁一定会在到期前解除；到期后
// 新请求会再次探测，若仍命中 11140 会立即重新熔断。
const DefaultAccountFaultQuarantine = 30 * time.Minute

type accountFaultQuarantineEntry struct {
	until  time.Time
	reason string
}

func accountFaultModelKey(realm, model string) string {
	return strings.ToLower(strings.TrimSpace(realm)) + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

// QuarantineRealmModel 记录一次账号级 11140，并暂停该 realm+model 的选号。
// 同一 key 已有更晚的到期时间时保留较晚者。返回生效的到期时间。
func (p *Pool) QuarantineRealmModel(realm, model, reason string, d time.Duration) time.Time {
	if p == nil || strings.TrimSpace(model) == "" {
		return time.Time{}
	}
	if d <= 0 {
		d = DefaultAccountFaultQuarantine
	}
	now := time.Now()
	until := now.Add(d)
	key := accountFaultModelKey(realm, model)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.accountFaultQuarantine == nil {
		p.accountFaultQuarantine = map[string]accountFaultQuarantineEntry{}
	}
	if cur, ok := p.accountFaultQuarantine[key]; ok && cur.until.After(until) {
		until = cur.until
	} else {
		p.accountFaultQuarantine[key] = accountFaultQuarantineEntry{until: until, reason: reason}
	}
	return until
}

// RealmModelQuarantined 返回该 realm+model 是否处于账号级故障熔断中，以及剩余时间。
func (p *Pool) RealmModelQuarantined(realm, model string) (time.Duration, string, bool) {
	if p == nil || strings.TrimSpace(model) == "" {
		return 0, "", false
	}
	key := accountFaultModelKey(realm, model)
	p.mu.RLock()
	entry, ok := p.accountFaultQuarantine[key]
	p.mu.RUnlock()
	if !ok {
		return 0, "", false
	}
	remaining := time.Until(entry.until)
	if remaining <= 0 {
		p.mu.Lock()
		if cur, still := p.accountFaultQuarantine[key]; still && !time.Now().Before(cur.until) {
			delete(p.accountFaultQuarantine, key)
		}
		p.mu.Unlock()
		return 0, "", false
	}
	return remaining, entry.reason, true
}

// ClearRealmModelQuarantine 由明确的人工/测试动作清除该 realm+model 的熔断。
func (p *Pool) ClearRealmModelQuarantine(realm, model string) {
	if p == nil {
		return
	}
	key := accountFaultModelKey(realm, model)
	p.mu.Lock()
	delete(p.accountFaultQuarantine, key)
	p.mu.Unlock()
}
