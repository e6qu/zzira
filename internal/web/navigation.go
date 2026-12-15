package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/e6qu/zzira/internal/authn"
	"github.com/e6qu/zzira/internal/models"
	"github.com/e6qu/zzira/internal/store"
)

const projectPreferenceCookie = "zzira_project"

type projectNavigationItem struct {
	Project        *models.Project
	OverviewURL    string
	WorkURL        string
	CreateURL      string
	BoardURL       string
	BacklogURL     string
	BacklogEnabled bool
	ReportsEnabled bool
	// RoadmapEnabled shows the timeline of a software project.
	RoadmapEnabled bool
}

type workspaceNavigation struct {
	Projects   []projectNavigationItem
	AppModules []models.AppModule
	// Products are the apps the switcher offers, and RecentProjects the
	// projects it lists under them.
	Products                []productSwitcherItem
	RecentProjects          []*models.Project
	ProjectAppModules       []models.AppModule
	ProjectAdminAppModules  []models.AppModule
	AdminAppModules         []models.AppModule
	Current                 *projectNavigationItem
	CanAdmin                bool
	CanManageCurrentProject bool
	CanServiceAgent         bool
}

// workspaceNavigation builds the project-aware application shell. preferred
// may be either a project ID or key; a valid remembered key is used on pages
// that do not otherwise carry project context.
func (h *Handler) workspaceNavigation(r *http.Request, workspaceID, preferred string, currentUser *models.User) (*workspaceNavigation, error) {
	ctx := r.Context()
	navigation := &workspaceNavigation{}
	visibleProjects := map[string]bool{}
	if currentUser != nil {
		projects, err := h.Store.ProjectsWithPermissions(ctx, workspaceID, currentUser.ID, []string{"BROWSE_PROJECTS"})
		if err != nil {
			return nil, fmt.Errorf("list projects for navigation: %w", err)
		}
		navigation.Projects = make([]projectNavigationItem, 0, len(projects))
		for _, project := range projects {
			visibleProjects[project.ID] = true
			navigation.Projects = append(navigation.Projects, projectNavigationItem{
				Project:        project,
				OverviewURL:    "/projects/" + url.PathEscape(project.Key),
				WorkURL:        "/issues/" + url.PathEscape(project.Key),
				CreateURL:      "/issues/new?project=" + url.QueryEscape(project.Key),
				BacklogEnabled: true,
				ReportsEnabled: true,
				RoadmapEnabled: project.ProjectTypeKey == "software",
			})
		}
		navigation.CanAdmin, err = h.Store.IsAdmin(ctx, workspaceID, currentUser.ID)
		if err != nil {
			return nil, err
		}
		navigation.CanServiceAgent, err = h.Store.IsAnyServiceDeskStaff(ctx, workspaceID, currentUser.ID)
		if err != nil {
			return nil, err
		}
		products, err := h.Store.AccessibleProducts(ctx, workspaceID, currentUser.ID)
		if err != nil {
			return nil, fmt.Errorf("list products for the app switcher: %w", err)
		}
		currentProduct := productForPath(r.URL.Path)
		for _, product := range products {
			home, known := productHomes[product.Key]
			if known {
				navigation.Products = append(navigation.Products, productSwitcherItem{Name: product.Name, URL: home, Current: product.Key == currentProduct})
			}
		}
		recent, err := h.Store.RecentProjects(ctx, workspaceID, currentUser.ID)
		if err != nil {
			return nil, fmt.Errorf("list recent projects for the app switcher: %w", err)
		}
		for _, project := range recent {
			if visibleProjects[project.ID] {
				navigation.RecentProjects = append(navigation.RecentProjects, project)
				if len(navigation.RecentProjects) == 5 {
					break
				}
			}
		}
	}

	selection := strings.TrimSpace(preferred)
	if selection == "" {
		if cookie, err := r.Cookie(projectPreferenceCookie); err == nil {
			selection = cookie.Value
		}
	}
	navigation.Current = selectCurrentProject(navigation.Projects, selection)
	var currentProject *models.Project
	if navigation.Current != nil {
		item := navigation.Current
		currentProject = item.Project
		if item.RoadmapEnabled {
			features, err := h.Store.ProjectFeatures(ctx, workspaceID, currentProject.ID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("load features for project %s: %w", currentProject.Key, err)
			}
			if errors.Is(err, pgx.ErrNoRows) {
				// The project went away after the project list was read.
				navigation.Current, currentProject = nil, nil
			}
			for _, feature := range features {
				switch feature.Key {
				case "jsw.classic.backlog":
					item.BacklogEnabled = feature.State == "ENABLED"
				case "jsw.classic.reports":
					item.ReportsEnabled = feature.State == "ENABLED"
				case "jsw.classic.roadmap":
					item.RoadmapEnabled = feature.State == "ENABLED"
				}
			}
		}
		if currentProject != nil {
			boardID, err := h.Store.PrimaryBoardID(ctx, workspaceID, currentProject.ID)
			if err != nil {
				return nil, fmt.Errorf("load board for project %s: %w", currentProject.Key, err)
			}
			if boardID != "" {
				item.BoardURL = "/board/" + url.PathEscape(boardID)
				item.BacklogURL = item.BoardURL + "/backlog"
			}
			navigation.CanManageCurrentProject, err = h.Store.CanAdministerProject(ctx, workspaceID, currentUser.ID, currentProject.ID)
			if err != nil && !errors.Is(err, store.ErrPermissionSchemeNotFound) {
				return nil, fmt.Errorf("resolve project administration: %w", err)
			}
		}
	}

	locations := []string{"jira.navigation", "confluence.navigation"}
	if currentProject != nil {
		locations = append(locations, "jira.project.page")
	}
	if navigation.CanAdmin {
		locations = append(locations, "jira.admin")
		if currentProject != nil {
			locations = append(locations, "jira.project.settings")
		}
	}
	modules, err := h.Store.AppModulesByLocations(ctx, workspaceID, locations...)
	if err != nil {
		return nil, fmt.Errorf("list app modules for navigation: %w", err)
	}
	siteFacts := h.appConditionFactsWithAdmin(ctx, workspaceID, currentUser, navigation.CanAdmin, nil, nil)
	projectFacts := h.appConditionFactsWithAdmin(ctx, workspaceID, currentUser, navigation.CanAdmin, currentProject, nil)
	for _, module := range modules {
		switch module.Location {
		case "jira.project.page":
			if appModuleShown(module, projectFacts) {
				module.IconURL = appModuleIconPath(module)
				navigation.ProjectAppModules = append(navigation.ProjectAppModules, module)
			}
		case "jira.project.settings":
			if appModuleShown(module, projectFacts) {
				navigation.ProjectAdminAppModules = append(navigation.ProjectAdminAppModules, module)
			}
		case "jira.admin":
			if appModuleShown(module, siteFacts) {
				navigation.AdminAppModules = append(navigation.AdminAppModules, module)
			}
		default:
			if appModuleShown(module, siteFacts) {
				navigation.AppModules = append(navigation.AppModules, module)
			}
		}
	}
	return navigation, nil
}

