package providergateway

import (
	"context"
	"strings"

	"github.com/valon-technologies/gestalt/server/core"
	proto "github.com/valon-technologies/gestalt/server/rpc/protov1/v1"
	"github.com/valon-technologies/gestalt/server/services/invocation"
	gproto "google.golang.org/protobuf/proto"
)

const (
	appAuthorizationResourceType   = "app"
	appAdminRelation               = "admin"
	groupAuthorizationResourceType = "group"
	groupAdminRelation             = "admin"
	groupMemberRelation            = "member"
)

type appScopedRelationshipMutationContext struct {
	appID             string
	action            string
	targetSubjectKind string
	targetSubjectID   string
}

type appScopedRelationshipMutationKey struct{}

func WithAppScopedRelationshipMutationAuth(ctx context.Context, appID, action string, tuple *proto.RelationshipTuple) context.Context {
	appID = strings.TrimSpace(appID)
	action = strings.TrimSpace(action)
	if appID == "" || action == "" {
		return ctx
	}
	targetSubjectKind, targetSubjectID := relationshipTupleTargetSubjectMetric(tuple)
	return context.WithValue(ctx, appScopedRelationshipMutationKey{}, appScopedRelationshipMutationContext{
		appID:             appID,
		action:            action,
		targetSubjectKind: targetSubjectKind,
		targetSubjectID:   targetSubjectID,
	})
}

func AppScopedRelationshipMutationFromContext(ctx context.Context) (appID, action, targetSubjectKind, targetSubjectID string, ok bool) {
	value, ok := ctx.Value(appScopedRelationshipMutationKey{}).(appScopedRelationshipMutationContext)
	if !ok {
		return "", "", "", "", false
	}
	appID = strings.TrimSpace(value.appID)
	action = strings.TrimSpace(value.action)
	if appID == "" || action == "" {
		return "", "", "", "", false
	}
	return appID, action, strings.TrimSpace(value.targetSubjectKind), strings.TrimSpace(value.targetSubjectID), true
}

func relationshipTupleTargetSubjectMetric(tuple *proto.RelationshipTuple) (kind, id string) {
	if tuple == nil {
		return "", ""
	}
	switch target := tuple.GetTarget().GetKind().(type) {
	case *proto.RelationshipTarget_Subject:
		subjectID := strings.TrimSpace(target.Subject.GetId())
		if subjectKind, parsedID, ok := core.ParseSubjectID(subjectID); ok && parsedID != "" {
			return subjectKind, parsedID
		}
		if subjectID != "" {
			return "subject", subjectID
		}
	case *proto.RelationshipTarget_SubjectSet:
		resource := target.SubjectSet.GetResource()
		relation := strings.TrimSpace(target.SubjectSet.GetRelation())
		resourceType := strings.TrimSpace(resource.GetType())
		resourceID := strings.TrimSpace(resource.GetId())
		if resourceType != "" && resourceID != "" {
			selector := resourceType + ":" + resourceID
			if relation != "" {
				selector += "#" + relation
			}
			return "subject_set", selector
		}
	}
	return "", ""
}

func appScopedRelationshipActionFromMethod(fullMethod string) string {
	_, method := splitFullMethod(fullMethod)
	switch method {
	case "AddRelationship":
		return "grant_add"
	case "DeleteRelationship":
		return "grant_remove"
	default:
		return ""
	}
}

func isAppBootstrapRelationshipTuple(tuple *proto.RelationshipTuple) bool {
	if tuple == nil {
		return false
	}
	return strings.TrimSpace(tuple.GetResource().GetType()) == appAuthorizationResourceType &&
		strings.TrimSpace(tuple.GetRelation()) == appAdminRelation
}

func isAppScopedRelationshipTuple(tuple *proto.RelationshipTuple) bool {
	if tuple == nil {
		return false
	}
	return strings.TrimSpace(tuple.GetResource().GetType()) == appAuthorizationResourceType
}

func relationshipTupleFromAuthorizationRequest(fullMethod string, req gproto.Message) (*proto.RelationshipTuple, bool) {
	tuples := relationshipTuplesFromAuthorizationRequest(fullMethod, req)
	if len(tuples) != 1 {
		return nil, false
	}
	return tuples[0], true
}

func relationshipTuplesFromAuthorizationRequest(fullMethod string, req gproto.Message) []*proto.RelationshipTuple {
	if req == nil {
		return nil
	}
	_, method := splitFullMethod(fullMethod)
	switch method {
	case "AddRelationship":
		addReq, ok := req.(*proto.AddRelationshipRequest)
		if !ok || addReq.GetRelationship() == nil {
			return nil
		}
		return []*proto.RelationshipTuple{addReq.GetRelationship().GetTuple()}
	case "DeleteRelationship":
		deleteReq, ok := req.(*proto.DeleteRelationshipRequest)
		if !ok || deleteReq.GetRelationshipTuple() == nil {
			return nil
		}
		return []*proto.RelationshipTuple{deleteReq.GetRelationshipTuple()}
	case "WriteRelationships":
		writeReq, ok := req.(*proto.WriteRelationshipsRequest)
		if !ok {
			return nil
		}
		tuples := make([]*proto.RelationshipTuple, 0, len(writeReq.GetUpdates()))
		for _, update := range writeReq.GetUpdates() {
			if update == nil || update.GetRelationship() == nil || update.GetRelationship().GetTuple() == nil {
				continue
			}
			tuples = append(tuples, update.GetRelationship().GetTuple())
		}
		return tuples
	default:
		return nil
	}
}

