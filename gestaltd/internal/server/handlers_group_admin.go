package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	proto "github.com/valon-technologies/gestalt/server/rpc/protov1/v1"
	"github.com/valon-technologies/gestalt/server/services/identity/principal"
	"github.com/valon-technologies/gestalt/server/services/invocation"
)

const (
	groupAuthorizationResourceType = "group"
	groupAdminRelation             = "admin"
	groupMemberRelation            = "member"
)

type groupAdminSummary struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	MemberCount int    `json:"memberCount"`
	ScimManaged bool   `json:"scimManaged"`
	Editable    bool   `json:"editable"`
	CanAdmin    bool   `json:"canAdmin"`
}

type groupAdminCreateRequest struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

type groupAdminUpdateRequest struct {
	DisplayName string `json:"displayName"`
}

type groupAdminCreateResponse struct {
	Group groupAdminSummary `json:"group"`
}

type groupAdminMemberSetRequest struct {
	SubjectID string `json:"subjectId"`
}

type groupAdminMemberRemoveRequest struct {
	SubjectID string `json:"subjectId"`
}

func (s *Server) mountGroupAdminRoutes(r chi.Router) {
	r.With(s.authMiddleware, s.groupAdminListAuthorizationMiddleware).
		Get("/groups", s.listGroupAdminGroups)
	r.With(s.authMiddleware, s.groupAdminCreateAuthorizationMiddleware).
		Post("/groups", s.createGroupAdminGroup)
	r.With(s.authMiddleware, s.groupAdminShowAuthorizationMiddleware).
		Get("/groups/{group}", s.getGroupAdminGroup)
	r.With(s.authMiddleware, s.groupAdminAuthorizationMiddleware).
		Patch("/groups/{group}", s.updateGroupAdminGroup)
	r.With(s.authMiddleware, s.groupAdminShowAuthorizationMiddleware).
		Get("/groups/{group}/admin/members", s.listGroupAdminMembers)
	r.With(s.authMiddleware, s.groupAdminAuthorizationMiddleware).
		Post("/groups/{group}/admin/members", s.setGroupAdminMember)
	r.With(s.authMiddleware, s.groupAdminAuthorizationMiddleware).
		Delete("/groups/{group}/admin/members", s.removeGroupAdminMember)
}

func (s *Server) groupResource(groupID string) *proto.Resource {
	return &proto.Resource{Type: groupAuthorizationResourceType, Id: strings.TrimSpace(groupID)}
}

func (s *Server) isScimManagedGroup(ctx context.Context, groupID string) (bool, error) {
	if s == nil {
		return false, nil
	}
	// s.scimManagedGroupIDs intentionally includes platform subject-set grants
	// in addition to SCIM projection groups. The runtime snapshot only owns
	// SCIM projections, so it must add to—not replace—the configured set.
	managed := s.scimRuntime.ManagedGroupIDs()
	if _, ok := managed[strings.TrimSpace(groupID)]; ok {
		return true, nil
	}
	if _, ok := s.scimManagedGroupIDs[strings.TrimSpace(groupID)]; ok {
		return true, nil
	}
	return s.scimRuntime.IsProvisionedGroup(ctx, groupID)
}

func (s *Server) resolveGroupAdminSubjectID(w http.ResponseWriter, r *http.Request) (string, bool) {
	p := PrincipalFromContext(r.Context())
	if p == nil {
		writeError(w, http.StatusUnauthorized, "missing authorization")
		return "", false
	}
	if err := requireUserCaller(w, p); err != nil {
		return "", false
	}
	subjectID, err := principal.ResolveAuthorizationSubjectID(r.Context(), s.credentialUserResolver(), p)
	switch {
	case errors.Is(err, principal.ErrCredentialSubjectRequired):
		writeError(w, http.StatusUnauthorized, "missing authorization")
		return "", false
	case errors.Is(err, principal.ErrOpaqueCredentialSubject):
		writeError(w, http.StatusForbidden, "group access denied")
		return "", false
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return "", false
	}
	subjectID = strings.TrimSpace(subjectID)
	if subjectID == "" {
		writeError(w, http.StatusUnauthorized, "missing authorization")
		return "", false
	}
	return subjectID, true
}

