package server_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/valon-technologies/gestalt/server/core"
	"github.com/valon-technologies/gestalt/server/core/catalog"
	coretesting "github.com/valon-technologies/gestalt/server/core/testing"
	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
)

func TestPublicRESTReadOperations(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name, operation, params string
		authenticated           bool
		status                  int
	}{
		{"read", "snapshot", `{"number":42}`, true, http.StatusOK},
		{"browser session", "snapshot", `{"number":42}`, true, http.StatusOK},
		{"no session", "snapshot", `{"number":42}`, false, http.StatusUnauthorized},
		{"write", "mutate", `{"number":42}`, true, http.StatusBadRequest},
		{"invalid params", "snapshot", `[]`, true, http.StatusBadRequest},
		{"injected request fields", "snapshot", `{},"runAs":{"id":"user:other"}`, true, http.StatusBadRequest},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			ts := startPublicRESTServer(t, server.RouteProfilePublic, func(cfg *server.Config) {
				cfg.Providers = testutil.NewProviderRegistry(t, &coretesting.StubIntegration{
					N: "example", ConnMode: core.ConnectionModeNone,
					CatalogVal: &catalog.Catalog{Name: "example", Operations: []catalog.CatalogOperation{
						{ID: "snapshot", Method: "GET", ReadOnly: true},
						{ID: "mutate", Method: "POST"},
					}},
					ExecuteFn: func(_ context.Context, _ string, params map[string]any, _ string) (*core.OperationResult, error) {
						calls++
						if params["number"] != float64(42) {
							t.Errorf("params=%v", params)
						}
						return &core.OperationResult{Status: http.StatusOK, Body: []byte(`{"number":42}`), Headers: map[string][]string{
							"Content-Type": {"application/json"}, "Cache-Control": {"private, max-age=30"},
						}}, nil
					},
				})
			})
			request, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v2/app/example/operations/"+testCase.operation+"?params="+url.QueryEscape(testCase.params), nil)
			if err != nil {
				t.Fatal(err)
			}
			if testCase.name == "browser session" {
				request.AddCookie(&http.Cookie{Name: "session_token", Value: publicRESTTestBearer("example")})
			} else if testCase.authenticated {
				request.Header.Set("Authorization", "Bearer "+publicRESTTestBearer("example"))
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = response.Body.Close() }()
			body, _ := io.ReadAll(response.Body)
			if response.StatusCode != testCase.status {
				t.Fatalf("status=%d body=%s", response.StatusCode, body)
			}
			if testCase.status == http.StatusOK {
				if string(body) != `{"number":42}` || response.Header.Get("Cache-Control") != "private, max-age=30" || calls != 1 {
					t.Fatalf("body=%s cache=%s calls=%d", body, response.Header.Get("Cache-Control"), calls)
				}
			} else if calls != 0 || !strings.Contains(response.Header.Get("Cache-Control"), "no-store") {
				t.Fatalf("rejected request executed or became cacheable: calls=%d headers=%v", calls, response.Header)
			}
		})
	}
}
