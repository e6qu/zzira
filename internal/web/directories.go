package web

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/zzira/internal/authn"
	"github.com/e6qu/zzira/internal/models"
	"github.com/e6qu/zzira/internal/store"
	"github.com/e6qu/zzira/internal/workflow"
)

type projectDirectoryCard struct {
	Project            *models.Project
	IssueCount         int
	WorkflowName       string
	PrimaryBoardID     string
	BoardCount         int
	LifecycleActorName string
	DeleteAfter        string
}

type projectsPageData struct {
	Projects  []projectDirectoryCard
	CanCreate bool
	ViewState string
	Query     string
	Notice    string
	Error     string
}

type projectOverviewData struct {
	Project      *models.Project
	Issues       []*models.Issue
	Boards       []*models.Board
	PrimaryBoard *models.Board
	Workflow     workflow.Workflow
}

type peoplePageData struct {
	People []*models.User
}

type profilePageData struct {
	Profile    *models.User
	Self       bool
	Assigned   []*models.Issue
	Reported   []*models.Issue
	Identities []profileIdentityView
	Saved      string
	// AppModules are the pages installed apps add about a person, shown on
	// everybody's profile rather than only the signed-in person's own.
	AppModules []models.AppModule
	// NotifyOwnChanges, Autowatch and WikiAutowatch are the signed-in
	// person's own notification preferences. Confluence keeps its own
	// autowatch setting, so this product does too.
	NotifyOwnChanges bool
	Autowatch        bool
	WikiAutowatch    bool
	// Locale is the language this person reads the site's own words in, and
	// Locales the languages the site has been translated into.
	Locale  string
	Locales []string
	// APITokens are the signed-in person's own tokens, and NewAPIToken is the
	// secret of one just created -- shown once, on the response to the
	// request that made it, and never again.
	APITokens   []models.APIToken
	NewAPIToken string
	TokenError  string
	// TokenNotice is what happened that is neither a new token nor an error:
	// a reloaded creation.
	TokenNotice   string
	DefaultExpiry string
	// TokenRequestID identifies this rendering of the create form, so the
	// POST it makes is created once however many times it arrives.
	TokenRequestID string
	// PasswordError is why a password change was refused, and
	// PasswordMinimum is the rule the person's authentication policy applies
	// before they type one. PasswordManaged is an account signed in through
	// an identity provider, which has no password to change.
	PasswordError   string
	PasswordMinimum int
	PasswordManaged bool
	// TwoStepConfigured says the site can seal a secret at all; without a
	// credential encryption key there is nowhere safe to keep one.
	TwoStepConfigured bool
	TwoStepConfirmed  bool
	TwoStepCodesLeft  int
	// TwoStepPending is an enrolment that was started and never confirmed.
	TwoStepPending bool
	// Passkeys are the security keys this account answers a sign-in with.
	Passkeys []passkeyView
	// TwoStepSecret and TwoStepURI are shown once, on the answer to the
	// request that started the enrolment: they are the credential itself.
	TwoStepSecret string
	TwoStepURI    string
	// TwoStepQR is the setup link as a QR symbol an authenticator app
	// scans: the dark modules as one SVG path, and how wide the symbol is
	// with its quiet zone.
	TwoStepQR       string
	TwoStepQRExtent int
	// TwoStepRecoveryCodes are shown once, when the enrolment is confirmed.
	TwoStepRecoveryCodes []string
	TwoStepError         string
}

type profileIdentityView struct {
	ProviderKey string
	DisplayName string
	Issuer      string
	Subject     string
	Email       string
	CreatedAt   string
	Connected   bool
	CanUnlink   bool
}

type workflowDirectoryCard struct {
	Workflow workflow.Workflow
	Projects []*models.Project
}

type workflowsPageData struct {
	Workflows []workflowDirectoryCard
	Projects  []*models.Project
	CanCreate bool
	// CanCreateGlobal is a site administrator's scope: a workflow every
	// company-managed project can use. A project administrator creates a
	// workflow only inside a project they administer.
	CanCreateGlobal bool
}

type workflowTransitionView struct {
	ID           string
	Name         string
	To           models.Status
	ScreenFields []string
	RuleSummary  []string
}

// workflowAnyStatus is the editor's source for a global transition.
const workflowAnyStatus = "any"

type workflowNodeView struct {
	Status models.Status
	// Editable is false when the status sets jira.issue.editable to false.
	Editable bool
	// Approval is the Jira Service Management approval the status configures.
	Approval    *workflow.ApprovalConfiguration
	X           int
	Y           int
	Transitions []workflowTransitionView
}

type workflowEdgeView struct {
	FromID string
	ToID   string
}

type workflowEditorData struct {
	Workflow  workflow.Workflow
	Nodes     []workflowNodeView
	Edges     []workflowEdgeView
	MapWidth  int
	MapHeight int
	Statuses  []models.Status
	Projects  []*models.Project
	Assigned  []*models.Project
	// Initial and Global are the transitions that start from no status.
	Initial  *workflowTransitionView
	Global   []workflowTransitionView
	Webhooks []*models.Webhook
	Events   []store.NotificationEventDefinition
	// ApproverFields are the user picker fields a status approval can name.
	ApproverFields []*models.CustomField
	// AgentAccounts are the app accounts a transition's post function can ask
	// to run.
	AgentAccounts []*models.User
	// TransitionFields are the custom fields a transition's rules can name
	// beside the system fields. A transition screen is not among them, because
	// the transition dialog renders only system field controls.
	TransitionFields []*models.CustomField
	// Screens are the screens a transition can collect its fields on.
	Screens   []*models.Screen
	CanEdit   bool
	CanAssign bool
	// Saved carries what the last action did, which the page's own redirects
	// pass back the way the scheme editor's do.
	Saved string
}

type statusDirectoryData struct {
	Items        []store.StatusUsage
	Projects     []*models.Project
	ProjectNames map[string]string
	CanEdit      bool
	Saved        string
	Blocked      string
	// Translations is what each status is called in the site's other
	// languages, by status id. A status is read as often as a work type is,
	// and the API has always translated it.
	Translations map[string]metadataTranslationCard
}

type workflowSchemeCard struct {
	Scheme              workflow.Scheme
	DefaultWorkflowName string
	Projects            []*models.Project
}

type workflowSchemesData struct {
	Schemes   []workflowSchemeCard
	Workflows []workflow.Workflow
	CanCreate bool
	// Saved and Error are what the page says after a scheme is created or
	// deleted, including why a deletion was refused.
	Saved string
	Error string
}

type workflowSchemeMappingView struct {
	IssueType  models.IssueType
	WorkflowID string
}

type workflowSchemeEditorData struct {
	Scheme              workflow.Scheme
	DefaultWorkflowName string
	Workflows           []workflow.Workflow
	Mappings            []workflowSchemeMappingView
	Projects            []*models.Project
	Assigned            []*models.Project
	PreviewProject      *models.Project
	Impact              []workflowSchemeImpactView
	CanEdit             bool
	Saved               string
	Error               string
}

type workflowSchemeImpactView struct {
	IssueTypeID    string
	Status         models.Status
	IssueCount     int
	TargetStatuses []models.Status
}