func (s *Server) hasExplicitGroupAdmin(ctx context.Context, subjectID, groupID string) (bool, error) {
	if s == nil || s.authorization == nil {
		return false, errors.New("authorization is unavailable")
	}
	groupID = strings.TrimSpace(groupID)
	decision, err := s.checkResourceAccess(ctx, invocation.ResourceAccessRequest{
		SubjectID:    subjectID,
		Action:       groupAdminRelation,
		Resource:     s.groupResource(groupID),
		AllowedRoles: []string{groupAdminRelation},
	})
	if err != nil {
		return false, err
	}
	return decision.Allowed && decision.Role == groupAdminRelation, nil
}

func (s *Server) hasAuthorizationViewer(ctx context.Context, subjectID string) (bool, error) {
	if s == nil || s.authorization == nil {
		return false, errors.New("authorization is unavailable")
	}
	allowed, err := invocation.CheckSubjectAccess(ctx, s.authorization, invocation.SubjectAccessRequest(
		subjectID,
		"viewer",
		&proto.Resource{Type: "authorization", Id: "authorization"},
	))
	if err != nil {
		return false, err
	}
	return allowed, nil
}

func (s *Server) hasGestaltAdmin(ctx context.Context, subjectID string) (bool, error) {
	if s == nil || s.authorization == nil {
		return false, errors.New("authorization is unavailable")
	}
	allowed, err := invocation.CheckSubjectAccess(ctx, s.authorization, invocation.SubjectAccessRequest(
		subjectID,
		"admin",
		&proto.Resource{Type: "gestalt", Id: "gestalt"},
	))
	if err != nil {
		return false, err
	}
	return allowed, nil
}

