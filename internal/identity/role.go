package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Role is what a user may do on this deployment. This package owns the
// role names, the stored form, and the operator mapping. The scopes a role
// grants are in authorization.RoleScopes, which mints the console session.
//
// A user record stores the role in one canonical form. Member, the
// default, is the absent field; only auditor and admin are written. A
// record from before roles existed therefore reads as member and needs no
// migration.
type Role string

const (
	// RoleMember holds the account scopes and no admin scope. Every user
	// starts here.
	RoleMember Role = "member"
	// RoleAuditor holds the account scopes and admin:read: it reads the
	// admin plane (audit, usage, configuration, people) and changes nothing.
	RoleAuditor Role = "auditor"
	// RoleAdmin holds the account scopes and admin, the deployment-admin
	// superset.
	RoleAdmin Role = "admin"
)

// RoleSource names what set a stored role.
type RoleSource string

const (
	// RoleSourceMapping marks a role the operator's identity-provider
	// mapping set. The mapping owns it: an authentication that no longer
	// matches the mapping returns the user to member, and the console cannot
	// change it.
	RoleSourceMapping RoleSource = "mapping"
	// RoleSourceConsole marks a role an admin set from the console. It stays
	// until an admin changes it or an operator mapping matches the user.
	RoleSourceConsole RoleSource = "console"
)

var (
	// ErrInvalidRole reports a role name this deployment does not define.
	ErrInvalidRole = errors.New("invalid role: must be member, auditor, or admin")
	// ErrInvalidRoleSource reports a stored role without a known source, or
	// a source stored beside the default role.
	ErrInvalidRoleSource = errors.New("invalid role source")
	// ErrRoleManagedByMapping reports a console change to a role the
	// operator's identity-provider mapping owns.
	ErrRoleManagedByMapping = errors.New("the identity-provider role mapping manages this user's role")
)

// ParseRole reads a role name. Only the three defined names are roles.
func ParseRole(value string) (Role, error) {
	switch role := Role(value); role {
	case RoleMember, RoleAuditor, RoleAdmin:
		return role, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidRole, value)
	}
}

// rank orders roles so the mapping can choose the highest match.
func (r Role) rank() int {
	switch r {
	case RoleAdmin:
		return 2
	case RoleAuditor:
		return 1
	default:
		return 0
	}
}

// EffectiveRole is the user's role, with the stored absent field read as
// member.
func (u User) EffectiveRole() Role {
	if u.Role == "" {
		return RoleMember
	}
	return u.Role
}

// withRole returns the user with the role set in its canonical stored form:
// member clears both fields.
func (u User) withRole(role Role, source RoleSource) User {
	if role == RoleMember {
		u.Role, u.RoleSource = "", ""
		return u
	}
	u.Role, u.RoleSource = role, source
	return u
}

// validateRole checks the canonical stored form: no role and no source, or
// auditor or admin with a known source.
func (u User) validateRole() error {
	switch u.Role {
	case "":
		if u.RoleSource != "" {
			return ErrInvalidRoleSource
		}
		return nil
	case RoleAuditor, RoleAdmin:
		if u.RoleSource != RoleSourceMapping && u.RoleSource != RoleSourceConsole {
			return ErrInvalidRoleSource
		}
		return nil
	default:
		return ErrInvalidRole
	}
}

// RoleChange is one change of a user's effective role.
type RoleChange struct {
	UserID string
	From   Role
	To     Role
}

// RoleMapping is the operator's rule from identity-provider facts to a
// role. A user who matches no rule is a member. A user who matches more
// than one gets the highest role.
//
// Emails match without case, and only when the acquisition path proved the
// provider verified the address: an unverified address would let anyone
// who can type it into a provider profile claim the role. Groups match
// exactly, as the provider spells them.
type RoleMapping struct {
	AdminGroups   []string
	AdminEmails   []string
	AuditorGroups []string
	AuditorEmails []string
}

// RoleClaims are the identity-provider facts the mapping reads.
type RoleClaims struct {
	Email         string
	EmailVerified bool
	Groups        []string
}

