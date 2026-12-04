package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// adminAppInfo is one row of the platform-admin app roster.
type adminAppInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Loaded      bool   `json:"loaded"`
}

// mountAdminAppsRoutes lets a platform admin list every configured app,
// including apps they hold no app-level grant on. /api/v1/apps hides those, so
// the admin access page uses this route to find apps that still need a roster.
func (s *Server) mountAdminAppsRoutes(r chi.Router) {
	r.Get("/apps", s.listAdminApps)
}

func (s *Server) listAdminApps(w http.ResponseWriter, r *http.Request) {
	dir, err := s.tenantAppDirectory(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list apps")
		return
	}
	out := make([]adminAppInfo, 0, len(dir.entries))
	for i := range dir.entries {
		entry := &dir.entries[i]
		out = append(out, adminAppInfo{
			Name:        entry.Name,
			DisplayName: entry.DisplayName,
			Loaded:      entry.Loaded,
		})
	}
	writeJSON(w, http.StatusOK, out)
}