func (s *Server) hasAuthorizationAdmin(ctx context.Context, subjectID string) (bool, error) {
	if s == nil || s.authorization == nil {
		return false, errors.New("authorization is unavailable")
	}
	for _, action := range []string{"admin", "authorization"} {
		allowed, err := invocation.CheckSubjectAccess(ctx, s.authorization, invocation.SubjectAccessRequest(
			subjectID,
			action,
			&proto.Resource{Type: "authorization", Id: "authorization"},
		))
		if err != nil {
			return false, err
		}
		if allowed {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) groupAdminAuthorizationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authorization == nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
		if !ok {
			return
		}
		groupID := strings.TrimSpace(chi.URLParam(r, "group"))
		if groupID == "" {
			writeError(w, http.StatusBadRequest, "group is required")
			return
		}
		allowed, err := s.hasExplicitGroupAdmin(r.Context(), subjectID, groupID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		if !allowed {
			globalAdmin, err := s.hasGestaltAdmin(r.Context(), subjectID)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
				return
			}
			if !globalAdmin {
				writeError(w, http.StatusForbidden, "group access denied")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) groupAdminListAuthorizationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authorization == nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
		if !ok {
			return
		}
		allowed, err := s.canListGroupAdminGroups(r.Context(), subjectID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "group access denied")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) groupAdminCreateAuthorizationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authorization == nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
		if !ok {
			return
		}
		allowed, err := s.canCreateGroupAdminGroup(r.Context(), subjectID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "group access denied")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) canListGroupAdminGroups(ctx context.Context, subjectID string) (bool, error) {
	if ok, err := s.hasAuthorizationViewer(ctx, subjectID); err != nil || ok {
		return ok, err
	}
	if ok, err := s.hasAuthorizationAdmin(ctx, subjectID); err != nil || ok {
		return ok, err
	}
	if ok, err := s.hasGestaltAdmin(ctx, subjectID); err != nil || ok {
		return ok, err
	}
	return s.hasAnyGroupAdmin(ctx, subjectID)
}

func (s *Server) canViewGroupAdminGroup(ctx context.Context, subjectID, _ string) (bool, error) {
	return s.canListGroupAdminGroups(ctx, subjectID)
}

// groupRosterDisclosure decides how much member identity a caller sees on one
// group's roster. Listing groups is broader than administering this one (an
// admin of any group may open any group's roster), so identity follows the
// caller's relationship to THIS group: its admin, or platform-level authorization
// and Gestalt admins and viewers, see who the members are. Everyone else who can
// open the roster gets subject IDs only. Email resolution through the directory
// stays with the employee operator role.
func (s *Server) groupRosterDisclosure(ctx context.Context, subjectID, groupID string) (identityDisclosure, error) {
	if s.userLookupAllowed(ctx) {
		return discloseDirectory, nil
	}
	for _, check := range []func() (bool, error){
		func() (bool, error) { return s.hasAuthorizationViewer(ctx, subjectID) },
		func() (bool, error) { return s.hasAuthorizationAdmin(ctx, subjectID) },
		func() (bool, error) { return s.hasGestaltAdmin(ctx, subjectID) },
		func() (bool, error) { return s.hasExplicitGroupAdmin(ctx, subjectID, groupID) },
	} {
		ok, err := check()
		if err != nil {
			return discloseNothing, err
		}
		if ok {
			return discloseRosterMembers, nil
		}
	}
	return discloseNothing, nil
}

func (s *Server) hasAnyGroupAdmin(ctx context.Context, subjectID string) (bool, error) {
	groupIDs, err := s.listGroupIDs(ctx)
	if err != nil {
		return false, err
	}
	for _, groupID := range groupIDs {
		ok, err := s.hasExplicitGroupAdmin(ctx, subjectID, groupID)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) canCreateGroupAdminGroup(ctx context.Context, subjectID string) (bool, error) {
	if ok, err := s.hasAuthorizationAdmin(ctx, subjectID); err != nil || ok {
		return ok, err
	}
	return s.hasGestaltAdmin(ctx, subjectID)
}

type groupRoster struct {
	ids          []string
	memberCounts map[string]int
}

func (s *Server) loadGroupRoster(ctx context.Context) (groupRoster, error) {
	roster := groupRoster{memberCounts: map[string]int{}}
	pageToken := ""
	for {
		resp, err := s.authorization.ListRelationships(ctx, &proto.ListRelationshipsRequest{
			Filter: &proto.RelationshipFilter{
				ResourceType: groupAuthorizationResourceType,
			},
			PageSize:  500,
			PageToken: pageToken,
		})
		if err != nil {
			return groupRoster{}, err
		}
		for _, relationship := range resp.GetRelationships() {
			tuple := relationship.GetTuple()
			if tuple == nil {
				continue
			}
			id := strings.TrimSpace(tuple.GetResource().GetId())
			if id == "" {
				continue
			}
			if _, ok := roster.memberCounts[id]; !ok {
				roster.ids = append(roster.ids, id)
				roster.memberCounts[id] = 0
			}
			if strings.TrimSpace(tuple.GetRelation()) == groupMemberRelation {
				roster.memberCounts[id]++
			}
		}
		pageToken = strings.TrimSpace(resp.GetNextPageToken())
		if pageToken == "" {
			return roster, nil
		}
	}
}

func (s *Server) listGroupIDs(ctx context.Context) ([]string, error) {
	roster, err := s.loadGroupRoster(ctx)
	return roster.ids, err
}

func (s *Server) groupExists(ctx context.Context, groupID string) (bool, error) {
	if s == nil || s.authorization == nil {
		return false, errors.New("authorization is unavailable")
	}
	resp, err := s.authorization.ListRelationships(ctx, &proto.ListRelationshipsRequest{
		Filter: &proto.RelationshipFilter{
			Resource: s.groupResource(groupID),
		},
		PageSize: 1,
	})
	if err != nil {
		return false, err
	}
	return len(resp.GetRelationships()) > 0, nil
}

func (s *Server) groupMemberCount(ctx context.Context, groupID string) (int, error) {
	memberCount := 0
	pageToken := ""
	resource := s.groupResource(groupID)
	for {
		resp, err := s.authorization.ListRelationships(ctx, &proto.ListRelationshipsRequest{
			Filter: &proto.RelationshipFilter{
				Resource: resource,
			},
			PageSize:  500,
			PageToken: pageToken,
		})
		if err != nil {
			return 0, err
		}
		for _, relationship := range resp.GetRelationships() {
			tuple := relationship.GetTuple()
			if tuple == nil {
				continue
			}
			if strings.TrimSpace(tuple.GetRelation()) == groupMemberRelation {
				memberCount++
			}
		}
		pageToken = strings.TrimSpace(resp.GetNextPageToken())
		if pageToken == "" {
			return memberCount, nil
		}
	}
}

func (s *Server) groupDisplayName(ctx context.Context, groupID string) (string, error) {
	name, err := s.groups.DisplayName(ctx, groupID)
	if err != nil {
		return "", err
	}
	if name != "" {
		return name, nil
	}
	return strings.TrimSpace(s.authorizationResourceDisplayName(ctx, s.groupResource(groupID))), nil
}

func (s *Server) groupAdminShowAuthorizationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authorization == nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
		if !ok {
			return
		}
		groupID := strings.TrimSpace(chi.URLParam(r, "group"))
		if groupID == "" {
			writeError(w, http.StatusBadRequest, "group is required")
			return
		}
		allowed, err := s.canViewGroupAdminGroup(r.Context(), subjectID, groupID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "group access denied")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) getGroupAdminGroup(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(chi.URLParam(r, "group"))
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "group is required")
		return
	}
	subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
	if !ok {
		return
	}
	summary, err := s.groupAdminSummary(r.Context(), subjectID, groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) listGroupAdminGroups(w http.ResponseWriter, r *http.Request) {
	subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
	if !ok {
		return
	}
	roster, err := s.loadGroupRoster(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	globalAdmin, err := s.hasGestaltAdmin(r.Context(), subjectID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	var groupAdmin []bool
	if !globalAdmin {
		groupAdmin, err = s.explicitGroupAdminAccess(r.Context(), subjectID, roster.ids)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
			return
		}
	}
	displayNames, err := s.groups.DisplayNames(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "group directory is unavailable")
		return
	}
	summaries := make([]groupAdminSummary, 0, len(roster.ids))
	for i, groupID := range roster.ids {
		displayName := displayNames[groupID]
		if displayName == "" {
			displayName = strings.TrimSpace(s.authorizationResourceDisplayName(r.Context(), s.groupResource(groupID)))
		}
		if displayName == "" {
			displayName = groupID
		}
		scimManaged, err := s.isScimManagedGroup(r.Context(), groupID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "group directory is unavailable")
			return
		}
		summaries = append(summaries, groupAdminSummary{
			ID:          groupID,
			DisplayName: displayName,
			MemberCount: roster.memberCounts[groupID],
			ScimManaged: scimManaged,
			Editable:    !scimManaged,
			CanAdmin:    (globalAdmin || groupAdmin[i]) && !scimManaged,
		})
	}
	writeJSON(w, http.StatusOK, summaries)
}

