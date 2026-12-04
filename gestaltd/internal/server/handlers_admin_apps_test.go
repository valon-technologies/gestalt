package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/valon-technologies/gestalt/server/core"
	coretesting "github.com/valon-technologies/gestalt/server/core/testing"
	"github.com/valon-technologies/gestalt/server/internal/config"
	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
)

// TestAdminAppsListsAppsWithoutUIOrGrants: an API-only app with no app-level
// grant is hidden from /api/v1/apps but must appear in the platform-admin
// roster. Catalog-hidden apps stay out.
func TestAdminAppsListsAppsWithoutUIOrGrants(t *testing.T) {
	t.Parallel()

	rootDir := t.TempDir()
	writeTestUIAsset(t, filepath.Join(rootDir, "index.html"), "<html>home</html>")
	authz := &serverTestAuthorizationProvider{}
	ts := newTestServer(t, func(cfg *server.Config) {
		cfg.Authorization = authz
		cfg.Services = testutil.NewStubServices(t)
		cfg.Providers = testutil.NewProviderRegistry(t,
			&coretesting.StubIntegration{N: "gmail", DN: "Gmail", ConnMode: core.ConnectionModeNone},
			&coretesting.StubIntegration{N: "home", DN: "Home", ConnMode: core.ConnectionModeNone},
		)
		cfg.AppDefs = map[string]*config.ProviderEntry{
			"gmail": {},
			"home": {
				Static:             &config.AppStaticConfig{Mount: "/", CatalogHidden: true},
				ResolvedStaticRoot: rootDir,
			},
		}
	})
	testutil.CloseOnCleanup(t, ts)

	resp, err := http.Get(ts.URL + "/admin/api/v1/apps")
	if err != nil {
		t.Fatalf("GET admin apps: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	var rows []struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		Loaded      bool   `json:"loaded"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "gmail" || rows[0].DisplayName != "Gmail" || !rows[0].Loaded {
		t.Fatalf("rows = %#v, want only loaded gmail", rows)
	}
}
