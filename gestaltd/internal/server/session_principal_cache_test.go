package server_test

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
	"github.com/valon-technologies/gestalt/server/core/catalog"
	coretesting "github.com/valon-technologies/gestalt/server/core/testing"
	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
)

const (
	cachedSessionToken     = "cached-browser-session-token"
	cachedSessionRequests  = 5
	cachedSessionCacheTTL  = time.Minute
	cachedSessionOperation = "/api/v1/example/browser"
)

func TestSessionPrincipalCacheResolvesBrowserSessionOncePerTTL(t *testing.T) {
	t.Parallel()

	var introspections atomic.Int64
	auth := &coretesting.StubAuthProvider{
		N: "test",
		TokenFn: func(context.Context, *core.TokenRequest) (*core.TokenResponse, error) {
			return &core.TokenResponse{AccessToken: cachedSessionToken, TokenType: "Bearer", ExpiresIn: 3600, GrantID: "grant"}, nil
		},
		IntrospectFn: func(_ context.Context, req *core.IntrospectRequest) (*core.IntrospectResponse, error) {
			introspections.Add(1)
			if req == nil || req.Token != cachedSessionToken {
				return &core.IntrospectResponse{Active: false}, nil
			}
			return &core.IntrospectResponse{Active: true, Subject: "user:cached-session-user"}, nil
		},
	}
	browser := catalog.APIExposureBrowserSession
	provider := &coretesting.StubIntegration{
		N:        "example",
		ConnMode: core.ConnectionModeNone,
		CatalogVal: &catalog.Catalog{Operations: []catalog.CatalogOperation{
			{ID: "browser", Method: http.MethodPost, API: &browser},
		}},
		ExecuteFn: func(context.Context, string, map[string]any, string) (*core.OperationResult, error) {
			return &core.OperationResult{Status: http.StatusOK, Body: []byte("ok")}, nil
		},
	}
	ts := newTestServer(t, func(cfg *server.Config) {
		cfg.Auth = auth
		cfg.Providers = testutil.NewProviderRegistry(t, provider)
		cfg.SessionPrincipalCacheTTL = cachedSessionCacheTTL
	})
	sessionCookie := signInBrowserSession(t, ts.URL)

	invoke := func(cookieValue, bearer string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+cachedSessionOperation, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if cookieValue != "" {
			req.AddCookie(&http.Cookie{Name: "session_token", Value: cookieValue})
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	before := introspections.Load()
	for range cachedSessionRequests {
		if status := invoke(sessionCookie.Value, ""); status != http.StatusOK {
			t.Fatalf("browser session status = %d, want %d", status, http.StatusOK)
		}
	}
	if got := introspections.Load() - before; got != 1 {
		t.Fatalf("browser session introspections = %d over %d requests, want 1", got, cachedSessionRequests)
	}

	before = introspections.Load()
	for range cachedSessionRequests {
		invoke("", cachedSessionToken)
	}
	if got := introspections.Load() - before; got != cachedSessionRequests {
		t.Fatalf("bearer introspections = %d over %d requests, want %d so bearer tokens are never cached", got, cachedSessionRequests, cachedSessionRequests)
	}
}

// signInBrowserSession completes the browser login flow, the only way to mint a
// sealed session cookie.
func signInBrowserSession(t *testing.T, baseURL string) *http.Cookie {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("create cookie jar: %v", err)
	}
	client := &http.Client{Jar: jar}
	loginStart, err := client.Post(baseURL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"state":"test-state"}`))
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	_ = loginStart.Body.Close()
	callback, err := client.Get(baseURL + "/api/v1/auth/login/callback?code=good-code&state=test-state")
	if err != nil {
		t.Fatalf("login callback: %v", err)
	}
	defer func() { _ = callback.Body.Close() }()
	if callback.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(callback.Body)
		t.Fatalf("login callback status = %d, want %d: %s", callback.StatusCode, http.StatusOK, body)
	}
	for _, cookie := range callback.Cookies() {
		if cookie.Name == "session_token" {
			return cookie
		}
	}
	t.Fatal("login callback did not issue a session cookie")
	return nil
}