// Configured reports whether the mapping names anything.
func (m RoleMapping) Configured() bool {
	return len(m.AdminGroups)+len(m.AdminEmails)+len(m.AuditorGroups)+len(m.AuditorEmails) > 0
}

// Validate refuses an empty or oversized entry, which would read as a rule
// and match nothing.
func (m RoleMapping) Validate() error {
	for _, list := range [][]string{m.AdminGroups, m.AdminEmails, m.AuditorGroups, m.AuditorEmails} {
		for _, entry := range list {
			if strings.TrimSpace(entry) == "" || len(entry) > maxNameLength {
				return ErrInvalidRoleMapping
			}
		}
	}
	return nil
}

// ErrInvalidRoleMapping reports a role mapping with an empty or oversized
// entry.
var ErrInvalidRoleMapping = errors.New("invalid role mapping: every group and email must be 1-255 characters")

// Resolve returns the highest role the claims match, and whether any rule
// matched.
func (m RoleMapping) Resolve(claims RoleClaims) (Role, bool) {
	best, matched := RoleMember, false
	consider := func(role Role, groups, emails []string) {
		if !m.matches(claims, groups, emails) {
			return
		}
		matched = true
		if role.rank() > best.rank() {
			best = role
		}
	}
	consider(RoleAdmin, m.AdminGroups, m.AdminEmails)
	consider(RoleAuditor, m.AuditorGroups, m.AuditorEmails)
	return best, matched
}

// apply sets the role the mapping gives one user. A match sets the mapped
// role and gives the mapping ownership of it. No match returns a
// mapping-owned role to member, because the facts that earned it are gone,
// and leaves a console-set role alone.
func (m RoleMapping) apply(user User, claims RoleClaims) User {
	role, matched := m.Resolve(claims)
	switch {
	case matched:
		return user.withRole(role, RoleSourceMapping)
	case user.RoleSource == RoleSourceMapping:
		return user.withRole(RoleMember, "")
	default:
		return user
	}
}

// named returns the distinct groups that some rule names, at most
// maxProviderGroups of them. The mapping reads no other group.
func (m RoleMapping) named(groups []string) []string {
	var named []string
	for _, group := range groups {
		if len(named) == maxProviderGroups {
			break
		}
		if group == "" || slices.Contains(named, group) {
			continue
		}
		if slices.Contains(m.AdminGroups, group) || slices.Contains(m.AuditorGroups, group) {
			named = append(named, group)
		}
	}
	return named
}

func (m RoleMapping) matches(claims RoleClaims, groups, emails []string) bool {
	for _, group := range claims.Groups {
		if group != "" && slices.Contains(groups, group) {
			return true
		}
	}
	email := strings.TrimSpace(claims.Email)
	if !claims.EmailVerified || email == "" {
		return false
	}
	return slices.ContainsFunc(emails, func(candidate string) bool {
		return strings.EqualFold(strings.TrimSpace(candidate), email)
	})
}

// AssignRole sets a user's role from the console. A role the operator's
// mapping owns is refused with ErrRoleManagedByMapping: the next
// authentication would put the mapped role back, so a console change there
// would only look like it took. An assignment that changes nothing writes
// nothing and returns a nil change.
func AssignRole(ctx context.Context, users UserRepository, userID string, role Role) (UserRecord, *RoleChange, error) {
	if _, err := ParseRole(string(role)); err != nil {
		return UserRecord{}, nil, err
	}
	current, err := users.GetByID(ctx, userID)
	if err != nil {
		return UserRecord{}, nil, err
	}
	if current.User.RoleSource == RoleSourceMapping {
		return current, nil, ErrRoleManagedByMapping
	}
	from := current.User.EffectiveRole()
	if from == role {
		return current, nil, nil
	}
	updated, err := users.Update(ctx, current.User.withRole(role, RoleSourceConsole), current.Revision)
	if err != nil {
		return UserRecord{}, nil, err
	}
	return updated, roleChange(userID, from, role), nil
}
