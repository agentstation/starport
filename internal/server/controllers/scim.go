package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/policyrecord"
	"github.com/agentstation/starport/internal/protocol/scim"
	"github.com/agentstation/starport/internal/server/dto"
	"github.com/agentstation/starport/internal/server/requestctx"
)

// scimMaxResults bounds one SCIM list page.
const scimMaxResults = 200

// scimNotFound is the detail of each SCIM 404.
const scimNotFound = "Resource not found"

// SCIMController serves SCIM 2.0 directory provisioning and the admin routes
// that report its state and issue its token. The directory maps SCIM users to
// identity users and SCIM groups to teams.
type SCIMController struct {
	directory *identity.Directory
	// baseURL is the absolute SCIM base, such as https://gw.example.com/scim/v2.
	baseURL string
	apiKeys apikey.Repository
	issuer  *apikey.Issuer
	audit   AuditRecorder
}

// NewSCIMController creates the controller. A nil directory leaves every
// route mounted and answering 503.
func NewSCIMController(directory *identity.Directory, baseURL string, apiKeys apikey.Repository) *SCIMController {
	issuer, _ := apikey.NewIssuer(apiKeys)
	return &SCIMController{
		directory: directory,
		baseURL:   strings.TrimRight(baseURL, "/"),
		apiKeys:   apiKeys,
		issuer:    issuer,
	}
}

const scimUnconfigured = "SCIM provisioning needs an identity provider. Configure one with the STARPORT_IDENTITY_* settings."

func (c *SCIMController) ready(w http.ResponseWriter) bool {
	if c.directory == nil {
		_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusServiceUnavailable, Detail: scimUnconfigured})
		return false
	}
	return true
}

// actor names the SCIM token that made the request.
func scimActor(ctx context.Context) string {
	keyID, _ := requestctx.GetAPIKeyID(ctx)
	return audit.ActorKeyPrefix + keyID
}

func (c *SCIMController) record(ctx context.Context, action, subject string, err error) {
	recordAudit(ctx, c.audit, scimActor(ctx), action, subject, err)
}

// recordRoleChanges audits each role a directory change moved.
func (c *SCIMController) recordRoleChanges(ctx context.Context, changes []identity.RoleChange) {
	for _, change := range changes {
		c.record(ctx, "user_role.map", change.UserID+"/"+string(change.To), nil)
	}
}

func writeSCIM(w http.ResponseWriter, status int, body any) {
	if err := scim.WriteJSON(w, status, body); err != nil {
		log.Error().Err(err).Msg("Failed to write the SCIM response")
	}
}

// fail writes the SCIM problem for an error. Conditional is true when the
// request named a version with If-Match.
func (c *SCIMController) fail(w http.ResponseWriter, err error, conditional bool) {
	var problem *scim.Problem
	switch {
	case errors.As(err, &problem):
	case errors.Is(err, identity.ErrUserNotFound), errors.Is(err, identity.ErrTeamNotFound):
		problem = &scim.Problem{Status: http.StatusNotFound, Detail: scimNotFound}
	case errors.Is(err, identity.ErrDirectoryUserTaken), errors.Is(err, identity.ErrDirectoryGroupTaken),
		errors.Is(err, identity.ErrDirectoryAdoptionRefused):
		problem = &scim.Problem{Status: http.StatusConflict, Type: scim.TypeUniqueness, Detail: err.Error()}
	case errors.Is(err, identity.ErrUserConflict), errors.Is(err, identity.ErrTeamConflict):
		problem = &scim.Problem{Status: http.StatusConflict, Detail: "The resource changed during the request. Read it and retry."}
		if conditional {
			problem = &scim.Problem{Status: http.StatusPreconditionFailed, Detail: "The resource changed since that version"}
		}
	case errors.Is(err, identity.ErrDirectoryMemberUnknown), errors.Is(err, identity.ErrInvalidName),
		errors.Is(err, identity.ErrMissingID):
		problem = scim.BadRequest(scim.TypeInvalidValue, err.Error())
	case errors.Is(err, policyrecord.ErrTooLarge):
		problem = &scim.Problem{Status: http.StatusRequestEntityTooLarge, Detail: "The stored record would exceed 64 KiB"}
	default:
		log.Error().Err(err).Msg("SCIM request failed")
		problem = &scim.Problem{Status: http.StatusInternalServerError, Detail: "The directory change failed"}
	}
	_ = scim.WriteProblem(w, problem)
}