func withAppScopedRelationshipMutationAuthFromRequest(ctx context.Context, fullMethod string, req gproto.Message) context.Context {
	tuple, ok := relationshipTupleFromAuthorizationRequest(fullMethod, req)
	if !ok || strings.TrimSpace(tuple.GetResource().GetType()) != appAuthorizationResourceType {
		return ctx
	}
	appID := strings.TrimSpace(tuple.GetResource().GetId())
	action := appScopedRelationshipActionFromMethod(fullMethod)
	if appID == "" || action == "" || strings.TrimSpace(tuple.GetRelation()) == "" || !relationshipTupleHasDelegableTarget(tuple) {
		return ctx
	}
	return WithAppScopedRelationshipMutationAuth(ctx, appID, action, tuple)
}

func (t *ProviderGatewayTransport) isScimManagedGroup(groupID string) bool {
	if t == nil || t.scimManagedGroupIDs == nil {
		return false
	}
	_, ok := t.scimManagedGroupIDs[strings.TrimSpace(groupID)]
	return ok
}

func (t *ProviderGatewayTransport) allowsGroupScopedRelationshipMutation(
	ctx context.Context,
	subjectID string,
	tuple *proto.RelationshipTuple,
) (bool, error) {
	if t == nil || t.authorization == nil || tuple == nil || !isGroupMemberRelationshipTuple(tuple) {
		return false, nil
	}
	if !relationshipTupleHasDirectSubjectTarget(tuple) {
		return false, nil
	}
	groupID := strings.TrimSpace(tuple.GetResource().GetId())
	if groupID == "" {
		return false, nil
	}
	if t.isScimManagedGroup(groupID) {
		return false, nil
	}
	if t.scimProvisionedGroup != nil {
		if provisioned, err := t.scimProvisionedGroup(ctx, groupID); err != nil || provisioned {
			return false, err
		}
	}
	decision, err := invocation.CheckResourceAccess(ctx, t.authorization, invocation.ResourceAccessRequest{
		SubjectID:    subjectID,
		Action:       groupAdminRelation,
		Resource:     &proto.Resource{Type: groupAuthorizationResourceType, Id: groupID},
		AllowedRoles: []string{groupAdminRelation},
	})
	if err != nil {
		return false, err
	}
	return decision.Allowed && decision.Role == groupAdminRelation, nil
}

func isGroupMemberRelationshipTuple(tuple *proto.RelationshipTuple) bool {
	if tuple == nil {
		return false
	}
	return strings.TrimSpace(tuple.GetResource().GetType()) == groupAuthorizationResourceType &&
		strings.TrimSpace(tuple.GetRelation()) == groupMemberRelation
}

func allowsAppScopedRelationshipMutation(
	ctx context.Context,
	authorization core.AuthorizationProvider,
	subjectID string,
	tuple *proto.RelationshipTuple,
) (bool, error) {
	if authorization == nil || tuple == nil {
		return false, nil
	}
	if strings.TrimSpace(tuple.GetResource().GetType()) != appAuthorizationResourceType {
		return false, nil
	}
	appID := strings.TrimSpace(tuple.GetResource().GetId())
	if appID == "" {
		return false, nil
	}
	if strings.TrimSpace(tuple.GetRelation()) == "" {
		return false, nil
	}
	if !relationshipTupleHasDelegableTarget(tuple) {
		return false, nil
	}
	decision, err := invocation.CheckResourceAccess(ctx, authorization, invocation.ResourceAccessRequest{
		SubjectID:    subjectID,
		Action:       appID,
		Resource:     &proto.Resource{Type: appAuthorizationResourceType, Id: appID},
		AllowedRoles: []string{appAdminRelation},
	})
	if err != nil {
		return false, err
	}
	return decision.Allowed && decision.Role == appAdminRelation, nil
}

func relationshipTupleHasDelegableTarget(tuple *proto.RelationshipTuple) bool {
	switch tuple.GetTarget().GetKind().(type) {
	case *proto.RelationshipTarget_Subject:
		return relationshipTupleHasDirectSubjectTarget(tuple)
	case *proto.RelationshipTarget_SubjectSet:
		subjectSet := tuple.GetTarget().GetSubjectSet()
		return strings.TrimSpace(subjectSet.GetResource().GetType()) != "" &&
			strings.TrimSpace(subjectSet.GetResource().GetId()) != ""
	default:
		return false
	}
}

func relationshipTupleHasDirectSubjectTarget(tuple *proto.RelationshipTuple) bool {
	subject := tuple.GetTarget().GetSubject()
	return subject != nil && strings.TrimSpace(subject.GetId()) != ""
}
