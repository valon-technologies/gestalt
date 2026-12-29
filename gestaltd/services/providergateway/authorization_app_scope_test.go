package providergateway

import (
	"context"
	"testing"

	proto "github.com/valon-technologies/gestalt/server/rpc/protov1/v1"
)

type appScopedAuthorizationProvider struct {
	*stubAuthorizationProvider
	appAdmin map[string]bool
}

func (p *appScopedAuthorizationProvider) CheckAccess(
	ctx context.Context,
	req *proto.CheckAccessRequest,
) (*proto.CheckAccessResponse, error) {
	resource := req.GetResource()
	if resource.GetType() == appAuthorizationResourceType {
		appID := resource.GetId()
		if p.appAdmin[appID] && req.GetAction().GetName() == appID {
			return &proto.CheckAccessResponse{
				Allowed:          true,
				MatchedRelations: []string{appAdminRelation},
			}, nil
		}
		return &proto.CheckAccessResponse{Allowed: false}, nil
	}
	if p.stubAuthorizationProvider != nil {
		return p.stubAuthorizationProvider.CheckAccess(ctx, req)
	}
	return &proto.CheckAccessResponse{Allowed: false}, nil
}

type groupScopedAuthorizationProvider struct {
	*stubAuthorizationProvider
	groupAdmin map[string]bool
}

func (p *groupScopedAuthorizationProvider) CheckAccess(
	ctx context.Context,
	req *proto.CheckAccessRequest,
) (*proto.CheckAccessResponse, error) {
	resource := req.GetResource()
	if resource.GetType() == groupAuthorizationResourceType {
		groupID := resource.GetId()
		if p.groupAdmin[groupID] && req.GetAction().GetName() == groupAdminRelation {
			return &proto.CheckAccessResponse{
				Allowed:          true,
				MatchedRelations: []string{groupAdminRelation},
			}, nil
		}
		return &proto.CheckAccessResponse{Allowed: false}, nil
	}
	if p.stubAuthorizationProvider != nil {
		return p.stubAuthorizationProvider.CheckAccess(ctx, req)
	}
	return &proto.CheckAccessResponse{Allowed: false}, nil
}

func TestAllowsAppScopedRelationshipMutation(t *testing.T) {
	t.Parallel()

	viewerSubject := &proto.Subject{Type: "subject", Id: "user:viewer@example.com"}
	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "app", Id: "roadmap"},
		Relation: "viewer",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{Subject: viewerSubject},
		},
	}

	provider := &appScopedAuthorizationProvider{
		appAdmin: map[string]bool{"roadmap": true},
	}

	allowed, err := allowsAppScopedRelationshipMutation(
		context.Background(),
		provider,
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsAppScopedRelationshipMutation error = %v", err)
	}
	if !allowed {
		t.Fatal("allowsAppScopedRelationshipMutation allowed = false, want true")
	}
}

func TestAllowsAppScopedRelationshipMutationRejectsOtherApps(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "app", Id: "other-app"},
		Relation: "viewer",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{
				Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
			},
		},
	}
	provider := &appScopedAuthorizationProvider{
		appAdmin: map[string]bool{"roadmap": true},
	}

	allowed, err := allowsAppScopedRelationshipMutation(
		context.Background(),
		provider,
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsAppScopedRelationshipMutation error = %v", err)
	}
	if allowed {
		t.Fatal("allowsAppScopedRelationshipMutation allowed = true, want false")
	}
}

func TestAllowsAppScopedRelationshipMutationRejectsGlobalResources(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "gestalt", Id: "admin"},
		Relation: "admin",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{
				Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
			},
		},
	}
	provider := &appScopedAuthorizationProvider{
		appAdmin: map[string]bool{"admin": true},
	}

	allowed, err := allowsAppScopedRelationshipMutation(
		context.Background(),
		provider,
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsAppScopedRelationshipMutation error = %v", err)
	}
	if allowed {
		t.Fatal("allowsAppScopedRelationshipMutation allowed = true for gestalt tuple, want false")
	}
}

func TestAllowsGroupScopedRelationshipMutation(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "group", Id: "servicemacusa-employees"},
		Relation: "member",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{
				Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
			},
		},
	}
	provider := &groupScopedAuthorizationProvider{
		groupAdmin: map[string]bool{"servicemacusa-employees": true},
	}

	transport := &ProviderGatewayTransport{authorization: provider}
	allowed, err := transport.allowsGroupScopedRelationshipMutation(
		context.Background(),
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsGroupScopedRelationshipMutation error = %v", err)
	}
	if !allowed {
		t.Fatal("allowsGroupScopedRelationshipMutation allowed = false, want true")
	}
}