func decodeSCIM(r *http.Request, target any) error {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		return scim.BadRequest(scim.TypeInvalidSyntax, "the request body is not a valid SCIM message")
	}
	return nil
}

// ifMatch reads the If-Match version. It returns zero when the request
// names none.
func ifMatch(r *http.Request) (uint64, error) {
	return scim.ParseIfMatch(r.Header.Get("If-Match"))
}

func (c *SCIMController) location(collection, id string) string {
	return c.baseURL + "/" + collection + "/" + id
}

// ServiceProviderConfig handles GET /scim/v2/ServiceProviderConfig.
func (c *SCIMController) ServiceProviderConfig(w http.ResponseWriter, _ *http.Request) {
	writeSCIM(w, http.StatusOK, scim.ServiceProviderConfig(c.baseURL, scimMaxResults))
}

// ResourceTypes handles GET /scim/v2/ResourceTypes.
func (c *SCIMController) ResourceTypes(w http.ResponseWriter, _ *http.Request) {
	types := scim.ResourceTypes(c.baseURL)
	resources := make([]any, 0, len(types))
	for _, resourceType := range types {
		resources = append(resources, resourceType)
	}
	writeSCIM(w, http.StatusOK, scim.NewListResponse(scim.Page{StartIndex: 1}, len(resources), resources))
}

// ResourceType handles GET /scim/v2/ResourceTypes/{id}.
func (c *SCIMController) ResourceType(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	for _, resourceType := range scim.ResourceTypes(c.baseURL) {
		if resourceType.ID == id {
			writeSCIM(w, http.StatusOK, resourceType)
			return
		}
	}
	_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusNotFound, Detail: scimNotFound})
}

// Schemas handles GET /scim/v2/Schemas.
func (c *SCIMController) Schemas(w http.ResponseWriter, _ *http.Request) {
	schemas := scim.Schemas(c.baseURL)
	resources := make([]any, 0, len(schemas))
	for _, schema := range schemas {
		resources = append(resources, schema)
	}
	writeSCIM(w, http.StatusOK, scim.NewListResponse(scim.Page{StartIndex: 1}, len(resources), resources))
}

// Schema handles GET /scim/v2/Schemas/{id}.
func (c *SCIMController) Schema(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	for _, schema := range scim.Schemas(c.baseURL) {
		if schema.ID == id {
			writeSCIM(w, http.StatusOK, schema)
			return
		}
	}
	_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusNotFound, Detail: scimNotFound})
}

// userResource maps a stored directory user to its SCIM resource.
func (c *SCIMController) userResource(ctx context.Context, record identity.UserRecord) (scim.User, error) {
	user := record.User
	profile := user.Directory
	resource := scim.User{
		Schemas:     []string{scim.SchemaUser},
		ID:          user.ID,
		ExternalID:  profile.ExternalID,
		UserName:    profile.UserName,
		DisplayName: profile.DisplayName,
		Meta: &scim.Meta{
			ResourceType: "User", Created: user.CreatedAt, LastModified: user.UpdatedAt,
			Location: c.location("Users", user.ID), Version: scim.ETag(record.Revision),
		},
	}
	active := scim.Bool(!user.Deactivated)
	resource.Active = &active
	if profile.GivenName != "" || profile.FamilyName != "" {
		resource.Name = &scim.Name{GivenName: profile.GivenName, FamilyName: profile.FamilyName}
	}
	if profile.Email != "" {
		resource.Emails = []scim.Email{{Value: profile.Email, Type: "work", Primary: true}}
	}
	teams, err := c.directory.UserGroups(ctx, user.ID)
	if err != nil {
		return scim.User{}, err
	}
	for _, team := range teams {
		resource.Groups = append(resource.Groups, scim.GroupRef{Value: team.ID, Display: team.Name})
	}
	return resource, nil
}