func (s *Server) explicitGroupAdminAccess(ctx context.Context, subjectID string, groupIDs []string) ([]bool, error) {
	requests := make([]invocation.ResourceAccessRequest, 0, len(groupIDs))
	for _, groupID := range groupIDs {
		requests = append(requests, invocation.ResourceAccessRequest{
			SubjectID:    subjectID,
			Action:       groupAdminRelation,
			Resource:     s.groupResource(groupID),
			AllowedRoles: []string{groupAdminRelation},
		})
	}
	decisions, err := invocation.CheckResourceAccessMany(ctx, s.authorization, requests)
	allowed := make([]bool, len(groupIDs))
	if err != nil {
		for i, groupID := range groupIDs {
			allowed[i], err = s.hasExplicitGroupAdmin(ctx, subjectID, groupID)
			if err != nil {
				return nil, err
			}
		}
		return allowed, nil
	}
	for i, decision := range decisions {
		allowed[i] = decision.Allowed && decision.Role == groupAdminRelation
	}
	return allowed, nil
}

func (s *Server) groupAdminSummary(ctx context.Context, subjectID, groupID string) (groupAdminSummary, error) {
	memberCount, err := s.groupMemberCount(ctx, groupID)
	if err != nil {
		return groupAdminSummary{}, err
	}
	displayName, err := s.groupDisplayName(ctx, groupID)
	if err != nil {
		return groupAdminSummary{}, err
	}
	if displayName == "" {
		displayName = groupID
	}
	canAdmin, err := s.hasExplicitGroupAdmin(ctx, subjectID, groupID)
	if err != nil {
		return groupAdminSummary{}, err
	}
	if !canAdmin {
		globalAdmin, err := s.hasGestaltAdmin(ctx, subjectID)
		if err != nil {
			return groupAdminSummary{}, err
		}
		canAdmin = globalAdmin
	}
	scimManaged, err := s.isScimManagedGroup(ctx, groupID)
	if err != nil {
		return groupAdminSummary{}, err
	}
	return groupAdminSummary{
		ID:          groupID,
		DisplayName: displayName,
		MemberCount: memberCount,
		ScimManaged: scimManaged,
		Editable:    !scimManaged,
		CanAdmin:    canAdmin && !scimManaged,
	}, nil
}