func TestAllowsGroupScopedRelationshipMutationRejectsSubjectSets(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "group", Id: "servicemacusa-employees"},
		Relation: "member",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_SubjectSet{
				SubjectSet: &proto.SubjectSet{
					Resource: &proto.Resource{Type: "group", Id: "valon-employees"},
					Relation: "member",
				},
			},
		},
	}
	provider := &groupScopedAuthorizationProvider{
		groupAdmin: map[string]bool{"servicemacusa-employees": true},
	}

	transport := &ProviderGatewayTransport{authorization: provider}
	allowed, err := transport.allowsGroupScopedRelationshipMutation(
		context.Background(),
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsGroupScopedRelationshipMutation error = %v", err)
	}
	if allowed {
		t.Fatal("allowsGroupScopedRelationshipMutation allowed = true for subject_set target, want false")
	}
}

func TestAllowsGroupScopedRelationshipMutationRejectsScimManagedGroups(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "group", Id: "e7dce358-8291-431f-baf0-fdb8a10b4252"},
		Relation: "member",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{
				Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
			},
		},
	}
	transport := &ProviderGatewayTransport{
		authorization: &groupScopedAuthorizationProvider{
			groupAdmin: map[string]bool{"e7dce358-8291-431f-baf0-fdb8a10b4252": true},
		},
		scimManagedGroupIDs: map[string]struct{}{"e7dce358-8291-431f-baf0-fdb8a10b4252": {}},
	}

	allowed, err := transport.allowsGroupScopedRelationshipMutation(
		context.Background(),
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsGroupScopedRelationshipMutation error = %v", err)
	}
	if allowed {
		t.Fatal("allowsGroupScopedRelationshipMutation allowed = true for SCIM group, want false")
	}
}

func TestAllowsGroupScopedRelationshipMutationRejectsScimProvisionedGroups(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "group", Id: "e7dce358-8291-431f-baf0-fdb8a10b4252"},
		Relation: "member",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{
				Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
			},
		},
	}
	transport := &ProviderGatewayTransport{
		authorization: &groupScopedAuthorizationProvider{
			groupAdmin: map[string]bool{"e7dce358-8291-431f-baf0-fdb8a10b4252": true},
		},
	}

	transport.SetScimProvisionedGroupLookup(func(context.Context, string) (bool, error) { return true, nil })

	allowed, err := transport.allowsGroupScopedRelationshipMutation(
		context.Background(),
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsGroupScopedRelationshipMutation error = %v", err)
	}
	if allowed {
		t.Fatal("allowsGroupScopedRelationshipMutation allowed = true for SCIM group, want false")
	}
}

func TestEnforceAuthorizationPublicAccessMarksAppRelationshipWrite(t *testing.T) {
	t.Parallel()

	addViewerReq := &proto.AddRelationshipRequest{
		Relationship: &proto.Relationship{
			Tuple: &proto.RelationshipTuple{
				Resource: &proto.Resource{Type: "app", Id: "roadmap"},
				Relation: "viewer",
				Target: &proto.RelationshipTarget{
					Kind: &proto.RelationshipTarget_Subject{
						Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
					},
				},
			},
		},
	}

	transport := &ProviderGatewayTransport{
		authorization: &appScopedAuthorizationProvider{
			stubAuthorizationProvider: &stubAuthorizationProvider{
				allowedActions: map[string]bool{"viewer": true},
			},
			appAdmin: map[string]bool{"roadmap": true},
		},
	}

	ctx, err := transport.enforceAuthorizationPublicAccess(
		context.Background(),
		"user:admin@example.com",
		proto.Authorization_AddRelationship_FullMethodName,
		addViewerReq,
	)
	if err != nil {
		t.Fatalf("enforceAuthorizationPublicAccess error = %v, want nil", err)
	}
	appID, action, targetKind, targetID, ok := AppScopedRelationshipMutationFromContext(ctx)
	if !ok || appID != "roadmap" || action != "grant_add" || targetKind != "user" || targetID != "viewer@example.com" {
		t.Fatalf("context marker = (%q, %q, %q, %q, %v), want (roadmap, grant_add, user, viewer@example.com, true)", appID, action, targetKind, targetID, ok)
	}
}