// userProfile maps a SCIM user to the profile the directory stores.
func userProfile(user scim.User) identity.DirectoryProfile {
	profile := identity.DirectoryProfile{
		UserName:    strings.TrimSpace(user.UserName),
		ExternalID:  user.ExternalID,
		DisplayName: user.DisplayName,
		Email:       user.PrimaryEmail(),
	}
	if user.Name != nil {
		profile.GivenName, profile.FamilyName = user.Name.GivenName, user.Name.FamilyName
	}
	return profile
}

func (c *SCIMController) writeUser(w http.ResponseWriter, r *http.Request, status int, record identity.UserRecord) {
	resource, err := c.userResource(r.Context(), record)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	w.Header().Set("ETag", resource.Meta.Version)
	if status == http.StatusCreated {
		w.Header().Set("Location", resource.Meta.Location)
	}
	writeSCIM(w, status, resource)
}

// ListUsers handles GET /scim/v2/Users with the userName and externalId
// filters.
func (c *SCIMController) ListUsers(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	query := r.URL.Query()
	filter, err := scim.ParseFilter(query.Get("filter"), "userName", "externalId")
	if err != nil {
		c.fail(w, err, false)
		return
	}
	page, err := scim.ParsePage(query.Get("startIndex"), query.Get("count"), scimMaxResults)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	records, err := c.directory.Users(r.Context())
	if err != nil {
		c.fail(w, err, false)
		return
	}
	records = slices.DeleteFunc(records, func(record identity.UserRecord) bool {
		profile := record.User.Directory
		switch filter.Attribute {
		case "userName":
			return !strings.EqualFold(profile.UserName, filter.Value)
		case "externalId":
			return profile.ExternalID != filter.Value
		}
		return false
	})
	from, to := page.Slice(len(records))
	resources := make([]any, 0, to-from)
	for _, record := range records[from:to] {
		resource, err := c.userResource(r.Context(), record)
		if err != nil {
			c.fail(w, err, false)
			return
		}
		resources = append(resources, resource)
	}
	writeSCIM(w, http.StatusOK, scim.NewListResponse(page, len(records), resources))
}

// GetUser handles GET /scim/v2/Users/{id}.
func (c *SCIMController) GetUser(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	record, err := c.directory.User(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		c.fail(w, err, false)
		return
	}
	c.writeUser(w, r, http.StatusOK, record)
}

// CreateUser handles POST /scim/v2/Users.
func (c *SCIMController) CreateUser(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	var user scim.User
	if err := decodeSCIM(r, &user); err != nil {
		c.fail(w, err, false)
		return
	}
	profile := userProfile(user)
	record, err := c.directory.CreateUser(r.Context(), profile, user.IsActive())
	subject := record.User.ID
	if err != nil {
		subject = profile.UserName
	}
	c.record(r.Context(), "scim_user.create", subject, err)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	c.writeUser(w, r, http.StatusCreated, record)
}

// ReplaceUser handles PUT /scim/v2/Users/{id}. An omitted active attribute
// keeps the stored state.
func (c *SCIMController) ReplaceUser(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	expected, err := ifMatch(r)
	if err != nil {
		c.fail(w, err, true)
		return
	}
	var user scim.User
	if err := decodeSCIM(r, &user); err != nil {
		c.fail(w, err, false)
		return
	}
	id := chi.URLParam(r, "id")
	current, err := c.directory.User(r.Context(), id)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	active := !current.User.Deactivated
	if user.Active != nil {
		active = bool(*user.Active)
	}
	conditional := expected != 0
	if !conditional {
		expected = current.Revision
	}
	c.replaceUser(w, r, id, userProfile(user), active, expected, conditional)
}