func (h *Handler) ProjectsPage(w http.ResponseWriter, r *http.Request) {
	if h.AnonymousAccess && !authn.PresentsCredentials(r) {
		h.serveAnonymousCollection(w, r, "")
		return
	}
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	viewState := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if viewState == "" {
		viewState = "active"
	}
	isAdmin, err := h.Store.IsAdmin(r.Context(), wsID, user.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	var projects []*models.Project
	switch viewState {
	case "active":
		projects, err = h.Store.ProjectsWithPermissions(r.Context(), wsID, user.ID, []string{"BROWSE_PROJECTS"})
	case "archived":
		if !isAdmin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		projects, err = h.Store.ProjectsByLifecycle(r.Context(), wsID, store.ProjectLifecycleArchived)
	case "trash":
		if !isAdmin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		projects, err = h.Store.ProjectsByLifecycle(r.Context(), wsID, store.ProjectLifecycleTrashed)
	default:
		http.Error(w, "unknown project view", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	workflows, err := h.Store.ListWorkflows(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	workflowNames := make(map[string]string, len(workflows))
	for _, item := range workflows {
		workflowNames[item.ID] = item.Name
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	match := strings.ToLower(query)
	projectIDs := make([]string, 0, len(projects))
	displayed := make([]*models.Project, 0, len(projects))
	for _, project := range projects {
		if strings.Contains(strings.ToLower(project.Name), match) || strings.Contains(strings.ToLower(project.Key), match) {
			projectIDs = append(projectIDs, project.ID)
			displayed = append(displayed, project)
		}
	}
	var issueCounts map[string]int
	var boards map[string]store.ProjectBoardSummary
	if viewState == "active" {
		issueCounts, err = h.Store.DirectoryIssueCounts(r.Context(), wsID, user.ID, projectIDs)
		if err == nil {
			boards, err = h.Store.ProjectBoardSummaries(r.Context(), wsID, projectIDs)
		}
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}
	data := projectsPageData{Projects: make([]projectDirectoryCard, 0, len(displayed)), CanCreate: isAdmin, ViewState: viewState, Query: query, Notice: r.URL.Query().Get("notice"), Error: r.URL.Query().Get("error")}
	for _, project := range displayed {
		board := boards[project.ID]
		issueCount, boardCount := issueCounts[project.ID], board.Count
		if viewState != "active" {
			issueCount, boardCount, err = h.Store.ProjectStoredCounts(r.Context(), wsID, project.ID)
			if err != nil {
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
		}
		workflowName := workflowNames[project.WorkflowID]
		if workflowName == "" {
			workflowName = workflow.Default().Name
		}
		card := projectDirectoryCard{Project: project, IssueCount: issueCount, WorkflowName: workflowName, BoardCount: boardCount, PrimaryBoardID: board.PrimaryID}
		if project.LifecycleActor != "" {
			actor, actorErr := h.Store.MemberByID(r.Context(), wsID, project.LifecycleActor)
			if actorErr == nil {
				card.LifecycleActorName = actor.DisplayName
			}
		}
		if project.TrashedAt != "" {
			if trashedAt, parseErr := time.Parse(time.RFC3339, project.TrashedAt); parseErr == nil {
				card.DeleteAfter = trashedAt.Add(60 * 24 * time.Hour).Format(h.siteLook(r, wsID).DateDay)
			}
		}
		data.Projects = append(data.Projects, card)
	}
	h.writeWorkspacePage(w, r, "page_projects", user, wsID, data, "projects", "")
}

func (h *Handler) ProjectOverview(w http.ResponseWriter, r *http.Request, idOrKey string) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	project, err := h.Store.ProjectByIDOrKey(r.Context(), wsID, idOrKey)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	allowed, err := h.Store.HasProjectPermission(r.Context(), wsID, user.ID, project.ID, "", "BROWSE_PROJECTS")
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	if err = h.Store.RecordProjectView(r.Context(), wsID, user.ID, project.ID); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	issues, err := h.Store.IssuesByProject(r.Context(), wsID, project.ID, user.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	allBoards, err := h.Store.BoardsByWorkspace(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	boards := make([]*models.Board, 0)
	for _, board := range allBoards {
		if board.ProjectID == project.ID {
			boards = append(boards, board)
		}
	}
	wf, err := h.Store.WorkflowForProject(r.Context(), project.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	var primaryBoard *models.Board
	if len(boards) > 0 {
		primaryBoard = boards[0]
	}
	if len(issues) > 10 {
		issues = issues[:10]
	}
	h.writeWorkspacePage(w, r, "page_project_overview", user, wsID, projectOverviewData{
		Project: project, Issues: issues, Boards: boards, PrimaryBoard: primaryBoard, Workflow: wf,
	}, "project-overview", project.ID)
}

func (h *Handler) PeoplePage(w http.ResponseWriter, r *http.Request) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	people, err := h.Store.MembersByWorkspace(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.writeWorkspacePage(w, r, "page_people", user, wsID, peoplePageData{People: people}, "people", "")
}

func (h *Handler) SelfProfile(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/people/"+user.ID, http.StatusSeeOther)
}

func (h *Handler) ProfilePage(w http.ResponseWriter, r *http.Request, accountID string) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	data, err := h.buildProfileData(r, user, wsID, accountID)
	if err != nil {
		if errors.Is(err, errProfileNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.writeWorkspacePage(w, r, "page_profile", user, wsID, data, "people", "")
}

// passkeyView is one security key as the profile page lists it.
type passkeyView struct {
	ID, Label, Added, LastUsed string
	UserVerified               bool
}

// errProfileNotFound is a profile the reader cannot see, or that is not there.
var errProfileNotFound = errors.New("profile not found")

// buildProfileData reads everything the profile page shows. The signed-in
// person's own profile carries more -- their preferences, their linked
// identities and their API tokens -- and only for themselves.
func (h *Handler) buildProfileData(r *http.Request, user *models.User, wsID, accountID string) (profilePageData, error) {
	profile, err := h.Store.MemberByID(r.Context(), wsID, accountID)
	if err != nil {
		return profilePageData{}, errProfileNotFound
	}
	assigned, err := h.Store.IssuesAssignedToUser(r.Context(), wsID, profile.ID, user.ID)
	if err != nil {
		return profilePageData{}, err
	}
	reported, err := h.Store.IssuesReportedByUser(r.Context(), wsID, profile.ID, user.ID)
	if err != nil {
		return profilePageData{}, err
	}
	data := profilePageData{Profile: profile, Self: profile.ID == user.ID, Assigned: assigned, Reported: reported, Saved: r.URL.Query().Get("saved")}
	appModules, err := h.Store.AppModulesByLocation(r.Context(), wsID, "jira.profile")
	if err != nil {
		return profilePageData{}, err
	}
	facts := h.appConditionFactsFor(r.Context(), wsID, user, nil, nil)
	for _, module := range appModules {
		if appModuleShown(module, facts) {
			data.AppModules = append(data.AppModules, module)
		}
	}
	if !data.Self {
		return data, nil
	}
	if data.NotifyOwnChanges, err = h.Store.UserPreferenceEnabled(r.Context(), wsID, user.ID, store.UserPreferenceNotifyOwnChanges, false); err != nil {
		return profilePageData{}, err
	}
	autowatchDisabled, err := h.Store.UserPreferenceEnabled(r.Context(), wsID, user.ID, store.UserPreferenceAutowatchDisabled, false)
	if err != nil {
		return profilePageData{}, err
	}
	data.Autowatch = !autowatchDisabled
	wikiAutowatchDisabled, err := h.Store.UserPreferenceEnabled(r.Context(), wsID, user.ID, store.UserPreferenceWikiAutowatchDisabled, false)
	if err != nil {
		return profilePageData{}, err
	}
	data.WikiAutowatch = !wikiAutowatchDisabled
	data.Locale = h.Store.LocaleForUser(r.Context(), wsID, user.ID)
	if data.Locales, err = h.Store.TranslatedLocales(r.Context(), wsID); err != nil {
		return profilePageData{}, err
	}
	if data.APITokens, err = h.Store.APITokensForUser(r.Context(), user.ID); err != nil {
		return profilePageData{}, err
	}
	// The form opens on a year out, which is the longest a token may live.
	// A day is UTC here, as it is where the ceiling is checked and where the
	// chosen day is turned into an instant; a local day would offer a date
	// the server refuses whenever the two calendars disagree.
	data.DefaultExpiry = time.Now().UTC().AddDate(1, 0, 0).Format("2006-01-02")
	policy, err := h.Store.AuthenticationPolicyForUser(r.Context(), user.ID)
	if err != nil {
		return profilePageData{}, err
	}
	data.PasswordMinimum = policy.PasswordMinimum()
	data.PasswordManaged = policy.Enforced && policy.EnforceSSO
	enrolment, err := h.Store.TwoStep(r.Context(), user.ID)
	if err != nil {
		return profilePageData{}, err
	}
	data.TwoStepConfigured = h.ProviderSecrets != nil
	data.TwoStepConfirmed = enrolment.Confirmed
	data.TwoStepPending = len(enrolment.Secret) > 0 && !enrolment.Confirmed
	data.TwoStepCodesLeft = enrolment.RecoveryCodesLeft
	keys, err := h.Store.WebAuthnCredentials(r.Context(), user.ID)
	if err != nil {
		return profilePageData{}, err
	}
	for _, key := range keys {
		view := passkeyView{ID: key.ID, Label: key.Label, UserVerified: key.UserVerified, Added: key.CreatedAt.UTC().Format("2006-01-02")}
		if key.LastUsedAt != nil {
			view.LastUsed = key.LastUsedAt.UTC().Format("2006-01-02")
		}
		data.Passkeys = append(data.Passkeys, view)
	}
	data.TokenRequestID = store.NewID("tkreq")
	identities, err := h.Store.OIDCIdentitiesByUser(r.Context(), user.ID)
	if err != nil {
		return profilePageData{}, err
	}
	byIssuer := make(map[string]store.OIDCIdentity, len(identities))
	for _, identity := range identities {
		byIssuer[identity.Issuer] = identity
	}
	for _, provider := range h.loginProviders() {
		identity, connected := byIssuer[provider.Issuer]
		view := profileIdentityView{
			ProviderKey: provider.Key, DisplayName: provider.DisplayName, Issuer: provider.Issuer,
			Subject: identity.Subject, Email: identity.Email, Connected: connected, CanUnlink: connected && len(identities) > 1,
		}
		if connected {
			view.CreatedAt = identity.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		data.Identities = append(data.Identities, view)
		delete(byIssuer, provider.Issuer)
	}
	for _, identity := range identities {
		if _, unknown := byIssuer[identity.Issuer]; !unknown {
			continue
		}
		data.Identities = append(data.Identities, profileIdentityView{
			DisplayName: "External provider", Issuer: identity.Issuer, Subject: identity.Subject, Email: identity.Email,
			CreatedAt: identity.CreatedAt.UTC().Format("2006-01-02 15:04 UTC"), Connected: true,
		})
	}
	return data, nil
}

// CreateAPIToken mints one of the signed-in person's own API tokens and
// answers with the page carrying the secret. It answers rather than redirects
// because the secret exists once: a redirect would either lose it or carry it
// in a URL, where it would outlive the response in history and logs.
func (h *Handler) CreateAPIToken(w http.ResponseWriter, r *http.Request) {
	user, _, ok := h.pageContext(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	var expiresAt *time.Time
	if value := strings.TrimSpace(r.PostFormValue("expiresOn")); value != "" {
		parsed, err := time.Parse("2006-01-02", value)
		if err != nil {
			h.profileWithTokenError(w, r, user, "An expiry is a date, as YYYY-MM-DD.")
			return
		}
		// The whole of the chosen day belongs to the token.
		last := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 23, 59, 59, 0, time.UTC)
		expiresAt = &last
	}
	plain, _, err := h.Store.CreateUserAPIToken(r.Context(), user.ID, r.PostFormValue("label"),
		r.PostFormValue("requestId"), expiresAt, authn.NewAPIToken)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAPITokenAlreadyCreated):
			// The page that made the token was reloaded. Nothing new is
			// minted, and the secret cannot be shown again -- only its hash
			// was kept -- so the page says so rather than pretending.
			h.profilePageWith(w, r, user, func(data *profilePageData) {
				data.TokenNotice = "That token was already created, and its secret was shown once. Revoke it and create another if it was not copied."
			}, http.StatusOK)
		case errors.Is(err, store.ErrAPITokenValidation):
			h.profileWithTokenError(w, r, user, strings.TrimPrefix(err.Error(), store.ErrAPITokenValidation.Error()+": "))
		default:
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	h.profilePageWith(w, r, user, func(data *profilePageData) { data.NewAPIToken = plain }, http.StatusOK)
}

// RevokeAPIToken deletes one of the signed-in person's own tokens.
func (h *Handler) RevokeAPIToken(w http.ResponseWriter, r *http.Request) {
	user, _, ok := h.pageContext(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	if err := h.Store.DeleteUserAPIToken(r.Context(), user.ID, r.PathValue("token")); err != nil {
		if errors.Is(err, store.ErrAPITokenValidation) {
			h.profileWithTokenError(w, r, user, strings.TrimPrefix(err.Error(), store.ErrAPITokenValidation.Error()+": "))
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	redirectLocal(w, r, "/people/"+url.PathEscape(user.ID)+"?saved=token-revoked#api-tokens")
}

// profileWithTokenError re-renders the profile carrying what went wrong, so
// the label and the expiry the person typed are still in front of them.
func (h *Handler) profileWithTokenError(w http.ResponseWriter, r *http.Request, user *models.User, message string) {
	h.profilePageWith(w, r, user, func(data *profilePageData) { data.TokenError = message }, http.StatusBadRequest)
}

// profilePageWith renders the signed-in person's own profile with one field
// set that only the request being answered knows: the secret just minted, or
// why a token could not be made.
func (h *Handler) profilePageWith(w http.ResponseWriter, r *http.Request, user *models.User, adjust func(*profilePageData), status int) {
	wsID, ok := h.memberWorkspace(r, user)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	data, err := h.buildProfileData(r, user, wsID, user.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	adjust(&data)
	h.writeWorkspacePageStatus(w, r, "page_profile", user, wsID, data, "people", "", status)
}

// ChangePassword replaces the signed-in person's own password. The page they
// typed it on answers, because what went wrong is a rule they can meet on the
// next try rather than something to carry in a URL.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	user, _, ok := h.pageContext(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	current, next := r.PostFormValue("currentPassword"), r.PostFormValue("newPassword")
	if next != r.PostFormValue("confirmPassword") {
		h.profileWithPasswordError(w, r, user, "The new password and its confirmation are different.")
		return
	}
	session := ""
	if cookie, err := r.Cookie(sessionCookieName()); err == nil {
		session = cookie.Value
	}
	err := authn.ChangePassword(r.Context(), h.Store, user.ID, current, next, session)
	var refused authn.ErrPasswordRefused
	switch {
	case err == nil:
		http.Redirect(w, r, "/people/"+url.PathEscape(user.ID)+"?saved="+url.QueryEscape("Password changed, and every other session ended"), http.StatusSeeOther)
	case errors.Is(err, authn.ErrSSORequired):
		h.profileWithPasswordError(w, r, user, "Your organization signs this account in through its identity provider, so it has no password to change.")
	case errors.As(err, &refused):
		h.profileWithPasswordError(w, r, user, refused.Reason)
	case errors.Is(err, authn.ErrUnauthorized):
		h.profileWithPasswordError(w, r, user, "That is not your current password.")
	default:
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (h *Handler) profileWithPasswordError(w http.ResponseWriter, r *http.Request, user *models.User, message string) {
	h.profilePageWith(w, r, user, func(data *profilePageData) { data.PasswordError = message }, http.StatusBadRequest)
}

// UpdateNotificationPreferences saves the signed-in person's personal
// notification settings: whether their own changes notify them, and whether
// work items and wiki content they create or comment on are watched
// automatically.
func (h *Handler) UpdateNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	ownChanges, autowatch := r.PostFormValue("ownChanges"), r.PostFormValue("autowatch")
	wikiAutowatch := r.PostFormValue("wikiAutowatch")
	if (ownChanges != "true" && ownChanges != "false") || (autowatch != "enabled" && autowatch != "disabled") || (wikiAutowatch != "enabled" && wikiAutowatch != "disabled") {
		http.Error(w, "choose a setting for your own changes and for both autowatch settings", http.StatusBadRequest)
		return
	}
	if err := h.Store.SetUserPreference(r.Context(), wsID, user.ID, store.UserPreferenceNotifyOwnChanges, ownChanges); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := h.Store.SetUserPreference(r.Context(), wsID, user.ID, store.UserPreferenceAutowatchDisabled, strconv.FormatBool(autowatch == "disabled")); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := h.Store.SetUserPreference(r.Context(), wsID, user.ID, store.UserPreferenceWikiAutowatchDisabled, strconv.FormatBool(wikiAutowatch == "disabled")); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/people/"+url.PathEscape(user.ID)+"?saved="+url.QueryEscape("Notification preferences saved"), http.StatusSeeOther)
}

// UpdateLanguage saves which of the site's languages this person reads it in.
// The site's own words stay what the site calls them: what changes is the
// word on the page, as it does in Jira.
func (h *Handler) UpdateLanguage(w http.ResponseWriter, r *http.Request) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	locale := store.NormalizeLocale(r.PostFormValue("locale"))
	back := "/people/" + url.PathEscape(user.ID)
	if locale == "" {
		if err := h.Store.DeleteUserPreference(r.Context(), wsID, user.ID, store.UserPreferenceLocaleKey); err != nil && !errors.Is(err, store.ErrPeopleNotFound) {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, back+"?saved="+url.QueryEscape("Reading the site in its own language"), http.StatusSeeOther)
		return
	}
	// A language nobody has translated the site into would leave every name
	// as it is, which reads as a setting that did nothing.
	locales, err := h.Store.TranslatedLocales(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !slices.Contains(locales, locale) {
		http.Error(w, "This site has not been translated into that language.", http.StatusBadRequest)
		return
	}
	if err := h.Store.SetUserPreference(r.Context(), wsID, user.ID, store.UserPreferenceLocaleKey, locale); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, back+"?saved="+url.QueryEscape("Reading the site in "+locale), http.StatusSeeOther)
}

func (h *Handler) UnlinkIdentityProvider(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	provider, _ := h.identityProvider(r)
	if provider == nil {
		http.NotFound(w, r)
		return
	}
	currentIssuer := ""
	if cookie, err := r.Cookie(sessionCookieName()); err == nil {
		_, currentIssuer, _ = h.Store.IdentityProviderSession(r.Context(), authn.SessionHash(cookie.Value))
	}
	if err := h.Store.UnlinkOIDCIdentity(r.Context(), user.ID, provider.issuer); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrAdminConflict) {
			status = http.StatusConflict
		} else if errors.Is(err, store.ErrAdminNotFound) {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	if currentIssuer == provider.issuer {
		authn.ClearSessionCookie(w)
		http.Redirect(w, r, "/signed-out", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/people/"+url.PathEscape(user.ID)+"?saved="+url.QueryEscape(provider.displayName+" disconnected"), http.StatusSeeOther)
}

func (h *Handler) WorkflowsPage(w http.ResponseWriter, r *http.Request) {
	// Site administrators and project administrators read this directory; a
	// plain member is refused rather than shown the site's configuration.
	user, wsID, ok := h.requireConfigurationReader(w, r)
	if !ok {
		return
	}
	items, err := h.Store.ListWorkflows(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	projects, err := h.Store.ProjectsByWorkspace(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	cards := make([]workflowDirectoryCard, 0, len(items))
	for _, item := range items {
		card := workflowDirectoryCard{Workflow: item}
		for _, project := range projects {
			if project.WorkflowID == item.ID || (project.WorkflowID == "" && item.ID == workflow.Default().ID) {
				card.Projects = append(card.Projects, project)
			}
		}
		cards = append(cards, card)
	}
	administered, admin, err := h.administeredProjects(r, wsID, user.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.writeWorkspacePage(w, r, "page_workflows", user, wsID, workflowsPageData{
		Workflows: cards, Projects: administered, CanCreate: admin || len(administered) > 0, CanCreateGlobal: admin,
	}, "workflows", "")
}

func (h *Handler) StatusesPage(w http.ResponseWriter, r *http.Request) {
	// Site administrators and project administrators read this directory; a
	// plain member is refused rather than shown the site's configuration.
	user, workspaceID, ok := h.requireConfigurationReader(w, r)
	if !ok {
		return
	}
	items, err := h.Store.StatusDirectory(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	projects, err := h.Store.ProjectsByWorkspace(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	projectNames := make(map[string]string, len(projects))
	for _, project := range projects {
		projectNames[project.ID] = project.Name
	}
	admin, _ := h.Store.IsAdmin(r.Context(), workspaceID, user.ID)
	held, err := h.Store.IssueMetadataTranslations(r.Context(), workspaceID, "status")
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	named := make(map[string]string, len(items))
	for _, item := range items {
		named[item.Status.ID] = item.Status.Name
	}
	h.writeWorkspacePage(w, r, "page_statuses", user, workspaceID, statusDirectoryData{
		Items: items, Projects: projects, ProjectNames: projectNames, CanEdit: admin, Saved: r.URL.Query().Get("saved"), Blocked: r.URL.Query().Get("blocked"),
		Translations: metadataTranslationCards("status", "/settings/statuses", named, held),
	}, "statuses", "")
}

func (h *Handler) WorkflowSchemesPage(w http.ResponseWriter, r *http.Request) {
	// Site administrators and project administrators read this directory; a
	// plain member is refused rather than shown the site's configuration.
	user, workspaceID, ok := h.requireConfigurationReader(w, r)
	if !ok {
		return
	}
	schemes, err := h.Store.ListWorkflowSchemes(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	workflows, err := h.Store.ListGlobalWorkflows(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	workflowNames := make(map[string]string, len(workflows))
	for _, item := range workflows {
		workflowNames[item.ID] = item.Name
	}
	data := workflowSchemesData{Workflows: workflows, Saved: r.URL.Query().Get("saved"), Error: r.URL.Query().Get("error")}
	data.CanCreate, _ = h.Store.IsAdmin(r.Context(), workspaceID, user.ID)
	for _, scheme := range schemes {
		projects, err := h.Store.ProjectsForWorkflowScheme(r.Context(), workspaceID, scheme.ID)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		data.Schemes = append(data.Schemes, workflowSchemeCard{Scheme: scheme, DefaultWorkflowName: workflowNames[scheme.DefaultWorkflowID], Projects: projects})
	}
	h.writeWorkspacePage(w, r, "page_workflow_schemes", user, workspaceID, data, "workflow-schemes", "")
}

func (h *Handler) WorkflowSchemePage(w http.ResponseWriter, r *http.Request, schemeID string) {
	// Site administrators and project administrators read this directory; a
	// plain member is refused rather than shown the site's configuration.
	user, workspaceID, ok := h.requireConfigurationReader(w, r)
	if !ok {
		return
	}
	scheme, err := h.Store.WorkflowSchemeByID(r.Context(), workspaceID, schemeID, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	workflows, err := h.Store.ListGlobalWorkflows(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	issueTypes, err := h.Store.IssueTypes(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	projects, err := h.Store.ProjectsByWorkspace(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	assigned, err := h.Store.ProjectsForWorkflowScheme(r.Context(), workspaceID, schemeID)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	data := workflowSchemeEditorData{Scheme: scheme, Workflows: workflows, Projects: projects, Assigned: assigned, Saved: r.URL.Query().Get("saved"), Error: r.URL.Query().Get("error")}
	data.CanEdit, _ = h.Store.IsAdmin(r.Context(), workspaceID, user.ID)
	for _, item := range workflows {
		if item.ID == scheme.DefaultWorkflowID {
			data.DefaultWorkflowName = item.Name
		}
	}
	for _, issueType := range issueTypes {
		data.Mappings = append(data.Mappings, workflowSchemeMappingView{IssueType: issueType, WorkflowID: scheme.IssueTypeMappings[issueType.ID]})
	}
	if projectID := r.URL.Query().Get("project"); projectID != "" {
		project, err := h.Store.ProjectByIDOrKey(r.Context(), workspaceID, projectID)
		if err != nil {
			data.Error = "Project not found."
		} else {
			data.PreviewProject = project
			impacts, impactErr := h.Store.WorkflowSchemeImpact(r.Context(), workspaceID, project.ID, schemeID, false)
			err = impactErr
			if err != nil {
				http.Error(w, "internal error", 500)
				return
			}
			statuses, err := h.Store.StatusesForProject(r.Context(), workspaceID, project.ID, true)
			if err != nil {
				http.Error(w, "internal error", 500)
				return
			}
			for _, impact := range impacts {
				allowed := workflowStatusIDs(impact.TargetWorkflow)
				view := workflowSchemeImpactView{IssueTypeID: impact.IssueTypeID, Status: impact.Status, IssueCount: impact.IssueCount}
				for _, status := range statuses {
					if allowed[status.ID] {
						view.TargetStatuses = append(view.TargetStatuses, status)
					}
				}
				data.Impact = append(data.Impact, view)
			}
		}
	}
	h.writeWorkspacePage(w, r, "page_workflow_scheme", user, workspaceID, data, "workflow-schemes", "")
}

func (h *Handler) CreateWorkflowScheme(w http.ResponseWriter, r *http.Request) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	scheme, err := h.Store.CreateWorkflowScheme(r.Context(), workspaceID, user.ID, workflow.Scheme{Name: r.PostFormValue("name"), Description: r.PostFormValue("description"), DefaultWorkflowID: r.PostFormValue("default_workflow")})
	if err != nil {
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(scheme.ID), http.StatusSeeOther)
}

// DeleteWorkflowScheme removes a workflow scheme no project uses. The site's
// default scheme stays, and a scheme a project still routes through says so
// rather than disappearing.
func (h *Handler) DeleteWorkflowScheme(w http.ResponseWriter, r *http.Request, schemeID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	err := h.Store.DeleteWorkflowScheme(r.Context(), workspaceID, user.ID, schemeID)
	if errors.Is(err, store.ErrAdminConflict) || errors.Is(err, store.ErrAdminValidation) {
		message := strings.TrimSpace(strings.TrimPrefix(err.Error(), store.ErrAdminConflict.Error()+":"))
		message = strings.TrimSpace(strings.TrimPrefix(message, store.ErrAdminValidation.Error()+":"))
		http.Redirect(w, r, "/settings/workflow-schemes?error="+url.QueryEscape(message), http.StatusSeeOther)
		return
	}
	if err != nil {
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/workflow-schemes?saved="+url.QueryEscape("Scheme deleted"), http.StatusSeeOther)
}

func (h *Handler) SaveWorkflowSchemeDraft(w http.ResponseWriter, r *http.Request, schemeID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	scheme, err := h.Store.WorkflowSchemeByID(r.Context(), workspaceID, schemeID, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	scheme.Name, scheme.Description, scheme.DefaultWorkflowID = r.PostFormValue("name"), r.PostFormValue("description"), r.PostFormValue("default_workflow")
	scheme.IssueTypeMappings = make(map[string]string)
	issueTypes, err := h.Store.IssueTypes(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	for _, issueType := range issueTypes {
		if workflowID := r.PostFormValue("issue_type_" + issueType.ID); workflowID != "" {
			scheme.IssueTypeMappings[issueType.ID] = workflowID
		}
	}
	// An inactive scheme changes directly; a scheme projects use keeps its
	// published routing until its draft is published.
	draft, err := h.Store.UpdateWorkflowScheme(r.Context(), workspaceID, user.ID, scheme, true)
	if errors.Is(err, store.ErrAdminValidation) {
		http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(schemeID)+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	if err != nil {
		statusAdminError(w, err)
		return
	}
	message := "Scheme saved"
	if draft {
		message = "Draft saved"
	}
	http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(schemeID)+"?saved="+url.QueryEscape(message), http.StatusSeeOther)
}

// CopyWorkflowScheme makes a scheme an administrator can change without
// touching the one projects are running, which is what every other scheme
// page offers.
func (h *Handler) CopyWorkflowScheme(w http.ResponseWriter, r *http.Request, schemeID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	copied, err := h.Store.CopyWorkflowScheme(r.Context(), workspaceID, user.ID, schemeID)
	if err != nil {
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(copied.ID)+"?saved="+url.QueryEscape(copied.Name+" created"), http.StatusSeeOther)
}

func (h *Handler) FinishWorkflowSchemeDraft(w http.ResponseWriter, r *http.Request, schemeID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	action := r.PostFormValue("action")
	var err error
	switch action {
	case "publish":
		err = h.Store.PublishWorkflowSchemeDraft(r.Context(), workspaceID, user.ID, schemeID)
	case "discard":
		err = h.Store.DiscardWorkflowSchemeDraft(r.Context(), workspaceID, user.ID, schemeID)
	default:
		http.Error(w, "action must be publish or discard", http.StatusBadRequest)
		return
	}
	if err != nil {
		if errors.Is(err, store.ErrAdminConflict) {
			http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(schemeID)+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(schemeID)+"?saved="+url.QueryEscape("Scheme "+map[string]string{"publish": "published", "discard": "draft discarded"}[action]), http.StatusSeeOther)
}

func (h *Handler) AssignWorkflowScheme(w http.ResponseWriter, r *http.Request, schemeID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	projectID := r.PostFormValue("project")
	project, err := h.Store.ProjectByIDOrKey(r.Context(), workspaceID, projectID)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	impacts, err := h.Store.WorkflowSchemeImpact(r.Context(), workspaceID, project.ID, schemeID, false)
	if err != nil {
		statusAdminError(w, err)
		return
	}
	mappings := make([]store.WorkflowStatusMapping, 0, len(impacts))
	for _, impact := range impacts {
		mappings = append(mappings, store.WorkflowStatusMapping{
			IssueTypeID: impact.IssueTypeID, OldStatusID: impact.Status.ID,
			NewStatusID: r.PostFormValue("mapping_" + impact.IssueTypeID + "_" + impact.Status.ID),
		})
	}
	if err := h.Store.SwitchWorkflowScheme(r.Context(), workspaceID, user.ID, project.ID, schemeID, mappings); err != nil {
		if errors.Is(err, store.ErrAdminConflict) {
			http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(schemeID)+"?project="+url.QueryEscape(projectID)+"&error="+url.QueryEscape("Assignment blocked until incompatible statuses are migrated."), http.StatusSeeOther)
			return
		}
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/workflow-schemes/"+url.PathEscape(schemeID)+"?saved="+url.QueryEscape("Project assigned"), http.StatusSeeOther)
}

func statusForm(r *http.Request) models.Status {
	return models.Status{
		ID: r.PostFormValue("id"), Name: r.PostFormValue("name"),
		Description: r.PostFormValue("description"), Category: r.PostFormValue("category"), ProjectID: r.PostFormValue("project"),
	}
}

func statusAdminError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	if errors.Is(err, store.ErrAdminValidation) {
		code = http.StatusBadRequest
	} else if errors.Is(err, store.ErrAdminConflict) {
		code = http.StatusConflict
	} else if errors.Is(err, store.ErrAdminNotFound) {
		code = http.StatusNotFound
	}
	http.Error(w, err.Error(), code)
}

func (h *Handler) CreateStatus(w http.ResponseWriter, r *http.Request) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	// The page also names a status in another language, which is the same
	// form action every other metadata page carries.
	if handled, notice, err := h.metadataTranslationAction(r, workspaceID, user.ID, "status"); handled {
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/settings/statuses?saved="+url.QueryEscape(notice), http.StatusSeeOther)
		return
	}
	status, err := h.Store.CreateStatus(r.Context(), workspaceID, user.ID, statusForm(r))
	if err != nil {
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/statuses?saved="+url.QueryEscape(status.Name+" created"), http.StatusSeeOther)
}

func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request, statusID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	status := statusForm(r)
	status.ID = statusID
	if err := h.Store.UpdateStatus(r.Context(), workspaceID, user.ID, status); err != nil {
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/statuses?saved="+url.QueryEscape(status.Name+" updated"), http.StatusSeeOther)
}

func (h *Handler) DeleteStatus(w http.ResponseWriter, r *http.Request, statusID string) {
	user, workspaceID, ok := h.requireAdminPage(w, r)
	if !ok {
		return
	}
	if err := h.Store.DeleteStatus(r.Context(), workspaceID, user.ID, statusID); err != nil {
		if errors.Is(err, store.ErrAdminConflict) {
			http.Redirect(w, r, "/settings/statuses?blocked="+url.QueryEscape(statusID), http.StatusSeeOther)
			return
		}
		statusAdminError(w, err)
		return
	}
	http.Redirect(w, r, "/settings/statuses?saved="+url.QueryEscape("Status deleted"), http.StatusSeeOther)
}

func (h *Handler) WorkflowPage(w http.ResponseWriter, r *http.Request, id string) {
	// A person who does not administer the site still reads the workflow their
	// project follows; the authoring endpoints behind this page refuse her.
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return
	}
	wf, err := h.Store.WorkflowDraftByID(r.Context(), wsID, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var statuses []models.Status
	if wf.ProjectID == "" {
		statuses, err = h.Store.StatusesForWorkspace(r.Context(), wsID)
	} else {
		statuses, err = h.Store.StatusesForProject(r.Context(), wsID, wf.ProjectID, true)
	}
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	sort.SliceStable(statuses, func(i, j int) bool {
		return workflowStatusOrder(statuses[i].Category) < workflowStatusOrder(statuses[j].Category)
	})
	projects, err := h.Store.ProjectsByWorkspace(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if wf.ProjectID != "" {
		projectScoped := projects[:0]
		for _, project := range projects {
			if project.ID == wf.ProjectID {
				projectScoped = append(projectScoped, project)
			}
		}
		projects = projectScoped
	}
	webhooks, err := h.Store.Webhooks(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	activeWebhooks := webhooks[:0]
	for _, webhook := range webhooks {
		if webhook.Active {
			activeWebhooks = append(activeWebhooks, webhook)
		}
	}
	events, err := h.Store.IssueEvents(r.Context(), wsID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	nodes, edges, mapWidth, mapHeight := workflowDesignerMap(wf, statuses)
	var initial *workflowTransitionView
	global := []workflowTransitionView{}
	for _, transition := range wf.Transitions {
		view := workflowTransitionView{ID: transition.ID, Name: transition.Name, ScreenFields: transition.ScreenFields(), RuleSummary: workflowRuleSummary(transition)}
		for _, status := range statuses {
			if status.ID == transition.To {
				view.To = status
			}
		}
		switch transition.Kind() {
		case workflow.TransitionInitial:
			initial = &view
		case workflow.TransitionGlobal:
			global = append(global, view)
		}
	}
	assigned := make([]*models.Project, 0)
	for _, project := range projects {
		if project.WorkflowID == wf.ID || (project.WorkflowID == "" && wf.ID == workflow.Default().ID) {
			assigned = append(assigned, project)
		}
	}
	canAdminister := h.canAdministerWorkflow(r, wsID, user.ID, wf)
	fields, err := h.Store.CustomFieldsForWorkspace(r.Context(), wsID)
	if err != nil {
		http.Error(w, "Could not load custom fields.", http.StatusInternalServerError)
		return
	}
	agentAccounts, err := h.Store.WorkspaceAgentAccounts(r.Context(), wsID)
	if err != nil {
		http.Error(w, "Could not load agent accounts.", http.StatusInternalServerError)
		return
	}
	screens, err := h.Store.Screens(r.Context(), wsID, store.ScreenFilter{})
	if err != nil {
		http.Error(w, "Could not load screens.", http.StatusInternalServerError)
		return
	}
	approverFields := make([]*models.CustomField, 0)
	for _, field := range fields {
		if field.Type == models.CustomFieldUser || field.Type == models.CustomFieldMultiUser {
			approverFields = append(approverFields, field)
		}
	}
	h.writeWorkspacePage(w, r, "page_workflow", user, wsID, workflowEditorData{
		Workflow: wf, Initial: initial, Global: global, Nodes: nodes, Edges: edges, MapWidth: mapWidth, MapHeight: mapHeight, Statuses: statuses, Projects: projects, Assigned: assigned, Webhooks: activeWebhooks, Events: events, ApproverFields: approverFields, TransitionFields: fields, Screens: screens, AgentAccounts: agentAccounts,
		CanEdit: canAdminister && wf.ID != workflow.Default().ID, CanAssign: canAdminister, Saved: r.URL.Query().Get("saved"),
	}, "workflows", "")
}

func (h *Handler) SaveWorkflowLayout(w http.ResponseWriter, r *http.Request, workflowID string) {
	_, workspaceID, wf, ok := h.requireWorkflowAdminPage(w, r, workflowID)
	if !ok || !parseForm(w, r) {
		return
	}
	x, xErr := strconv.ParseFloat(r.PostFormValue("x"), 64)
	y, yErr := strconv.ParseFloat(r.PostFormValue("y"), 64)
	if xErr != nil || yErr != nil || math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) || x < 0 || x > 10000 || y < 0 || y > 10000 {
		http.Error(w, "workflow coordinates must be between 0 and 10000", http.StatusBadRequest)
		return
	}
	statusID := r.PostFormValue("status")
	referenced := workflowStatusIDs(wf)
	if !referenced[statusID] {
		http.Error(w, "status is not part of this workflow", http.StatusBadRequest)
		return
	}
	updated := false
	for index := range wf.Statuses {
		if wf.Statuses[index].StatusReference == statusID {
			wf.Statuses[index].Layout = &workflow.Layout{X: x, Y: y}
			updated = true
			break
		}
	}
	if !updated {
		wf.Statuses = append(wf.Statuses, workflow.StatusLayout{StatusReference: statusID, Layout: &workflow.Layout{X: x, Y: y}, Properties: map[string]string{}})
	}
	if err := h.Store.SaveWorkflowDraft(r.Context(), workspaceID, wf); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SaveWorkflowStatusEditable sets whether work items in a workflow status can
// be edited, through Jira's jira.issue.editable status property, on the draft.
func (h *Handler) SaveWorkflowStatusEditable(w http.ResponseWriter, r *http.Request, workflowID, statusID string) {
	_, workspaceID, wf, ok := h.requireWorkflowAdminPage(w, r, workflowID)
	if !ok || !parseForm(w, r) {
		return
	}
	if !workflowStatusIDs(wf)[statusID] {
		http.Error(w, "status is not part of this workflow", http.StatusBadRequest)
		return
	}
	editable := r.PostFormValue("editable") == "true"
	index := slices.IndexFunc(wf.Statuses, func(status workflow.StatusLayout) bool { return status.StatusReference == statusID })
	if index < 0 {
		wf.Statuses = append(wf.Statuses, workflow.StatusLayout{StatusReference: statusID, Properties: map[string]string{}})
		index = len(wf.Statuses) - 1
	}
	properties := map[string]string{}
	for key, value := range wf.Statuses[index].Properties {
		if key != workflow.PropertyIssueEditableLegacy {
			properties[key] = value
		}
	}
	if editable {
		delete(properties, workflow.PropertyIssueEditable)
	} else {
		properties[workflow.PropertyIssueEditable] = "false"
	}
	wf.Statuses[index].Properties = properties
	if err := h.Store.SaveWorkflowDraft(r.Context(), workspaceID, wf); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings/workflows/"+workflowID, http.StatusSeeOther)
}

// SaveWorkflowStatusApproval sets or removes the Jira Service Management
// approval a workflow status configures, on the draft.
func (h *Handler) SaveWorkflowStatusApproval(w http.ResponseWriter, r *http.Request, workflowID, statusID string) {
	_, workspaceID, wf, ok := h.requireWorkflowAdminPage(w, r, workflowID)
	if !ok || !parseForm(w, r) {
		return
	}
	if !workflowStatusIDs(wf)[statusID] {
		http.Error(w, "status is not part of this workflow", http.StatusBadRequest)
		return
	}
	var approval *workflow.ApprovalConfiguration
	if r.PostFormValue("action") != "remove" {
		approval = &workflow.ApprovalConfiguration{
			Active: "true", ConditionType: r.PostFormValue("conditionType"), ConditionValue: strings.TrimSpace(r.PostFormValue("conditionValue")),
			Exclude: r.PostForm["exclude"], FieldID: r.PostFormValue("fieldId"),
			TransitionApproved: r.PostFormValue("transitionApproved"), TransitionRejected: r.PostFormValue("transitionRejected"),
		}
		if err := workflow.ValidateApprovalConfiguration(statusID, *approval, wf.Transitions); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	index := slices.IndexFunc(wf.Statuses, func(status workflow.StatusLayout) bool { return status.StatusReference == statusID })
	if index < 0 {
		wf.Statuses = append(wf.Statuses, workflow.StatusLayout{StatusReference: statusID, Properties: map[string]string{}})
		index = len(wf.Statuses) - 1
	}
	wf.Statuses[index].ApprovalConfiguration = approval
	if err := h.Store.SaveWorkflowDraft(r.Context(), workspaceID, wf); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings/workflows/"+workflowID+"#status-approvals", http.StatusSeeOther)
}

// CreateWorkflow starts a workflow from the default. A site administrator
// creates one in any scope; a project administrator creates one scoped to a
// project they administer.
func (h *Handler) CreateWorkflow(w http.ResponseWriter, r *http.Request) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	admin, err := h.Store.IsAdmin(r.Context(), wsID, user.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 255 {
		http.Error(w, "workflow name is required (max 255 characters)", http.StatusBadRequest)
		return
	}
	wf := workflow.Default()
	wf.ID = store.NewID("workflow")
	wf.Name = name
	projectID := r.PostFormValue("project")
	if projectID == "" && !admin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if projectID != "" {
		project, err := h.Store.ProjectByIDOrKey(r.Context(), wsID, projectID)
		if err != nil {
			http.Error(w, "workflow project does not exist", http.StatusBadRequest)
			return
		}
		if !admin {
			allowed, err := h.Store.CanAdministerProject(r.Context(), wsID, user.ID, project.ID)
			if err != nil || !allowed {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		wf.ProjectID = project.ID
	}
	if err := h.Store.CreateWorkflow(r.Context(), wsID, wf); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if wf.ProjectID != "" {
		if err := h.Store.AssignWorkflowToProject(r.Context(), wsID, wf.ProjectID, wf.ID); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	http.Redirect(w, r, "/settings/workflows/"+wf.ID, http.StatusSeeOther)
}

func (h *Handler) AddWorkflowTransition(w http.ResponseWriter, r *http.Request, workflowID string) {
	_, wsID, wf, ok := h.requireWorkflowAdminPage(w, r, workflowID)
	if !ok || !parseForm(w, r) {
		return
	}
	transition := workflow.Transition{
		ID: workflow.NextTransitionID(wf.Transitions), Name: strings.TrimSpace(r.PostFormValue("name")),
		From: []string{r.PostFormValue("from")}, To: r.PostFormValue("to"),
	}
	// A global transition runs from every status of the workflow.
	if r.PostFormValue("from") == workflowAnyStatus {
		transition.Type, transition.From = workflow.TransitionGlobal, nil
	}
	changedField := strings.TrimSpace(r.PostFormValue("changed_field_validator"))
	fields := append([]string(nil), r.PostForm["screen_field"]...)
	if changedField != "" && !slices.Contains(fields, changedField) {
		fields = append(fields, changedField)
	}
	if len(fields) > 0 {
		if r.PostFormValue("screen_mode") == "remind" {
			parameters := map[string]string{"remindingFieldIds": strings.Join(fields, ","), "remindingAlwaysAsk": formBool(r, "screen_remind_always")}
			if message := strings.TrimSpace(r.PostFormValue("screen_remind_message")); message != "" {
				parameters["remindingMessage"] = message
			}
			transition.Screen = &workflow.Rule{ID: store.NewID("rule"), RuleKey: workflow.RuleRemindToUpdateFields, Parameters: parameters}
		} else {
			transition.Screen = &workflow.Rule{ID: store.NewID("rule"), RuleKey: workflow.RuleTransitionScreen, Parameters: map[string]string{"fields": strings.Join(fields, ",")}}
		}
	}
	// A transition that names a screen asks for whatever that screen holds,
	// so it keeps the screen rather than a list of fields.
	if screenID := strings.TrimSpace(r.PostFormValue("screen_id")); screenID != "" {
		transition.Screen = &workflow.Rule{ID: store.NewID("rule"), RuleKey: workflow.RuleTransitionScreen,
			Parameters: map[string]string{store.ScreenIDParameter: screenID}}
	}
	conditions := make([]workflow.Rule, 0, 2)
	if restriction := r.PostFormValue("restriction"); restriction == "block-users" || restriction == "block-all" {
		mode := "users"
		if restriction == "block-all" {
			mode = "usersAndAPI"
		}
		conditions = append(conditions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleRestrictFromAllUsers, Parameters: map[string]string{"restrictMode": mode},
		})
	} else if restriction != "" {
		conditions = append(conditions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleRestrictIssueTransition, Parameters: map[string]string{"accountIds": restriction},
		})
	}
	if field := strings.TrimSpace(r.PostFormValue("condition_field")); field != "" {
		values, _ := json.Marshal([]string{r.PostFormValue("condition_value")})
		conditions = append(conditions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleCheckFieldValue, Parameters: map[string]string{
				"fieldId": field, "fieldValue": string(values), "comparator": r.PostFormValue("condition_comparator"), "comparisonType": r.PostFormValue("condition_type"),
			},
		})
	}
	switch approval := r.PostFormValue("approval_condition"); approval {
	case "block-in-progress":
		conditions = append(conditions, workflow.Rule{ID: store.NewID("rule"), RuleKey: workflow.RuleBlockInProgressApproval, Parameters: map[string]string{}})
	case "approved", "rejected":
		key := workflow.RuleApprovalsBlockUntilApproved
		if approval == "rejected" {
			key = workflow.RuleApprovalsBlockUntilRejected
		}
		// Jira sends the status's approval with the condition; ours is the one
		// the editor already configures for the status the transition leaves.
		configuration := "{}"
		for _, status := range wf.Statuses {
			if len(transition.From) > 0 && status.StatusReference == transition.From[0] && status.ApprovalConfiguration != nil {
				if encoded, err := json.Marshal(status.ApprovalConfiguration); err == nil {
					configuration = string(encoded)
				}
			}
		}
		conditions = append(conditions, workflow.Rule{ID: store.NewID("rule"), RuleKey: key, Parameters: map[string]string{"approvalConfigurationJson": configuration}})
	}
	if statusID := r.PostFormValue("previous_status_condition"); statusID != "" {
		conditions = append(conditions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RulePreviousStatusCondition, Parameters: map[string]string{
				"previousStatusIds": statusID, "mostRecentStatusOnly": formBool(r, "previous_status_recent"),
				"includeCurrentStatus": formBool(r, "previous_status_current"), "not": formBool(r, "previous_status_not"), "ignoreLoopTransitions": "true",
			},
		})
	}
	if fromStatusID := r.PostFormValue("separation_from"); fromStatusID != "" {
		conditions = append(conditions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleSeparationOfDuties, Parameters: map[string]string{
				"fromStatusId": fromStatusID, "toStatusId": r.PostFormValue("separation_to"),
			},
		})
	}
	if statusID := r.PostFormValue("child_blocking_status"); statusID != "" {
		conditions = append(conditions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleParentChildCondition,
			Parameters: map[string]string{"blocker": "CHILD", "statusIds": statusID},
		})
	}
	if len(conditions) > 0 {
		transition.Conditions = &workflow.ConditionGroup{Operation: "ALL", Conditions: conditions}
	}
	if fields := r.PostForm["required_field"]; len(fields) > 0 {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleValidateFieldValue,
			Parameters: map[string]string{"ruleType": "fieldRequired", "fieldsRequired": strings.Join(fields, ","), "errorMessage": workflowValidatorMessage(r, "required_error", "Complete the required transition fields.")},
		})
	}
	if changedField != "" {
		parameters := map[string]string{"ruleType": "fieldChanged", "fieldKey": changedField,
			"errorMessage": workflowValidatorMessage(r, "changed_error", "Change the selected field during the transition.")}
		if exempt := strings.TrimSpace(r.PostFormValue("changed_exempt_groups")); exempt != "" {
			parameters["groupsExemptFromValidation"] = exempt
		}
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleValidateFieldValue, Parameters: parameters,
		})
	}
	if field := strings.TrimSpace(r.PostFormValue("regexp_field_validator")); field != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleValidateFieldValue,
			Parameters: map[string]string{
				"ruleType": "fieldMatchesRegularExpression", "fieldKey": field,
				"regexp": r.PostFormValue("regexp_pattern"), "errorMessage": strings.TrimSpace(r.PostFormValue("regexp_error")),
			},
		})
	}
	if field := strings.TrimSpace(r.PostFormValue("single_value_validator")); field != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleValidateFieldValue,
			Parameters: map[string]string{
				"ruleType": "fieldHasSingleValue", "fieldKey": field,
				"excludeSubtasks": formBool(r, "single_value_exclude_subtasks"),
			},
		})
	}
	if firstField := strings.TrimSpace(r.PostFormValue("date1_field_validator")); firstField != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleValidateFieldValue,
			Parameters: map[string]string{
				"ruleType": "dateFieldComparison", "date1FieldKey": firstField,
				"date2FieldKey": strings.TrimSpace(r.PostFormValue("date2_field_validator")),
				"includeTime":   formBool(r, "date_validator_include_time"), "conditionSelected": r.PostFormValue("date_validator_condition"),
			},
		})
	}
	if firstField := strings.TrimSpace(r.PostFormValue("window_date1_field_validator")); firstField != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleValidateFieldValue,
			Parameters: map[string]string{
				"ruleType": "windowDateComparison", "date1FieldKey": firstField,
				"date2FieldKey": strings.TrimSpace(r.PostFormValue("window_date2_field_validator")),
				"numberOfDays":  strings.TrimSpace(r.PostFormValue("window_date_days")),
			},
		})
	}
	if statusID := r.PostFormValue("previous_status_validator"); statusID != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RulePreviousStatusValidator, Parameters: map[string]string{
				"previousStatusIds": statusID, "mostRecentStatusOnly": formBool(r, "previous_validator_recent"),
			},
		})
	}
	if permissionKey := r.PostFormValue("permission_validator"); permissionKey != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleCheckPermissionValidator,
			Parameters: map[string]string{"permissionKey": permissionKey},
		})
	}
	if statusID := r.PostFormValue("parent_blocking_status"); statusID != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleParentChildValidator,
			Parameters: map[string]string{"blocker": "PARENT", "statusIds": statusID},
		})
	}
	if r.PostFormValue("forms_attached_validator") != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{ID: store.NewID("rule"), RuleKey: workflow.RuleFormsAttachedValidator, Parameters: map[string]string{}})
	}
	if r.PostFormValue("forms_submitted_validator") != "" {
		transition.Validators = append(transition.Validators, workflow.Rule{ID: store.NewID("rule"), RuleKey: workflow.RuleFormsSubmittedValidator, Parameters: map[string]string{}})
	}
	if triggerType := strings.TrimSpace(r.PostFormValue("development_trigger")); triggerType != "" {
		transition.Triggers = append(transition.Triggers, workflow.Rule{
			ID: store.NewID("trigger"), RuleKey: workflow.RuleDevelopmentTrigger,
			Parameters: map[string]string{"triggerType": triggerType},
		})
	}
	if effect := r.PostFormValue("assignee_effect"); effect != "" {
		transition.Actions = append(transition.Actions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleChangeAssignee, Parameters: map[string]string{"type": effect},
		})
	}
	if field := r.PostFormValue("update_field"); field != "" {
		transition.Actions = append(transition.Actions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleUpdateField, Parameters: map[string]string{
				"field": field, "value": r.PostFormValue("update_value"), "mode": r.PostFormValue("update_mode"),
			},
		})
	}
	if source := r.PostFormValue("copy_source"); source != "" {
		transition.Actions = append(transition.Actions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleCopyFieldValue, Parameters: map[string]string{
				"sourceFieldKey": source, "targetFieldKey": r.PostFormValue("copy_target"), "issueSource": r.PostFormValue("copy_issue_source"),
			},
		})
	}
	if raw := strings.TrimSpace(r.PostFormValue("fire_event")); raw != "" {
		eventID, parseErr := strconv.ParseInt(raw, 10, 64)
		if _, known, eventErr := h.Store.IssueEvent(r.Context(), wsID, eventID); parseErr != nil || eventErr != nil || !known {
			http.Error(w, "the transition event does not exist", http.StatusBadRequest)
			return
		}
		transition.CustomIssueEventID = raw
	}
	if webhookID := strings.TrimSpace(r.PostFormValue("trigger_webhook")); webhookID != "" {
		webhooks, err := h.Store.Webhooks(r.Context(), wsID)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		valid := false
		for _, webhook := range webhooks {
			if webhook.ID == webhookID && webhook.Active {
				valid = true
				break
			}
		}
		if !valid {
			http.Error(w, "webhook registration is not active", http.StatusBadRequest)
			return
		}
		transition.Actions = append(transition.Actions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleTriggerWebhook, Parameters: map[string]string{"webhookId": webhookID},
		})
	}
	// A transition can ask one of the workspace's agent accounts to run, with
	// the prompt it is given. An account that is not an active agent is
	// refused here rather than when someone transitions the work item.
	if agentID := strings.TrimSpace(r.PostFormValue("trigger_agent")); agentID != "" {
		agents, agentErr := h.Store.WorkspaceAgentAccounts(r.Context(), wsID)
		if agentErr != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !slices.ContainsFunc(agents, func(agent *models.User) bool { return agent.ID == agentID }) {
			http.Error(w, "the transition agent is not an active agent account", http.StatusBadRequest)
			return
		}
		transition.Actions = append(transition.Actions, workflow.Rule{
			ID: store.NewID("rule"), RuleKey: workflow.RuleTriggerAgent, Parameters: map[string]string{
				"agentId": agentID, "promptValue": strings.TrimSpace(r.PostFormValue("trigger_agent_prompt")),
			},
		})
	}
	wf.Transitions = append(wf.Transitions, transition)
	if err := h.Store.SaveWorkflowDraft(r.Context(), wsID, wf); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings/workflows/"+workflowID, http.StatusSeeOther)
}