func TestEnforceAuthorizationPublicAccessDeniesGlobalAdminAppViewerGrant(t *testing.T) {
	t.Parallel()

	addViewerReq := &proto.AddRelationshipRequest{
		Relationship: &proto.Relationship{
			Tuple: &proto.RelationshipTuple{
				Resource: &proto.Resource{Type: "app", Id: "roadmap"},
				Relation: "viewer",
				Target: &proto.RelationshipTarget{
					Kind: &proto.RelationshipTarget_Subject{
						Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
					},
				},
			},
		},
	}

	transport := &ProviderGatewayTransport{
		authorization: &stubAuthorizationProvider{
			allowedActions: map[string]bool{"admin": true},
		},
	}

	_, err := transport.enforceAuthorizationPublicAccess(
		context.Background(),
		"user:global-admin@example.com",
		proto.Authorization_AddRelationship_FullMethodName,
		addViewerReq,
	)
	if err == nil {
		t.Fatal("enforceAuthorizationPublicAccess error = nil, want permission denied")
	}
}

func TestEnforceAuthorizationPublicAccessAllowsGlobalAdminAppAdminBootstrap(t *testing.T) {
	t.Parallel()

	addAdminReq := &proto.AddRelationshipRequest{
		Relationship: &proto.Relationship{
			Tuple: &proto.RelationshipTuple{
				Resource: &proto.Resource{Type: "app", Id: "roadmap"},
				Relation: "admin",
				Target: &proto.RelationshipTarget{
					Kind: &proto.RelationshipTarget_Subject{
						Subject: &proto.Subject{Type: "subject", Id: "user:operator@example.com"},
					},
				},
			},
		},
	}

	transport := &ProviderGatewayTransport{
		authorization: &stubAuthorizationProvider{
			allowedActions: map[string]bool{"admin": true},
		},
	}

	ctx, err := transport.enforceAuthorizationPublicAccess(
		context.Background(),
		"user:global-admin@example.com",
		proto.Authorization_AddRelationship_FullMethodName,
		addAdminReq,
	)
	if err != nil {
		t.Fatalf("enforceAuthorizationPublicAccess error = %v, want nil", err)
	}
	appID, action, targetKind, targetID, ok := AppScopedRelationshipMutationFromContext(ctx)
	if !ok || appID != "roadmap" || action != "grant_add" || targetKind != "user" || targetID != "operator@example.com" {
		t.Fatalf("context marker = (%q, %q, %q, %q, %v), want (roadmap, grant_add, user, operator@example.com, true)", appID, action, targetKind, targetID, ok)
	}
}

func TestEnforceAuthorizationPublicAccessDeniesGlobalAdminAppViewerWriteRelationships(t *testing.T) {
	t.Parallel()

	transport := &ProviderGatewayTransport{
		authorization: &stubAuthorizationProvider{
			allowedActions: map[string]bool{"admin": true},
		},
	}

	_, err := transport.enforceAuthorizationPublicAccess(
		context.Background(),
		"user:global-admin@example.com",
		proto.Authorization_WriteRelationships_FullMethodName,
		&proto.WriteRelationshipsRequest{
			Updates: []*proto.RelationshipUpdate{{
				Operation: proto.RelationshipUpdate_OPERATION_TOUCH,
				Relationship: &proto.Relationship{
					Tuple: &proto.RelationshipTuple{
						Resource: &proto.Resource{Type: "app", Id: "roadmap"},
						Relation: "viewer",
						Target: &proto.RelationshipTarget{
							Kind: &proto.RelationshipTarget_Subject{
								Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
							},
						},
					},
				},
			}},
		},
	)
	if err == nil {
		t.Fatal("enforceAuthorizationPublicAccess error = nil, want permission denied")
	}
}

func TestEnforceAuthorizationPublicAccessSkipsMalformedAppRelationshipWriteMarker(t *testing.T) {
	t.Parallel()

	transport := &ProviderGatewayTransport{
		authorization: &stubAuthorizationProvider{
			allowedActions: map[string]bool{"admin": true},
		},
	}

	ctx, err := transport.enforceAuthorizationPublicAccess(
		context.Background(),
		"user:admin@example.com",
		proto.Authorization_AddRelationship_FullMethodName,
		&proto.AddRelationshipRequest{
			Relationship: &proto.Relationship{
				Tuple: &proto.RelationshipTuple{
					Resource: &proto.Resource{Type: "app", Id: "roadmap"},
					Relation: "admin",
				},
			},
		},
	)
	if err != nil {
		t.Fatalf("enforceAuthorizationPublicAccess error = %v, want nil", err)
	}
	if _, _, _, _, ok := AppScopedRelationshipMutationFromContext(ctx); ok {
		t.Fatal("context marker present for malformed app relationship tuple, want absent")
	}
}