// PatchUser handles PATCH /scim/v2/Users/{id}. The operations apply to the
// stored resource, so every attribute they do not name stays.
func (c *SCIMController) PatchUser(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	expected, err := ifMatch(r)
	if err != nil {
		c.fail(w, err, true)
		return
	}
	var request scim.PatchRequest
	if err := decodeSCIM(r, &request); err != nil {
		c.fail(w, err, false)
		return
	}
	id := chi.URLParam(r, "id")
	current, err := c.directory.User(r.Context(), id)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	resource, err := c.userResource(r.Context(), current)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	if err := request.ApplyToUser(&resource); err != nil {
		c.fail(w, err, false)
		return
	}
	conditional := expected != 0
	if !conditional {
		expected = current.Revision
	}
	c.replaceUser(w, r, id, userProfile(resource), resource.IsActive(), expected, conditional)
}

func (c *SCIMController) replaceUser(w http.ResponseWriter, r *http.Request,
	id string, profile identity.DirectoryProfile, active bool, expected uint64, conditional bool,
) {
	record, err := c.directory.ReplaceUser(r.Context(), id, profile, active, expected)
	c.record(r.Context(), "scim_user.update", id, err)
	if err != nil {
		c.fail(w, err, conditional)
		return
	}
	c.writeUser(w, r, http.StatusOK, record)
}

