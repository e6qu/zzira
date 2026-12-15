package web

import (
	"log"
	"net/http"
	"time"
)

// DashboardPage serves GET /dashboard — status counts, my open issues,
// recent activity (V6 dashboards, minimal).
func (h *Handler) DashboardPage(w http.ResponseWriter, r *http.Request) {
	h.yourWork(w, r, "page_dashboard")
}

func (h *Handler) yourWork(w http.ResponseWriter, r *http.Request, page string) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	wsID, ok := h.memberWorkspace(r, user)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	stats, err := h.Store.DashboardData(r.Context(), wsID, user.ID)
	if err != nil {
		log.Printf("your work: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	names := h.readerMetadataNames(r.Context(), wsID, user.ID)
	for i := range stats.StatusCounts {
		status := &stats.StatusCounts[i].Status
		status.Name = translatedName(names, "status", status.ID, status.Name)
	}
	for i := range stats.Assigned {
		status := &stats.Assigned[i].Status
		status.Name = translatedName(names, "status", status.ID, status.Name)
	}
	now := time.Now().UTC()
	for i := range stats.Recent {
		stats.Recent[i].When = notificationTimeLabel(stats.Recent[i].Created, now)
	}
	h.writeWorkspacePage(w, r, page, user, wsID, stats, "dashboard", "")
}