func TestEnforceAuthorizationPublicAccessDeniesAppAdminModelWrite(t *testing.T) {
	t.Parallel()

	provider := &appScopedAuthorizationProvider{
		appAdmin: map[string]bool{"roadmap": true},
	}
	transport := &ProviderGatewayTransport{authorization: provider}

	_, err := transport.enforceAuthorizationPublicAccess(
		context.Background(),
		"user:admin@example.com",
		proto.Authorization_SetActiveModel_FullMethodName,
		&proto.SetActiveModelRequest{},
	)
	if err == nil {
		t.Fatal("enforceAuthorizationPublicAccess error = nil, want permission denied")
	}
}

func TestRelationshipTupleFromAuthorizationRequest(t *testing.T) {
	t.Parallel()

	addReq := &proto.AddRelationshipRequest{
		Relationship: &proto.Relationship{
			Tuple: &proto.RelationshipTuple{
				Resource: &proto.Resource{Type: "app", Id: "roadmap"},
				Relation: "viewer",
			},
		},
	}
	tuple, ok := relationshipTupleFromAuthorizationRequest(
		proto.Authorization_AddRelationship_FullMethodName,
		addReq,
	)
	if !ok || tuple.GetResource().GetId() != "roadmap" {
		t.Fatalf("relationshipTupleFromAuthorizationRequest add = %#v, %#v", tuple, ok)
	}

	deleteReq := &proto.DeleteRelationshipRequest{
		RelationshipTuple: &proto.RelationshipTuple{
			Resource: &proto.Resource{Type: "app", Id: "roadmap"},
			Relation: "viewer",
		},
	}
	tuple, ok = relationshipTupleFromAuthorizationRequest(
		proto.Authorization_DeleteRelationship_FullMethodName,
		deleteReq,
	)
	if !ok || tuple.GetResource().GetId() != "roadmap" {
		t.Fatalf("relationshipTupleFromAuthorizationRequest delete = %#v, %#v", tuple, ok)
	}
}

func TestRelationshipTupleTargetSubjectMetric(t *testing.T) {
	t.Parallel()

	kind, id := relationshipTupleTargetSubjectMetric(&proto.RelationshipTuple{
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{
				Subject: &proto.Subject{Type: "subject", Id: "user:viewer@example.com"},
			},
		},
	})
	if kind != "user" || id != "viewer@example.com" {
		t.Fatalf("subject target = (%q, %q), want (user, viewer@example.com)", kind, id)
	}

	kind, id = relationshipTupleTargetSubjectMetric(&proto.RelationshipTuple{
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_SubjectSet{
				SubjectSet: &proto.SubjectSet{
					Resource: &proto.Resource{Type: "group", Id: "valon-employees"},
					Relation: "member",
				},
			},
		},
	})
	if kind != "subject_set" || id != "group:valon-employees#member" {
		t.Fatalf("subject set target = (%q, %q), want (subject_set, group:valon-employees#member)", kind, id)
	}
}

func TestAllowsAppScopedRelationshipMutationAllowsSubjectSetTarget(t *testing.T) {
	t.Parallel()

	tuple := &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: "app", Id: "roadmap"},
		Relation: "viewer",
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_SubjectSet{
				SubjectSet: &proto.SubjectSet{
					Resource: &proto.Resource{Type: "group", Id: "valon-employees"},
					Relation: "member",
				},
			},
		},
	}
	provider := &appScopedAuthorizationProvider{
		appAdmin: map[string]bool{"roadmap": true},
	}

	allowed, err := allowsAppScopedRelationshipMutation(
		context.Background(),
		provider,
		"user:admin@example.com",
		tuple,
	)
	if err != nil {
		t.Fatalf("allowsAppScopedRelationshipMutation error = %v", err)
	}
	if !allowed {
		t.Fatal("allowsAppScopedRelationshipMutation allowed = false for subject set target, want true")
	}
}
