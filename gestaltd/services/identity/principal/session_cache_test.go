package principal

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
	coretesting "github.com/valon-technologies/gestalt/server/core/testing"
)

const (
	sessionCacheTestToken   = "session-token"
	sessionCacheTestSubject = "user:user-1"
	sessionCacheTestEmail   = "user@example.com"
	sessionCacheTestTTL     = 30 * time.Second
	sessionCacheTestBurst   = 50
)

type countingIdentityProvider struct {
	*coretesting.StubAuthProvider
	introspections atomic.Int64
	userInfos      atomic.Int64
}

func newCountingIdentityProvider(active *atomic.Bool) *countingIdentityProvider {
	p := &countingIdentityProvider{}
	p.StubAuthProvider = &coretesting.StubAuthProvider{
		IntrospectFn: func(context.Context, *core.IntrospectRequest) (*core.IntrospectResponse, error) {
			p.introspections.Add(1)
			return &core.IntrospectResponse{Active: active.Load(), Subject: sessionCacheTestSubject, Scope: "openid email"}, nil
		},
		UserInfoFn: func(context.Context, *core.UserInfoRequest) (*core.UserInfoResponse, error) {
			p.userInfos.Add(1)
			return &core.UserInfoResponse{SubjectID: sessionCacheTestSubject, Email: sessionCacheTestEmail}, nil
		},
	}
	return p
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newCachedResolver(auth core.IdentityProvider, clock *fakeClock) *Resolver {
	r := NewResolver(auth)
	r.sessions = newSessionCache(sessionCacheTestTTL, clock.Now)
	return r
}

func activeFlag(active bool) *atomic.Bool {
	flag := &atomic.Bool{}
	flag.Store(active)
	return flag
}

func TestResolveSessionTokenCollapsesConcurrentPageLoadIntoOneProviderLookup(t *testing.T) {
	t.Parallel()

	auth := newCountingIdentityProvider(activeFlag(true))
	resolver := newCachedResolver(auth, &fakeClock{now: time.Unix(0, 0)})

	var wg sync.WaitGroup
	errs := make(chan error, sessionCacheTestBurst)
	for range sessionCacheTestBurst {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken)
			if err != nil {
				errs <- err
				return
			}
			if p.Identity == nil || p.Identity.Email != sessionCacheTestEmail {
				errs <- errors.New("resolved principal is missing the userinfo email")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	if got := auth.introspections.Load(); got != 1 {
		t.Fatalf("introspections = %d, want 1 for a burst of %d requests", got, sessionCacheTestBurst)
	}
	if got := auth.userInfos.Load(); got != 1 {
		t.Fatalf("userinfo lookups = %d, want 1 for a burst of %d requests", got, sessionCacheTestBurst)
	}
}

func TestResolveSessionTokenRechecksProviderAfterTTL(t *testing.T) {
	t.Parallel()

	active := activeFlag(true)
	auth := newCountingIdentityProvider(active)
	clock := &fakeClock{now: time.Unix(0, 0)}
	resolver := newCachedResolver(auth, clock)

	if _, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken); err != nil {
		t.Fatalf("first ResolveSessionToken() error = %v", err)
	}
	active.Store(false)

	clock.Advance(sessionCacheTestTTL - time.Second)
	if _, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken); err != nil {
		t.Fatalf("ResolveSessionToken() within TTL error = %v, want cached principal", err)
	}

	clock.Advance(time.Second)
	if _, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("ResolveSessionToken() after TTL error = %v, want ErrInvalidToken once the session ended", err)
	}
	if got := auth.introspections.Load(); got != 2 {
		t.Fatalf("introspections = %d, want 2", got)
	}
}

func TestResolveSessionTokenDoesNotCacheInactiveOrFailedResolution(t *testing.T) {
	t.Parallel()

	active := activeFlag(false)
	auth := newCountingIdentityProvider(active)
	resolver := newCachedResolver(auth, &fakeClock{now: time.Unix(0, 0)})

	if _, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("ResolveSessionToken() for inactive session error = %v, want ErrInvalidToken", err)
	}

	active.Store(true)
	if _, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken); err != nil {
		t.Fatalf("ResolveSessionToken() after sign-in error = %v, want a fresh lookup to succeed", err)
	}
	if got := auth.introspections.Load(); got != 2 {
		t.Fatalf("introspections = %d, want 2", got)
	}
}

func TestResolveTokenIsNeverCached(t *testing.T) {
	t.Parallel()

	auth := newCountingIdentityProvider(activeFlag(true))
	resolver := newCachedResolver(auth, &fakeClock{now: time.Unix(0, 0)})

	for range 3 {
		if _, err := resolver.ResolveToken(context.Background(), sessionCacheTestToken); err != nil {
			t.Fatalf("ResolveToken() error = %v", err)
		}
	}
	if got := auth.introspections.Load(); got != 3 {
		t.Fatalf("introspections = %d, want 3 so revoked bearer and API tokens stop working immediately", got)
	}
}

func TestResolveSessionTokenReturnsIndependentCopies(t *testing.T) {
	t.Parallel()

	auth := newCountingIdentityProvider(activeFlag(true))
	resolver := newCachedResolver(auth, &fakeClock{now: time.Unix(0, 0)})

	first, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken)
	if err != nil {
		t.Fatalf("ResolveSessionToken() error = %v", err)
	}
	first.Source = SourceBrowserSession
	first.Identity.Email = "mutated@example.com"
	first.Scopes[0] = "mutated"

	second, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken)
	if err != nil {
		t.Fatalf("ResolveSessionToken() error = %v", err)
	}
	if second.Source == SourceBrowserSession || second.Identity.Email != sessionCacheTestEmail || second.Scopes[0] == "mutated" {
		t.Fatalf("cached principal changed after a caller mutated its copy: %+v", second)
	}
}

func TestResolveSessionTokenWithoutTTLResolvesEveryTime(t *testing.T) {
	t.Parallel()

	auth := newCountingIdentityProvider(activeFlag(true))
	resolver := NewResolver(auth, WithSessionCacheTTL(0))

	for range 2 {
		if _, err := resolver.ResolveSessionToken(context.Background(), sessionCacheTestToken); err != nil {
			t.Fatalf("ResolveSessionToken() error = %v", err)
		}
	}
	if got := auth.introspections.Load(); got != 2 {
		t.Fatalf("introspections = %d, want 2 when the cache is disabled", got)
	}
}
