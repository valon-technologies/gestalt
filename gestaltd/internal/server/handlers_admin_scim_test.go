package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
	coretesting "github.com/valon-technologies/gestalt/server/core/testing"
	"github.com/valon-technologies/gestalt/server/internal/config"
	"github.com/valon-technologies/gestalt/server/internal/coredata"
	"github.com/valon-technologies/gestalt/server/internal/scim"
	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
	proto "github.com/valon-technologies/gestalt/server/rpc/protov1/v1"
	"github.com/valon-technologies/gestalt/server/services/identity/principal"
)

func newSCIMAdminTestServer(t *testing.T) (*httptest.Server, *coredata.Services, *scim.Runtime) {
	t.Helper()
	svc := testutil.NewStubServices(t)
	user := seedUserRecord(t, svc, "scim-admin-user", "scim-admin-user@example.test", time.Now())
	runtime := scim.NewRuntime(nil, config.ServerSCIMConfig{})
	authz := &serverTestAuthorizationProvider{
		resourceTypes: []*proto.AuthorizationModelResourceType{{
			Name: "group",
			Relations: []*proto.ModelRelation{{
				Name: "member",
				AllowedTargets: []*proto.ModelAllowedTarget{
					{Kind: &proto.ModelAllowedTarget_SubjectType{SubjectType: "subject"}},
					{Kind: &proto.ModelAllowedTarget_SubjectSetType{SubjectSetType: &proto.SubjectSetType{ResourceType: "group", Relation: "member"}}},
				},
			}},
		}, {
			Name:    "gestalt",
			Actions: []*proto.ModelAction{{Name: "admin", Relations: []string{"admin"}}},
		}},
		relationships: subjectSetGrant(principal.UserSubjectID(user.ID), "admin", "gestalt", "gestalt"),
	}
	ts := newTestServer(t, func(cfg *server.Config) {
		cfg.Auth = coretesting.NamedIntrospectIdentityStub("test", func(_ context.Context, token string) (*core.UserIdentity, error) {
			if token != "session-token" {
				return nil, core.ErrNotFound
			}
			return &core.UserIdentity{Email: user.Email}, nil
		})
		cfg.Services = svc
		cfg.Authorization = authz
		cfg.Admin = server.AdminRouteConfig{AuthorizationPolicy: "gestalt", AuthorizationAction: "admin"}
		cfg.SCIMRuntime = runtime
		cfg.SCIMHandler = runtime
		cfg.StateSecret = []byte("0123456789abcdef0123456789abcdef")
		cfg.SCIMRuntimeWritesEnabled = true
	})
	return ts, svc, runtime
}

func doSCIMAdmin(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "session-token"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("close response: %v", err)
		}
	}()
	payload, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		t.Fatalf("read response: %v", readErr)
	}
	return resp.StatusCode, string(payload)
}

func TestAdminSCIMClientCRUDAndHotReload(t *testing.T) {
	t.Parallel()
	ts, svc, runtime := newSCIMAdminTestServer(t)
	create := `{"id":"rippling","credentials":[{"id":"current","token":"token-one"}],"authoritativeUserDomains":["valon.com"],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true}`
	status, body := doSCIMAdmin(t, http.MethodPost, ts.URL+"/admin/api/v1/scim/clients", create)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d: %s", status, body)
	}
	if strings.Contains(body, "token-one") {
		t.Fatalf("token leaked in response: %s", body)
	}
	saved, err := svc.SCIMConfig.Get(context.Background(), "rippling")
	if err != nil || len(saved.CredentialIDs) != 0 {
		t.Fatalf("saved client unexpectedly retained credential metadata: saved = %#v, err = %v", saved, err)
	}
	secrets, secretErr := svc.SCIMConfig.Secrets(context.Background(), "rippling")
	if secretErr != nil || len(secrets) != 1 || secrets[0].CredentialID != "current" || len(secrets[0].Ciphertext) == 0 {
		t.Fatalf("secrets = %#v, err = %v", secrets, secretErr)
	}
	if strings.Contains(string(secrets[0].Ciphertext), "token-one") {
		t.Fatal("SCIM credential ciphertext contains plaintext")
	}
	if runtime.Service() == nil || !runtime.Service().Enabled() {
		t.Fatal("runtime service was not enabled after create")
	}
	if _, ok := runtime.Service().ClientForToken("token-one"); !ok {
		t.Fatal("new token is not active")
	}
	patch := `{"credentials":[{"id":"current","token":"token-two"}],"authoritativeUserDomains":["valon.com"],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true,"revision":1}`
	status, body = doSCIMAdmin(t, http.MethodPatch, ts.URL+"/admin/api/v1/scim/clients/rippling", patch)
	if status != http.StatusOK {
		t.Fatalf("patch status = %d: %s", status, body)
	}
	if _, ok := runtime.Service().ClientForToken("token-one"); ok {
		t.Fatal("old token remains active")
	}
	if _, ok := runtime.Service().ClientForToken("token-two"); !ok {
		t.Fatal("new token is not active")
	}
	status, body = doSCIMAdmin(t, http.MethodDelete, ts.URL+"/admin/api/v1/scim/clients/rippling", "")
	if status != http.StatusOK {
		t.Fatalf("delete status = %d: %s", status, body)
	}
	if _, ok := runtime.Service().ClientForToken("token-two"); ok {
		t.Fatal("disabled client token remains active")
	}
	if _, err := svc.SCIMConfig.Get(context.Background(), "rippling"); err != nil {
		t.Fatalf("disabled client was deleted: %v", err)
	}
}