func selectCurrentProject(projects []projectNavigationItem, selection string) *projectNavigationItem {
	for index := range projects {
		project := projects[index].Project
		if project.ID == selection || strings.EqualFold(project.Key, selection) {
			return &projects[index]
		}
	}
	if len(projects) > 0 {
		return &projects[0]
	}
	return nil
}

func rememberCurrentProject(w http.ResponseWriter, navigation *workspaceNavigation) {
	if navigation == nil || navigation.Current == nil {
		return
	}
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure is deployment-configured consistently with the session cookie.
		Name: projectPreferenceCookie, Value: navigation.Current.Project.Key, Path: "/",
		HttpOnly: true, Secure: authn.SecureCookies(), SameSite: http.SameSiteLaxMode,
		MaxAge: int((365 * 24 * time.Hour).Seconds()),
	})
}

func (h *Handler) writeWorkspacePage(w http.ResponseWriter, r *http.Request, name string, user *models.User, workspaceID string, data any, active, preferredProject string) {
	h.writeWorkspacePageStatus(w, r, name, user, workspaceID, data, active, preferredProject, http.StatusOK)
}

func (h *Handler) writeWorkspacePageStatus(w http.ResponseWriter, r *http.Request, name string, user *models.User, workspaceID string, data any, active, preferredProject string, status int) {
	navigation, err := h.workspaceNavigation(r, workspaceID, preferredProject, user)
	if err != nil {
		// Each of this function's failures says which stage it was, because
		// "internal error" on every one of them leaves a reader -- and a
		// failing test -- with only the server log to go on.
		log.Printf("render %s navigation: %v", name, err)
		http.Error(w, "Could not load the workspace navigation.", http.StatusInternalServerError)
		return
	}
	if preferredProject != "" {
		rememberCurrentProject(w, navigation)
	}
	var announcement *models.AnnouncementBanner
	configuration, err := h.Store.JiraSiteConfiguration(r.Context(), workspaceID)
	if err != nil {
		log.Printf("render %s site configuration: %v", name, err)
		http.Error(w, "Could not load the site configuration.", http.StatusInternalServerError)
		return
	}
	if configuration.Announcement.IsEnabled {
		banner := configuration.Announcement
		announcement = &banner
	}
	look := siteLookFor(configuration.ApplicationProperties)
	page := pageData{User: user, Data: data, Active: active, Navigation: navigation, Announcement: announcement, Site: &look}
	if active == "wiki" {
		spaceID := ""
		if spaced, ok := data.(interface{ lookAndFeelSpaceID() string }); ok {
			spaceID = spaced.lookAndFeelSpaceID()
		}
		custom, err := h.Store.EffectiveWikiLookAndFeel(r.Context(), workspaceID, spaceID)
		if err != nil {
			log.Printf("render %s look and feel: %v", name, err)
			http.Error(w, "Could not load the look and feel.", http.StatusInternalServerError)
			return
		}
		page.WikiLook = wikiLookFor(custom)
	}
	if active == "service" {
		center, err := h.Store.ServiceHelpCenter(r.Context(), workspaceID)
		if err != nil {
			log.Printf("render %s help center: %v", name, err)
			http.Error(w, "Could not load the help center.", http.StatusInternalServerError)
			return
		}
		page.ServiceLook = serviceLookFor(center)
	}
	writePageStatus(w, name, page, status)
}

// productSwitcherItem is an app the switcher offers.
type productSwitcherItem struct {
	Name, URL string
	Current   bool
}

// productHomes is where each product opens.
var productHomes = map[string]string{
	"jira-software":           "/projects",
	"jira-service-management": "/service",
	"confluence":              "/wiki",
}

// productForPath is the product a page belongs to.
func productForPath(path string) string {
	switch {
	case path == "/wiki" || strings.HasPrefix(path, "/wiki/"):
		return "confluence"
	case path == "/service" || strings.HasPrefix(path, "/service/"):
		return "jira-service-management"
	}
	return "jira-software"
}
