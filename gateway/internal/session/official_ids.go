// official_ids.go 生成官方 CLI 形态的会话/轮次身份。
//
// 官方 CLI 5.13.1/5.12.5 的约束：
//   - X-Conversation-ID：会话级，带横线 UUIDv7，跨轮稳定；
//   - X-Conversation-Request-ID：每个 user request 新生成的小写 32 hex UUIDv7，
//     同一 user request 内的 tool call/重试复用；
//   - X-Request-ID / X-Conversation-Message-ID：每条模型请求（每条头部/消息）新生成，
//     32 hex UUIDv7，两头同值。
//
// 本文件只负责会话/轮次稳定的身份缓存；消息级 ID 仍由 NewMessageID 生成。
// 网关内部仍以 ScopeKey(stickyKey) 做账号粘性与调用方隔离，但发往上游的身份
// 不直接使用哈希值：随机 UUIDv7 更接近官方且不会把内部门禁/账号键泄露到 wire。
package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

const (
	officialConversationIDTTL = 24 * time.Hour
	officialTurnIDTTL         = 6 * time.Hour
	officialIDCacheMax        = 50000
	officialIDCacheSweep      = 5 * time.Minute
)

type officialIDEntry struct {
	id      string
	expires time.Time
}

type officialIDCache struct {
	mu        sync.Mutex
	entries   map[string]officialIDEntry
	lastSweep time.Time
	ttl       time.Duration
}

var (
	conversationIDCache  = &officialIDCache{entries: map[string]officialIDEntry{}, ttl: officialConversationIDTTL}
	turnRequestIDCache   = &officialIDCache{entries: map[string]officialIDEntry{}, ttl: officialTurnIDTTL}
	acpConnectionCache   = &officialIDCache{entries: map[string]officialIDEntry{}, ttl: officialConversationIDTTL}
	acpSessionTokenCache = &officialIDCache{entries: map[string]officialIDEntry{}, ttl: officialConversationIDTTL}
)

// cacheKeyForKey bounds a caller/session key before it is used as a map key.
// The handler normally passes a 32-hex ScopeKey value; this also covers direct
// callers and keeps an arbitrarily long client key from occupying memory.
func cacheKeyForKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) <= 256 {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (c *officialIDCache) get(key string, gen func() string) string {
	if key == "" {
		return gen()
	}
	key = cacheKeyForKey(key)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastSweep.IsZero() || now.Sub(c.lastSweep) >= officialIDCacheSweep {
		for k, entry := range c.entries {
			if now.After(entry.expires) {
				delete(c.entries, k)
			}
		}
		c.lastSweep = now
	}
	if len(c.entries) >= officialIDCacheMax {
		// Keep the cache bounded without an O(n) scan on every call once it
		// is full. Dropping a batch of arbitrary entries only forgets old
		// turn/conversation mappings; the next call gets a fresh UUIDv7.
		drop := officialIDCacheMax / 10
		for k := range c.entries {
			delete(c.entries, k)
			drop--
			if drop <= 0 {
				break
			}
		}
	}
	if entry, ok := c.entries[key]; ok && now.Before(entry.expires) {
		return entry.id
	}
	id := gen()
	c.entries[key] = officialIDEntry{id: id, expires: now.Add(c.ttl)}
	return id
}

// ConversationIDForKey returns a stable hyphenated UUIDv7 for one scoped
// conversation key. 2026-12-19 official-capture run output:
// session_id=01a28a3e-c886-7c04-b42d-09cf6bd681dd (UUIDv7 with hyphens),
// while conversation-request/message ids are the unhyphenated form. Empty
// keys get a fresh ID because there is no stable conversation to key it to.
func ConversationIDForKey(key string) string {
	return conversationIDCache.get(key, NewUUIDv7Hyphenated)
}

// TurnRequestIDForTurnKey returns one lowercase 32-hex UUIDv7 per user turn.
// The same turn key (the last user message) reuses it across tool calls and
// retries; a new user message produces a new turn key and therefore a new ID.
func TurnRequestIDForTurnKey(turnKey string) string {
	return turnRequestIDCache.get(turnKey, NewMessageID)
}

// NewUUIDv7Hyphenated is NewMessageID rendered in the official
// X-Conversation-ID form (8-4-4-4-12, lowercase).
func NewUUIDv7Hyphenated() string {
	raw := NewMessageID()
	if len(raw) != 32 {
		return raw
	}
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32]
}

// NewUUIDv4Hyphenated generates the session/ACP-id form used by the official
// CLI's X-Conversation-ID and ACP connection ids (version 4, dashed).
func NewUUIDv4Hyphenated() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Extremely unlikely; fall back to a time-derived v7 and then set the
		// v4 bits so callers still get a valid dashed UUID.
		raw := NewMessageID()
		for i := 0; i < 16; i++ {
			b[i] = hexPairByte(raw[i*2], raw[i*2+1])
		}
	}
	b[6] = (b[6] & 0x0F) | 0x40
	b[8] = (b[8] & 0x3F) | 0x80
	raw := hex.EncodeToString(b[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32]
}

func hexPairByte(hi, lo byte) byte {
	toNibble := func(c byte) byte {
		switch {
		case c >= '0' && c <= '9':
			return c - '0'
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10
		default:
			return 0
		}
	}
	return toNibble(hi)<<4 | toNibble(lo)
}

// ACPConnectionIDForKey returns a stable UUIDv7 for the ACP connection that
// the desktop host would forward into the CLI's model requests. The gateway
// must not regenerate it on retries.
func ACPConnectionIDForKey(key string) string {
	return acpConnectionCache.get(key, NewUUIDv7Hyphenated)
}

// ACPSessionTokenForKey returns a stable random 32-byte base64url token in
// the shape the official ACP client injects. It is never logged.
func ACPSessionTokenForKey(key string) string {
	return acpSessionTokenCache.get(key, func() string {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			// Keep the shape valid even if the OS RNG fails; this is a
			// per-session placeholder, not an authentication secret.
			return base64.RawURLEncoding.EncodeToString([]byte(NewMessageID() + NewMessageID()))
		}
		return base64.RawURLEncoding.EncodeToString(b)
	})
}

// IsUUIDv7 reports whether s is the official lowercase 32-hex UUIDv7 form.
// Regex-equivalent: ^[0-9a-f]{12}7[0-9a-f]{3}[89ab][0-9a-f]{15}$.
func IsUUIDv7(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return s[12] == '7' && (s[16] == '8' || s[16] == '9' || s[16] == 'a' || s[16] == 'b')
}

// ResetOfficialIDCachesForTest clears the process-wide identity caches.
// It exists only for tests that need deterministic isolation between cases.
func ResetOfficialIDCachesForTest() {
	conversationIDCache.mu.Lock()
	conversationIDCache.entries = map[string]officialIDEntry{}
	conversationIDCache.lastSweep = time.Time{}
	conversationIDCache.mu.Unlock()
	turnRequestIDCache.mu.Lock()
	turnRequestIDCache.entries = map[string]officialIDEntry{}
	turnRequestIDCache.lastSweep = time.Time{}
	turnRequestIDCache.mu.Unlock()
	acpConnectionCache.mu.Lock()
	acpConnectionCache.entries = map[string]officialIDEntry{}
	acpConnectionCache.lastSweep = time.Time{}
	acpConnectionCache.mu.Unlock()
	acpSessionTokenCache.mu.Lock()
	acpSessionTokenCache.entries = map[string]officialIDEntry{}
	acpSessionTokenCache.lastSweep = time.Time{}
	acpSessionTokenCache.mu.Unlock()
}