func TestAdminSCIMValidationAndConflict(t *testing.T) {
	t.Parallel()
	ts, _, _ := newSCIMAdminTestServer(t)
	create := `{"id":"rippling","credentials":[{"id":"current","token":"token-one"}],"authoritativeUserDomains":["valon.com"],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true}`
	status, body := doSCIMAdmin(t, http.MethodPost, ts.URL+"/admin/api/v1/scim/clients", create)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d: %s", status, body)
	}
	bad := `{"id":"rippling","credentials":[{"id":"current","token":"token-one"}],"authoritativeUserDomains":["valon.com"],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true,"revision":99}`
	status, body = doSCIMAdmin(t, http.MethodPatch, ts.URL+"/admin/api/v1/scim/clients/rippling", bad)
	if status != http.StatusConflict {
		t.Fatalf("conflict status = %d: %s", status, body)
	}
	badCreate := `{"id":"rippling","credentials":[{"id":"current","token":"token-two"}],"authoritativeUserDomains":["valon.com"],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true}`
	status, body = doSCIMAdmin(t, http.MethodPost, ts.URL+"/admin/api/v1/scim/clients", badCreate)
	if status != http.StatusConflict {
		t.Fatalf("duplicate status = %d: %s", status, body)
	}
}

func TestAdminSCIMListsCredentialIDs(t *testing.T) {
	t.Parallel()
	ts, _, _ := newSCIMAdminTestServer(t)

	create := `{"id":"rippling","credentials":[{"id":"current","token":"token-one"}],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true}`
	status, body := doSCIMAdmin(t, http.MethodPost, ts.URL+"/admin/api/v1/scim/clients", create)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d: %s", status, body)
	}
	status, body = doSCIMAdmin(t, http.MethodGet, ts.URL+"/admin/api/v1/scim/clients", "")
	if status != http.StatusOK {
		t.Fatalf("runtime list status = %d: %s", status, body)
	}
	var payload struct {
		Clients []struct {
			ID          string `json:"id"`
			Credentials []struct {
				ID string `json:"id"`
			} `json:"credentials"`
		} `json:"clients"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode runtime list: %v", err)
	}
	if len(payload.Clients) != 1 || payload.Clients[0].ID != "rippling" || len(payload.Clients[0].Credentials) != 1 || payload.Clients[0].Credentials[0].ID != "current" {
		t.Fatalf("runtime clients = %#v", payload.Clients)
	}
}

func TestAdminSCIMRemovedCredentialIsRevoked(t *testing.T) {
	t.Parallel()
	ts, svc, runtime := newSCIMAdminTestServer(t)
	create := `{"id":"rippling","credentials":[{"id":"current","token":"token-one"},{"id":"next","token":"token-two"}],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true}`
	status, body := doSCIMAdmin(t, http.MethodPost, ts.URL+"/admin/api/v1/scim/clients", create)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d: %s", status, body)
	}
	patch := `{"credentials":[{"id":"next"}],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true,"revision":1}`
	status, body = doSCIMAdmin(t, http.MethodPatch, ts.URL+"/admin/api/v1/scim/clients/rippling", patch)
	if status != http.StatusOK {
		t.Fatalf("patch status = %d: %s", status, body)
	}
	if _, ok := runtime.Service().ClientForToken("token-one"); ok {
		t.Fatal("removed credential remains active")
	}
	secrets, err := svc.SCIMConfig.Secrets(context.Background(), "rippling")
	if err != nil || len(secrets) != 1 || secrets[0].CredentialID != "next" {
		t.Fatalf("secrets = %#v, err = %v", secrets, err)
	}
}

func TestSCIMPushedGroupIsReadOnlyInGroupAdmin(t *testing.T) {
	t.Parallel()
	ts, _, _ := newSCIMAdminTestServer(t)
	create := `{"id":"rippling","credentials":[{"id":"current","token":"token-one"}],"activeUserRelationships":[{"relation":"member","resourceType":"group","resourceId":"employees"}],"enabled":true}`
	status, body := doSCIMAdmin(t, http.MethodPost, ts.URL+"/admin/api/v1/scim/clients", create)
	if status != http.StatusCreated {
		t.Fatalf("create client status = %d: %s", status, body)
	}

	push, err := http.NewRequest(http.MethodPost, ts.URL+"/scim/v2/Groups", strings.NewReader(`{"schemas":["`+scim.GroupSchemaURN+`"],"displayName":"Dept - Engineering"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	push.Header.Set("Authorization", "Bearer token-one")
	push.Header.Set("Content-Type", "application/scim+json")
	response, err := http.DefaultClient.Do(push)
	if err != nil {
		t.Fatalf("push group: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	var group scim.Group
	if err := json.NewDecoder(response.Body).Decode(&group); err != nil || response.StatusCode != http.StatusCreated {
		t.Fatalf("push group status = %d, err = %v", response.StatusCode, err)
	}

	groupURL := ts.URL + "/api/v1/groups/" + group.ID
	status, body = doSCIMAdmin(t, http.MethodGet, groupURL, "")
	if status != http.StatusOK || !strings.Contains(body, `"scimManaged":true`) || !strings.Contains(body, `"editable":false`) {
		t.Fatalf("get group status = %d: %s", status, body)
	}
	member := `{"subjectId":"` + principal.UserSubjectID(testCanonicalViewerUserID) + `"}`
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		status, body = doSCIMAdmin(t, method, groupURL+"/admin/members", member)
		if status != http.StatusForbidden {
			t.Fatalf("%s member status = %d: %s", method, status, body)
		}
	}
}