func formBool(r *http.Request, name string) string {
	if r.PostFormValue(name) != "" {
		return "true"
	}
	return "false"
}

func (h *Handler) DeleteWorkflowTransition(w http.ResponseWriter, r *http.Request, workflowID, transitionID string) {
	_, wsID, wf, ok := h.requireWorkflowAdminPage(w, r, workflowID)
	if !ok {
		return
	}
	if initial := wf.Initial(); initial != nil && initial.ID == transitionID {
		http.Error(w, "the initial transition creates work items and cannot be deleted", http.StatusBadRequest)
		return
	}
	transitions := wf.Transitions[:0]
	for _, transition := range wf.Transitions {
		if transition.ID != transitionID {
			transitions = append(transitions, transition)
		}
	}
	if len(transitions) == len(wf.Transitions) || len(transitions) == 0 {
		http.Error(w, "workflow transition not found or workflow would become empty", http.StatusBadRequest)
		return
	}
	wf.Transitions = transitions
	if err := h.Store.SaveWorkflowDraft(r.Context(), wsID, wf); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings/workflows/"+workflowID, http.StatusSeeOther)
}

func (h *Handler) FinishWorkflowDraft(w http.ResponseWriter, r *http.Request, workflowID string) {
	user, wsID, _, ok := h.requireWorkflowAdminPage(w, r, workflowID)
	if !ok || !parseForm(w, r) {
		return
	}
	action := r.PostFormValue("action")
	var err error
	switch action {
	case "publish":
		err = h.Store.PublishWorkflowDraft(r.Context(), wsID, user.ID, workflowID)
	case "discard":
		err = h.Store.DiscardWorkflowDraft(r.Context(), wsID, user.ID, workflowID)
	default:
		http.Error(w, "action must be publish or discard", http.StatusBadRequest)
		return
	}
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrAdminConflict) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	http.Redirect(w, r, "/settings/workflows/"+workflowID+"?saved="+url.QueryEscape("Workflow "+map[string]string{"publish": "published", "discard": "draft discarded"}[action]), http.StatusSeeOther)
}

