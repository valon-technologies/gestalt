package principal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// maxSessionCacheEntries bounds memory when many distinct sessions are active.
// When full, expired entries are swept; if none have expired the new entry is
// not cached, so the cache degrades to uncached resolution rather than growing.
const maxSessionCacheEntries = 10000

type sessionCacheEntry struct {
	principal Principal
	expiresAt time.Time
}

// sessionCache holds principals resolved from browser session tokens for a
// short TTL. A page load fetches dozens of authenticated static assets with the
// same session cookie; without the cache each one introspects the token and
// looks up userinfo through the identity provider.
type sessionCache struct {
	ttl     time.Duration
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]sessionCacheEntry
	flight  singleflight.Group
}

func newSessionCache(ttl time.Duration, now func() time.Time) *sessionCache {
	return &sessionCache{ttl: ttl, now: now, entries: make(map[string]sessionCacheEntry)}
}

// resolve returns a copy of the cached principal for token, or calls load once
// for all concurrent callers with the same token. Only successful resolutions
// are cached; errors and inactive tokens are always re-checked.
func (c *sessionCache) resolve(ctx context.Context, token string, load func(context.Context) (*Principal, error)) (*Principal, error) {
	key := sessionCacheKey(token)
	if p, ok := c.get(key); ok {
		return p, nil
	}
	v, err, _ := c.flight.Do(key, func() (any, error) {
		if p, ok := c.get(key); ok {
			return p, nil
		}
		// Detach from the first caller's cancellation so one aborted request
		// does not fail every request sharing this load.
		p, err := load(context.WithoutCancel(ctx))
		if err != nil || p == nil {
			return p, err
		}
		c.put(key, p)
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	p, _ := v.(*Principal)
	return clonePrincipal(p), nil
}

func (c *sessionCache) get(key string) (*Principal, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !c.now().Before(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return clonePrincipal(&entry.principal), true
}

func (c *sessionCache) put(key string, p *Principal) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxSessionCacheEntries {
		for k := range c.entries {
			if !now.Before(c.entries[k].expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxSessionCacheEntries {
			return
		}
	}
	c.entries[key] = sessionCacheEntry{principal: *clonePrincipal(p), expiresAt: now.Add(c.ttl)}
}

func sessionCacheKey(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func clonePrincipal(p *Principal) *Principal {
	if p == nil {
		return nil
	}
	clone := *p
	if p.Identity != nil {
		identity := *p.Identity
		clone.Identity = &identity
	}
	clone.Scopes = append([]string(nil), p.Scopes...)
	clone.Audience = append([]string(nil), p.Audience...)
	return &clone
}