func (s *Server) createGroupAdminGroup(w http.ResponseWriter, r *http.Request) {
	subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
	if !ok {
		return
	}
	var request groupAdminCreateRequest
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	groupID := strings.TrimSpace(request.ID)
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	displayName := strings.TrimSpace(request.DisplayName)
	if displayName == "" {
		displayName = groupID
	}
	exists, err := s.groupExists(r.Context(), groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	if exists {
		writeError(w, http.StatusConflict, "group already exists")
		return
	}
	if _, err := s.groups.UpsertDisplayName(r.Context(), groupID, displayName); err != nil {
		writeError(w, http.StatusServiceUnavailable, "group directory is unavailable")
		return
	}
	if err := s.addGroupAdminMemberRole(r.Context(), groupID, groupAdminRelation, subjectID); err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	summary, err := s.groupAdminSummary(r.Context(), subjectID, groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, groupAdminCreateResponse{Group: summary})
}

func (s *Server) updateGroupAdminGroup(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(chi.URLParam(r, "group"))
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "group is required")
		return
	}
	subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
	if !ok {
		return
	}
	var request groupAdminUpdateRequest
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	displayName := strings.TrimSpace(request.DisplayName)
	if displayName == "" {
		writeError(w, http.StatusBadRequest, "displayName is required")
		return
	}
	if _, err := s.groups.UpsertDisplayName(r.Context(), groupID, displayName); err != nil {
		writeError(w, http.StatusServiceUnavailable, "group directory is unavailable")
		return
	}
	summary, err := s.groupAdminSummary(r.Context(), subjectID, groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) listGroupAdminMembers(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(chi.URLParam(r, "group"))
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "group is required")
		return
	}
	subjectID, ok := s.resolveGroupAdminSubjectID(w, r)
	if !ok {
		return
	}
	disclosure, err := s.groupRosterDisclosure(r.Context(), subjectID, groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	rows, err := s.listAuthorizationMemberRows(r.Context(), s.groupResource(groupID))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	filtered := make([]appAdminMemberRow, 0, len(rows))
	for i := range rows {
		if rows[i].Role != groupMemberRelation {
			continue
		}
		filtered = append(filtered, rows[i])
	}
	writeJSON(w, http.StatusOK, s.projectAppAdminHumanMemberRows(r.Context(), filtered, disclosure))
}