// AssignProjectWorkflow routes a project through a workflow. A project
// administrator may route their own project through a workflow that belongs
// to it; every other assignment is a site administrator's.
func (h *Handler) AssignProjectWorkflow(w http.ResponseWriter, r *http.Request, workflowID string) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	wf, err := h.Store.WorkflowByID(r.Context(), wsID, workflowID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	project, err := h.Store.ProjectByIDOrKey(r.Context(), wsID, r.PostFormValue("project"))
	if err != nil {
		http.Error(w, "project not found", http.StatusBadRequest)
		return
	}
	admin, err := h.Store.IsAdmin(r.Context(), wsID, user.ID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !admin {
		allowed, err := h.Store.CanAdministerProject(r.Context(), wsID, user.ID, project.ID)
		if err != nil || !allowed || wf.ProjectID != project.ID {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	if err := h.Store.AssignWorkflowToProject(r.Context(), wsID, project.ID, workflowID); err != nil {
		http.Error(w, "could not assign workflow", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings/workflows/"+workflowID, http.StatusSeeOther)
}

func (h *Handler) pageContext(w http.ResponseWriter, r *http.Request) (*models.User, string, bool) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return nil, "", false
	}
	wsID, ok := h.memberWorkspace(r, user)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil, "", false
	}
	return user, wsID, true
}

func (h *Handler) requireAdminPage(w http.ResponseWriter, r *http.Request) (*models.User, string, bool) {
	user, wsID, ok := h.pageContext(w, r)
	if !ok {
		return nil, "", false
	}
	admin, err := h.Store.IsAdmin(r.Context(), wsID, user.ID)
	if err != nil || !admin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil, "", false
	}
	return user, wsID, true
}

func containsValue(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func workflowStatusIDs(wf workflow.Workflow) map[string]bool {
	ids := make(map[string]bool)
	for _, id := range wf.StatusIDs() {
		ids[id] = true
	}
	return ids
}

// workflowRuleSummary names the kinds of rule a transition carries.
// workflowValidatorMessage is what a validator says when it stops a
// transition. An administrator may write it; an empty message keeps the
// wording the validator shipped with.
func workflowValidatorMessage(r *http.Request, field, fallback string) string {
	if message := strings.TrimSpace(r.PostFormValue(field)); message != "" {
		return message
	}
	return fallback
}

func workflowRuleSummary(transition workflow.Transition) []string {
	rules := make([]string, 0, 4)
	if transition.Conditions != nil {
		rules = append(rules, "condition")
	}
	if len(transition.Validators) > 0 {
		rules = append(rules, "validator")
	}
	if len(transition.Actions) > 0 {
		rules = append(rules, "post-function")
	}
	if len(transition.Triggers) > 0 {
		rules = append(rules, "trigger")
	}
	return rules
}

func workflowDesignerMap(wf workflow.Workflow, statuses []models.Status) ([]workflowNodeView, []workflowEdgeView, int, int) {
	referenced := workflowStatusIDs(wf)
	layouts := make(map[string]*workflow.Layout, len(wf.Statuses))
	approvals := make(map[string]*workflow.ApprovalConfiguration, len(wf.Statuses))
	for _, status := range wf.Statuses {
		layouts[status.StatusReference] = status.Layout
		approvals[status.StatusReference] = status.ApprovalConfiguration
	}
	categoryX := map[string]int{"new": 36, "indeterminate": 326, "done": 616}
	categoryRows := map[string]int{}
	statusByID := make(map[string]models.Status, len(statuses))
	for _, status := range statuses {
		statusByID[status.ID] = status
	}
	nodes := make([]workflowNodeView, 0, len(referenced))
	maxX, maxY := 0, 0
	for _, status := range statuses {
		if !referenced[status.ID] {
			continue
		}
		x, y := categoryX[status.Category], 68+categoryRows[status.Category]*148
		categoryRows[status.Category]++
		if layout := layouts[status.ID]; layout != nil {
			x, y = int(math.Round(layout.X)), int(math.Round(layout.Y))
		}
		transitions := make([]workflowTransitionView, 0)
		for _, transition := range wf.Transitions {
			if containsValue(transition.From, status.ID) {
				transitions = append(transitions, workflowTransitionView{ID: transition.ID, Name: transition.Name, To: statusByID[transition.To], ScreenFields: transition.ScreenFields(), RuleSummary: workflowRuleSummary(transition)})
			}
		}
		nodes = append(nodes, workflowNodeView{Status: status, Editable: wf.StatusEditable(status.ID), Approval: approvals[status.ID], X: x, Y: y, Transitions: transitions})
		maxX, maxY = max(maxX, x), max(maxY, y)
	}
	edges := make([]workflowEdgeView, 0, len(wf.Transitions))
	for _, transition := range wf.Transitions {
		for _, from := range transition.From {
			edges = append(edges, workflowEdgeView{FromID: from, ToID: transition.To})
		}
	}
	return nodes, edges, max(880, maxX+270), max(480, maxY+150)
}

func workflowStatusOrder(category string) int {
	switch category {
	case "new":
		return 0
	case "indeterminate":
		return 1
	case "done":
		return 2
	default:
		return 3
	}
}
