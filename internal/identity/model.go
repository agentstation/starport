// Package identity owns the humans a deployment knows: users, the teams
// they form, and the memberships that tie them together. A user arrives
// through an acquisition path — OAuth or enterprise SSO — that resolves an
// external subject to the one user model here; this package holds the
// models and their durable repositories. The routes that authenticate a
// person live with the identity grant, not here.
//
// Identity is optional. A deployment with no identity configured has no
// rows here, and every account works exactly as it does without users.
package identity

import (
	"errors"
	"time"

	"github.com/agentstation/starport/internal/limits"
)

// User is one human the deployment knows. The subject is the external
// identity an acquisition path resolved — the provider-qualified subject
// an OAuth or SSO callback names — and it is unique: the same subject
// returning is the same user.
type User struct {
	ID string `json:"id"`
	// Subject is the provider-qualified external identity subject, such as
	// "google:114380...". It never changes once set. A provisioned user holds
	// a "directory:" placeholder until its first authentication links it.
	Subject     string `json:"subject"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	// Role is the stored role: absent for member, otherwise auditor or
	// admin. Read it through EffectiveRole.
	Role Role `json:"role,omitempty"`
	// RoleSource names what set Role. It is absent exactly when Role is.
	RoleSource RoleSource `json:"role_source,omitempty"`
	// EmailVerified is true when the last acquisition path proved the
	// provider verified Email.
	EmailVerified bool `json:"email_verified,omitempty"`
	// ProviderGroups are the provider groups the role mapping named at the
	// last authentication. A directory change maps the role again from them.
	ProviderGroups []string `json:"provider_groups,omitempty"`
	// Directory is the profile a SCIM directory provisioned. It is nil for a
	// user who arrived only through authentication.
	Directory *DirectoryProfile `json:"directory,omitempty"`
	// Deactivated withholds every session and grant while the record stays.
	// Only the directory sets it.
	Deactivated bool      `json:"deactivated,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DirectoryProfile is what a SCIM directory states about a user. The
// directory owns these fields; authentication never writes them.
type DirectoryProfile struct {
	UserName    string `json:"user_name"`
	ExternalID  string `json:"external_id,omitempty"`
	GivenName   string `json:"given_name,omitempty"`
	FamilyName  string `json:"family_name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`
}

// DirectoryGroup marks a team that a SCIM directory manages. The team name
// is the group display name.
type DirectoryGroup struct {
	ExternalID string `json:"external_id,omitempty"`
}

// Team is a named group of users. Access granted to a team reaches every
// member, so a team is the unit an operator manages instead of people.
type Team struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Budget bounds the team's nano-USD spend inside one fixed UTC interval,
	// across every key attributed to the team. Nil leaves the team unmetered.
	Budget *limits.TeamBudget `json:"budget,omitempty"`
	// Directory is set when a SCIM directory manages the team and its
	// memberships.
	Directory *DirectoryGroup `json:"directory,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// Membership ties one user to one team. It carries no state of its own
// beyond when it was made: what a membership grants comes from what the
// team is granted.
type Membership struct {
	UserID    string    `json:"user_id"`
	TeamID    string    `json:"team_id"`
	CreatedAt time.Time `json:"created_at"`
}

// AccountGrant maps who may use which account: it gives one account to one
// user or one team. Exactly one grantee side is set. Granting to a team
// reaches every member through their memberships, so an operator manages
// the team, not each person. The account itself lives in internal/account;
// this row only names it, the way a shared credential's grant list names
// accounts without owning them.
type AccountGrant struct {
	AccountID string    `json:"account_id"`
	UserID    string    `json:"user_id,omitempty"`
	TeamID    string    `json:"team_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// maxIDLength bounds every identity ID and the external subject. The bound
// is the MySQL indexed-column width, so an ID that validates here fits
// every backend the sqlstore serves.
const maxIDLength = 191

// maxNameLength bounds the human-readable fields.
const maxNameLength = 255

// maxProviderGroups bounds the stored provider groups, so a user record
// stays inside the policy record size.
const maxProviderGroups = 32

var (
	// ErrMissingID reports an empty or oversized identifier.
	ErrMissingID = errors.New("missing id")
	// ErrMissingSubject reports a user without an external subject.
	ErrMissingSubject = errors.New("missing external identity subject")
	// ErrInvalidName reports an empty or oversized human-readable name.
	ErrInvalidName = errors.New("invalid name: must be 1-255 characters")
	// ErrInvalidTimestamps reports an update that precedes creation.
	ErrInvalidTimestamps = errors.New("updated_at must not be before created_at")

	// ErrUserNotFound reports a missing user.
	ErrUserNotFound = errors.New("user not found")
	// ErrUserConflict reports an existing user, a taken subject, or a
	// stale revision.
	ErrUserConflict = errors.New("user revision conflict")
	// ErrCorruptUser reports invalid durable user data.
	ErrCorruptUser = errors.New("user record is invalid")

	// ErrTeamNotFound reports a missing team.
	ErrTeamNotFound = errors.New("team not found")
	// ErrTeamConflict reports an existing team or a stale revision.
	ErrTeamConflict = errors.New("team revision conflict")
	// ErrCorruptTeam reports invalid durable team data.
	ErrCorruptTeam = errors.New("team record is invalid")

	// ErrMembershipNotFound reports a membership that does not exist.
	ErrMembershipNotFound = errors.New("membership not found")
	// ErrMembershipConflict reports a membership that already exists.
	ErrMembershipConflict = errors.New("membership already exists")

	// ErrGranteeRequired reports an account grant that names no grantee or
	// both kinds at once: a grant gives an account to exactly one user or
	// exactly one team.
	ErrGranteeRequired = errors.New("an account grant names one user or one team")
	// ErrAccountGrantNotFound reports an account grant that does not exist.
	ErrAccountGrantNotFound = errors.New("account grant not found")
	// ErrAccountGrantConflict reports an account grant that already exists.
	ErrAccountGrantConflict = errors.New("account grant already exists")
)

func validID(value string) bool {
	return value != "" && len(value) <= maxIDLength
}

// Validate checks the user invariants.
func (u User) Validate() error {
	if !validID(u.ID) {
		return ErrMissingID
	}
	if !validID(u.Subject) {
		return ErrMissingSubject
	}
	if len(u.Email) > maxNameLength {
		return ErrInvalidName
	}
	if len(u.DisplayName) > maxNameLength {
		return ErrInvalidName
	}
	if err := u.validateRole(); err != nil {
		return err
	}
	if len(u.ProviderGroups) > maxProviderGroups {
		return ErrInvalidName
	}
	for _, group := range u.ProviderGroups {
		if group == "" || len(group) > maxNameLength {
			return ErrInvalidName
		}
	}
	if err := u.Directory.validate(); err != nil {
		return err
	}
	if !u.UpdatedAt.IsZero() && u.UpdatedAt.Before(u.CreatedAt) {
		return ErrInvalidTimestamps
	}
	return nil
}

// Validate checks the team invariants.
func (t Team) Validate() error {
	if !validID(t.ID) {
		return ErrMissingID
	}
	if t.Name == "" || len(t.Name) > maxNameLength {
		return ErrInvalidName
	}
	if err := t.Budget.Validate(); err != nil {
		return err
	}
	if t.Directory != nil && len(t.Directory.ExternalID) > maxNameLength {
		return ErrInvalidName
	}
	if !t.UpdatedAt.IsZero() && t.UpdatedAt.Before(t.CreatedAt) {
		return ErrInvalidTimestamps
	}
	return nil
}

// validate checks the directory profile. A nil profile is valid.
func (p *DirectoryProfile) validate() error {
	if p == nil {
		return nil
	}
	if p.UserName == "" {
		return ErrInvalidName
	}
	for _, value := range []string{p.UserName, p.ExternalID, p.GivenName, p.FamilyName, p.DisplayName, p.Email} {
		if len(value) > maxNameLength {
			return ErrInvalidName
		}
	}
	return nil
}

// Validate checks the membership invariants.
func (m Membership) Validate() error {
	if !validID(m.UserID) || !validID(m.TeamID) {
		return ErrMissingID
	}
	return nil
}

// Validate checks the account-grant invariants: a real account on one side,
// exactly one valid grantee on the other.
func (g AccountGrant) Validate() error {
	if !validID(g.AccountID) {
		return ErrMissingID
	}
	if (g.UserID == "") == (g.TeamID == "") {
		return ErrGranteeRequired
	}
	if g.UserID != "" && !validID(g.UserID) {
		return ErrMissingID
	}
	if g.TeamID != "" && !validID(g.TeamID) {
		return ErrMissingID
	}
	return nil
}