func (s *Server) setGroupAdminMember(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(chi.URLParam(r, "group"))
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "group is required")
		return
	}
	scimManaged, err := s.isScimManagedGroup(r.Context(), groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "group directory is unavailable")
		return
	}
	if scimManaged {
		writeError(w, http.StatusForbidden, "group is read-only")
		return
	}
	var request groupAdminMemberSetRequest
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	subjectID := strings.TrimSpace(request.SubjectID)
	if subjectID == "" {
		writeError(w, http.StatusBadRequest, "subjectId is required")
		return
	}
	if err := validateAppAdminMemberSubjectID(subjectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	recordAppAdminUITargetSubject(r.Context(), subjectID)
	if err := s.addGroupAdminMemberRole(r.Context(), groupID, groupMemberRelation, subjectID); err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"group":     groupID,
		"subjectId": subjectID,
		"role":      groupMemberRelation,
	})
}

func (s *Server) removeGroupAdminMember(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(chi.URLParam(r, "group"))
	if groupID == "" {
		writeError(w, http.StatusBadRequest, "group is required")
		return
	}
	scimManaged, err := s.isScimManagedGroup(r.Context(), groupID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "group directory is unavailable")
		return
	}
	if scimManaged {
		writeError(w, http.StatusForbidden, "group is read-only")
		return
	}
	var request groupAdminMemberRemoveRequest
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	subjectID := strings.TrimSpace(request.SubjectID)
	if subjectID == "" {
		writeError(w, http.StatusBadRequest, "subjectId is required")
		return
	}
	if err := validateAppAdminMemberSubjectID(subjectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	recordAppAdminUITargetSubject(r.Context(), subjectID)
	if err := s.deleteGroupAdminMemberRole(r.Context(), groupID, groupMemberRelation, subjectID); err != nil {
		writeError(w, http.StatusServiceUnavailable, "authorization is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"group":        groupID,
		"subjectId":    subjectID,
		"removedRoles": []string{groupMemberRelation},
	})
}

func (s *Server) addGroupAdminMemberRole(ctx context.Context, groupID, role, subjectID string) error {
	if s == nil || s.authorization == nil {
		return errors.New("authorization is unavailable")
	}
	_, err := s.authorization.AddRelationship(ctx, &proto.AddRelationshipRequest{
		Relationship: &proto.Relationship{
			Tuple:       groupAdminMemberRelationshipTuple(groupID, role, subjectID),
			SourceLayer: proto.SourceLayer_SOURCE_LAYER_RUNTIME,
		},
	})
	return err
}

func (s *Server) deleteGroupAdminMemberRole(ctx context.Context, groupID, role, subjectID string) error {
	if s == nil || s.authorization == nil {
		return errors.New("authorization is unavailable")
	}
	_, err := s.authorization.DeleteRelationship(ctx, &proto.DeleteRelationshipRequest{
		RelationshipTuple: groupAdminMemberRelationshipTuple(groupID, role, subjectID),
	})
	return err
}

func groupAdminMemberRelationshipTuple(groupID, role, subjectID string) *proto.RelationshipTuple {
	return &proto.RelationshipTuple{
		Resource: &proto.Resource{Type: groupAuthorizationResourceType, Id: strings.TrimSpace(groupID)},
		Relation: strings.TrimSpace(role),
		Target: &proto.RelationshipTarget{
			Kind: &proto.RelationshipTarget_Subject{Subject: &proto.Subject{
				Type: "subject",
				Id:   strings.TrimSpace(subjectID),
			}},
		},
	}
}