// DeleteUser handles DELETE /scim/v2/Users/{id}. It removes the user with
// every membership and grant at once. Usage and audit records stay.
func (c *SCIMController) DeleteUser(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	expected, err := ifMatch(r)
	if err != nil {
		c.fail(w, err, true)
		return
	}
	id := chi.URLParam(r, "id")
	err = c.directory.DeleteUser(r.Context(), id, expected)
	c.record(r.Context(), "scim_user.delete", id, err)
	if err != nil {
		c.fail(w, err, expected != 0)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *SCIMController) groupResource(team identity.DirectoryTeam, withMembers bool) scim.Group {
	record := team.Record
	resource := scim.Group{
		Schemas:     []string{scim.SchemaGroup},
		ID:          record.Team.ID,
		DisplayName: record.Team.Name,
		Meta: &scim.Meta{
			ResourceType: "Group", Created: record.Team.CreatedAt, LastModified: record.Team.UpdatedAt,
			Location: c.location("Groups", record.Team.ID), Version: scim.ETag(record.Revision),
		},
	}
	if record.Team.Directory != nil {
		resource.ExternalID = record.Team.Directory.ExternalID
	}
	if withMembers {
		for _, id := range team.Members {
			resource.Members = append(resource.Members, scim.Member{Value: id})
		}
	}
	return resource
}

func (c *SCIMController) writeGroup(w http.ResponseWriter, status int, team identity.DirectoryTeam) {
	resource := c.groupResource(team, true)
	w.Header().Set("ETag", resource.Meta.Version)
	if status == http.StatusCreated {
		w.Header().Set("Location", resource.Meta.Location)
	}
	writeSCIM(w, status, resource)
}

// ListGroups handles GET /scim/v2/Groups with the displayName and
// externalId filters. excludedAttributes=members leaves the members out.
func (c *SCIMController) ListGroups(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	query := r.URL.Query()
	filter, err := scim.ParseFilter(query.Get("filter"), "displayName", "externalId")
	if err != nil {
		c.fail(w, err, false)
		return
	}
	page, err := scim.ParsePage(query.Get("startIndex"), query.Get("count"), scimMaxResults)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	teams, err := c.directory.Groups(r.Context())
	if err != nil {
		c.fail(w, err, false)
		return
	}
	teams = slices.DeleteFunc(teams, func(team identity.DirectoryTeam) bool {
		switch filter.Attribute {
		case "displayName":
			return !strings.EqualFold(team.Record.Team.Name, filter.Value)
		case "externalId":
			return team.Record.Team.Directory.ExternalID != filter.Value
		}
		return false
	})
	withMembers := !slices.ContainsFunc(strings.Split(query.Get("excludedAttributes"), ","), func(name string) bool {
		return strings.EqualFold(strings.TrimSpace(name), "members")
	})
	from, to := page.Slice(len(teams))
	resources := make([]any, 0, to-from)
	for _, team := range teams[from:to] {
		resources = append(resources, c.groupResource(team, withMembers))
	}
	writeSCIM(w, http.StatusOK, scim.NewListResponse(page, len(teams), resources))
}

// GetGroup handles GET /scim/v2/Groups/{id}.
func (c *SCIMController) GetGroup(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	team, err := c.directory.Group(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		c.fail(w, err, false)
		return
	}
	c.writeGroup(w, http.StatusOK, team)
}

// CreateGroup handles POST /scim/v2/Groups.
func (c *SCIMController) CreateGroup(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	var group scim.Group
	if err := decodeSCIM(r, &group); err != nil {
		c.fail(w, err, false)
		return
	}
	name := strings.TrimSpace(group.DisplayName)
	team, changes, err := c.directory.CreateGroup(r.Context(), name, group.ExternalID, group.MemberIDs())
	subject := team.Record.Team.ID
	if subject == "" {
		subject = name
	}
	c.record(r.Context(), "scim_group.create", subject, err)
	c.recordRoleChanges(r.Context(), changes)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	c.writeGroup(w, http.StatusCreated, team)
}

// ReplaceGroup handles PUT /scim/v2/Groups/{id}.
func (c *SCIMController) ReplaceGroup(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	expected, err := ifMatch(r)
	if err != nil {
		c.fail(w, err, true)
		return
	}
	var group scim.Group
	if err := decodeSCIM(r, &group); err != nil {
		c.fail(w, err, false)
		return
	}
	c.replaceGroup(w, r, chi.URLParam(r, "id"), group, expected, expected != 0)
}

// PatchGroup handles PATCH /scim/v2/Groups/{id}. The operations apply to
// the stored group, so a member change keeps the name and the other members.
func (c *SCIMController) PatchGroup(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	expected, err := ifMatch(r)
	if err != nil {
		c.fail(w, err, true)
		return
	}
	var request scim.PatchRequest
	if err := decodeSCIM(r, &request); err != nil {
		c.fail(w, err, false)
		return
	}
	id := chi.URLParam(r, "id")
	current, err := c.directory.Group(r.Context(), id)
	if err != nil {
		c.fail(w, err, false)
		return
	}
	group := c.groupResource(current, true)
	if err := request.ApplyToGroup(&group); err != nil {
		c.fail(w, err, false)
		return
	}
	conditional := expected != 0
	if !conditional {
		expected = current.Record.Revision
	}
	c.replaceGroup(w, r, id, group, expected, conditional)
}

func (c *SCIMController) replaceGroup(w http.ResponseWriter, r *http.Request,
	id string, group scim.Group, expected uint64, conditional bool,
) {
	team, changes, err := c.directory.ReplaceGroup(r.Context(), id,
		strings.TrimSpace(group.DisplayName), group.ExternalID, group.MemberIDs(), expected)
	c.record(r.Context(), "scim_group.update", id, err)
	c.recordRoleChanges(r.Context(), changes)
	if err != nil {
		c.fail(w, err, conditional)
		return
	}
	c.writeGroup(w, http.StatusOK, team)
}

// DeleteGroup handles DELETE /scim/v2/Groups/{id}.
func (c *SCIMController) DeleteGroup(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w) {
		return
	}
	expected, err := ifMatch(r)
	if err != nil {
		c.fail(w, err, true)
		return
	}
	id := chi.URLParam(r, "id")
	changes, err := c.directory.DeleteGroup(r.Context(), id, expected)
	c.record(r.Context(), "scim_group.delete", id, err)
	c.recordRoleChanges(r.Context(), changes)
	if err != nil {
		c.fail(w, err, expected != 0)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scimTokenName names every issued SCIM token.
const scimTokenName = "scim"

// scimTokenView is what the admin surface shows of a SCIM token. It never
// carries the hash.
type scimTokenView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Active    bool       `json:"active"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// scimTokens returns every stored SCIM token.
func (c *SCIMController) scimTokens(ctx context.Context) ([]apikey.APIKey, error) {
	const pageSize = 500
	var tokens []apikey.APIKey
	for offset := 0; ; offset += pageSize {
		records, err := c.apiKeys.List(ctx, pageSize, offset)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			if record.APIKey.IsSCIM() {
				tokens = append(tokens, record.APIKey)
			}
		}
		if len(records) < pageSize {
			return tokens, nil
		}
	}
}

// Status handles GET /api/v1/admin/scim. It reports whether provisioning is
// configured, the base URL a directory uses, and the token metadata.
func (c *SCIMController) Status(w http.ResponseWriter, r *http.Request) {
	tokens, err := c.scimTokens(r.Context())
	if err != nil {
		log.Error().Err(err).Msg("Failed to list the SCIM tokens")
		dto.WriteError(w, http.StatusInternalServerError, dto.ErrorTypeServerError, "Failed to list the SCIM tokens")
		return
	}
	views := make([]scimTokenView, 0, len(tokens))
	for _, token := range tokens {
		views = append(views, scimTokenView{
			ID: token.ID, Name: token.Name, Active: token.Active,
			CreatedAt: token.CreatedAt, ExpiresAt: token.ExpiresAt,
		})
	}
	writeMembersJSON(w, http.StatusOK, map[string]any{
		"configured": c.directory != nil,
		"base_url":   c.baseURL,
		"tokens":     views,
	})
}

// RotateToken handles POST /api/v1/admin/scim/token. It issues a new SCIM
// token, deletes every earlier one, and returns the secret once.
func (c *SCIMController) RotateToken(w http.ResponseWriter, r *http.Request) {
	if c.directory == nil {
		dto.WriteError(w, http.StatusServiceUnavailable, dto.ErrorTypeServerError, scimUnconfigured)
		return
	}
	ctx := r.Context()
	earlier, err := c.scimTokens(ctx)
	if err != nil {
		log.Error().Err(err).Msg("Failed to list the SCIM tokens")
		dto.WriteError(w, http.StatusInternalServerError, dto.ErrorTypeServerError, "Failed to list the SCIM tokens")
		return
	}
	issued, err := c.issuer.IssueSCIM(ctx, scimTokenName)
	writeAudit(ctx, c.audit, "scim_token.issue", issued.APIKey.ID, err)
	if err != nil {
		log.Error().Err(err).Msg("Failed to issue the SCIM token")
		dto.WriteError(w, http.StatusInternalServerError, dto.ErrorTypeServerError, "Failed to issue the SCIM token")
		return
	}
	// The new token exists before the old ones go, so a failure here leaves
	// the directory a working token. A second rotation removes the rest.
	for _, token := range earlier {
		err := c.apiKeys.Delete(ctx, token.ID, 0)
		if errors.Is(err, apikey.ErrNotFound) {
			continue
		}
		writeAudit(ctx, c.audit, "scim_token.revoke", token.ID, err)
		if err != nil {
			log.Error().Err(err).Str("key_id", token.ID).Msg("Failed to delete an earlier SCIM token")
			dto.WriteError(w, http.StatusInternalServerError, dto.ErrorTypeServerError,
				"Issued a new SCIM token but did not delete an earlier one. Rotate again.")
			return
		}
	}
	key := issued.APIKey
	writeMembersJSON(w, http.StatusCreated, map[string]any{
		"token": scimTokenView{
			ID: key.ID, Name: key.Name, Active: key.Active, CreatedAt: key.CreatedAt, ExpiresAt: key.ExpiresAt,
		},
		"secret":   issued.Secret,
		"base_url": c.baseURL,
	})
}
