package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

// This file owns directory provisioning: the users and teams an external
// directory (an IdP speaking SCIM) creates, changes, deactivates, and
// deletes. The wire protocol lives in internal/protocol/scim; this file
// holds the rules every directory write keeps.
//
// A provisioned user has no external subject until the person first
// authenticates, so it starts with a placeholder subject. The first
// authentication whose provider verified an email that matches the
// directory profile links the user to that provider subject.

// directorySubjectPrefix marks the placeholder subject of a provisioned
// user that no acquisition path has linked. No provider has this name.
const directorySubjectPrefix = "directory:"

var (
	// ErrUserDeactivated reports a user the directory deactivated.
	ErrUserDeactivated = errors.New("the directory deactivated this user")
	// ErrDirectoryRequired reports a directory built without its repositories.
	ErrDirectoryRequired = errors.New("directory provisioning needs the identity repositories")
	// ErrDirectoryUserTaken reports a user name another directory user holds.
	ErrDirectoryUserTaken = errors.New("another directory user has this user name")
	// ErrDirectoryAdoptionRefused reports an existing user whose email
	// matches but that the directory cannot take over.
	ErrDirectoryAdoptionRefused = errors.New("an existing user has this email, and no provider verified it for exactly one user")
	// ErrDirectoryGroupTaken reports a team name another team holds.
	ErrDirectoryGroupTaken = errors.New("another team has this name")
	// ErrDirectoryMemberUnknown reports a group member that is not a
	// directory user.
	ErrDirectoryMemberUnknown = errors.New("a group member is not a directory user")
	// ErrDirectoryManaged reports a console change to a team the directory
	// manages.
	ErrDirectoryManaged = errors.New("the directory manages this team")
	// ErrDirectoryLinkRefused reports an authentication that matches a
	// directory user it cannot link to.
	ErrDirectoryLinkRefused = errors.New("this person matches a directory user that another provider subject holds, or more than one directory user")
)

func placeholderSubject(id string) string { return directorySubjectPrefix + id }

// The users table stores two keys beside each directory user's record: one
// for the user name and one for the external ID. A unique index on the user
// name key makes the store, not a read before the write, refuse a second
// directory user with the same name. Both keys let a SCIM filter read one
// indexed row instead of every user.
//
// A key is the hexadecimal SHA-256 of the value. It has a fixed width, so it
// fits every dialect's index bound, and it is plain ASCII, so no collation
// changes what it matches. The user name key hashes the case-folded name,
// because SCIM compares a userName without case. The external ID is case
// exact, so its key hashes the value as stated.

// directoryKey is the stored form of one directory value.
func directoryKey(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// userNameKey is the key of a directory user name. Two names have the same
// key exactly when strings.EqualFold reports them equal.
func userNameKey(name string) string { return directoryKey(foldCase(name)) }

// foldCase maps each rune to the smallest rune of its Unicode simple case
// folding orbit. That orbit is the equivalence strings.EqualFold uses.
func foldCase(value string) string {
	return strings.Map(func(r rune) rune {
		smallest := r
		for folded := unicode.SimpleFold(r); folded != r; folded = unicode.SimpleFold(folded) {
			smallest = min(smallest, folded)
		}
		return smallest
	}, value)
}

// directoryColumns returns the user name key and the external ID key a
// stored user carries. Each is nil, which SQL stores as NULL, when the user
// has no directory profile or the profile has no such value.
func directoryColumns(user User) (userName, externalID any) {
	profile := user.Directory
	if profile == nil {
		return nil, nil
	}
	userName = userNameKey(profile.UserName)
	if profile.ExternalID != "" {
		externalID = directoryKey(profile.ExternalID)
	}
	return userName, externalID
}

// Unlinked reports whether no acquisition path has claimed this directory
// user yet.
func (u User) Unlinked() bool { return strings.HasPrefix(u.Subject, directorySubjectPrefix) }

// Managed reports whether a directory manages this team.
func (t Team) Managed() bool { return t.Directory != nil }

// roleClaims are the facts the role mapping reads for one user: the email
// a provider verified, the provider's groups, and the directory's groups.
func roleClaims(user User, directoryGroups []string) RoleClaims {
	groups := slices.Concat(user.ProviderGroups, directoryGroups)
	return RoleClaims{Email: user.Email, EmailVerified: user.EmailVerified, Groups: groups}
}

// groupReader names the directory teams one user belongs to. A zero value
// reads no groups.
type groupReader struct {
	teams       TeamRepository
	memberships MembershipRepository
}

func (g groupReader) names(ctx context.Context, userID string) ([]string, error) {
	teams, err := g.list(ctx, userID)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(teams))
	for _, team := range teams {
		names = append(names, team.Name)
	}
	return names, nil
}

func (g groupReader) list(ctx context.Context, userID string) ([]Team, error) {
	if g.teams == nil || g.memberships == nil {
		return nil, nil
	}
	memberships, err := g.memberships.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	var teams []Team
	for _, membership := range memberships {
		team, err := g.teams.GetByID(ctx, membership.TeamID)
		if errors.Is(err, ErrTeamNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if team.Team.Managed() {
			teams = append(teams, team.Team)
		}
	}
	return teams, nil
}

// eachUser visits every stored user in id order until visit returns false.
func eachUser(ctx context.Context, users UserRepository, visit func(UserRecord) bool) error {
	for offset := 0; ; offset += defaultListLimit {
		page, err := users.List(ctx, defaultListLimit, offset)
		if err != nil {
			return err
		}
		for _, record := range page {
			if !visit(record) {
				return nil
			}
		}
		if len(page) < defaultListLimit {
			return nil
		}
	}
}

// eachTeam visits every stored team in id order.
func eachTeam(ctx context.Context, teams TeamRepository, visit func(TeamRecord)) error {
	for offset := 0; ; offset += defaultListLimit {
		page, err := teams.List(ctx, defaultListLimit, offset)
		if err != nil {
			return err
		}
		for _, record := range page {
			visit(record)
		}
		if len(page) < defaultListLimit {
			return nil
		}
	}
}

// directoryMatch finds the one directory user an authentication with a
// verified email links to. It returns ErrUserNotFound when none matches.
func directoryMatch(ctx context.Context, users UserRepository, email string) (UserRecord, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return UserRecord{}, ErrUserNotFound
	}
	var matches []UserRecord
	err := eachUser(ctx, users, func(record UserRecord) bool {
		profile := record.User.Directory
		if profile != nil && (strings.EqualFold(profile.UserName, email) || strings.EqualFold(profile.Email, email)) {
			matches = append(matches, record)
		}
		return true
	})
	if err != nil {
		return UserRecord{}, err
	}
	switch {
	case len(matches) == 0:
		return UserRecord{}, ErrUserNotFound
	case len(matches) > 1 || !matches[0].User.Unlinked():
		return UserRecord{}, ErrDirectoryLinkRefused
	default:
		return matches[0], nil
	}
}

// Directory applies directory provisioning to the identity repositories
// and keeps each affected user's mapped role current.
type Directory struct {
	repositories Repositories
	roles        RoleMapping
}

// NewDirectory builds the directory over the identity repositories and the
// operator's role mapping.
func NewDirectory(repositories Repositories, roles RoleMapping) (*Directory, error) {
	if repositories.Users == nil || repositories.Teams == nil || repositories.Memberships == nil {
		return nil, ErrDirectoryRequired
	}
	return &Directory{repositories: repositories, roles: roles}, nil
}

func (d *Directory) groups() groupReader {
	return groupReader{teams: d.repositories.Teams, memberships: d.repositories.Memberships}
}

// Users returns one page of the directory users a query matches, in id
// order, and the number of directory users it matches.
func (d *Directory) Users(ctx context.Context, query DirectoryUserQuery) ([]UserRecord, int, error) {
	return d.repositories.Users.ListDirectory(ctx, query)
}

// User returns one directory user. A user the directory does not manage
// reads as not found.
func (d *Directory) User(ctx context.Context, id string) (UserRecord, error) {
	record, err := d.repositories.Users.GetByID(ctx, id)
	if err != nil {
		return UserRecord{}, err
	}
	if record.User.Directory == nil {
		return UserRecord{}, ErrUserNotFound
	}
	return record, nil
}

// CreateUser provisions a user. An existing user that authenticated before
// provisioning is adopted only when a provider verified its matching email.
//
// The store refuses a user name another directory user holds, so of two
// concurrent creates with one name, one gets ErrDirectoryUserTaken. The read
// before the write only answers the common case early.
func (d *Directory) CreateUser(ctx context.Context, profile DirectoryProfile, active bool) (UserRecord, error) {
	if err := profile.validate(); err != nil {
		return UserRecord{}, err
	}
	for range resolveAttempts {
		_, err := d.repositories.Users.GetByDirectoryUserName(ctx, profile.UserName)
		if err == nil {
			return UserRecord{}, ErrDirectoryUserTaken
		}
		if !errors.Is(err, ErrUserNotFound) {
			return UserRecord{}, err
		}
		candidates, err := d.adoptionCandidates(ctx, profile)
		switch {
		case err != nil:
			return UserRecord{}, err
		case len(candidates) > 1 || len(candidates) == 1 && !candidates[0].User.EmailVerified:
			return UserRecord{}, ErrDirectoryAdoptionRefused
		case len(candidates) == 1:
			adopted := candidates[0].User
			adopted.Directory = &profile
			adopted.Deactivated = !active
			record, err := d.repositories.Users.Update(ctx, adopted, candidates[0].Revision)
			if errors.Is(err, ErrUserConflict) {
				// Another write changed the candidate after the read, and
				// it can be a concurrent create that adopted it. Read again.
				continue
			}
			return record, err
		}
		id := uuid.NewString()
		return d.repositories.Users.Create(ctx, User{
			ID:          id,
			Subject:     placeholderSubject(id),
			Email:       profile.Email,
			DisplayName: profile.DisplayName,
			Directory:   &profile,
			Deactivated: !active,
		})
	}
	return UserRecord{}, fmt.Errorf("provision %s: %w after %d attempts", profile.UserName, ErrUserConflict, resolveAttempts)
}

// adoptionCandidates returns each user outside the directory whose email
// matches the profile's user name or email.
func (d *Directory) adoptionCandidates(ctx context.Context, profile DirectoryProfile) ([]UserRecord, error) {
	var candidates []UserRecord
	err := eachUser(ctx, d.repositories.Users, func(record UserRecord) bool {
		user := record.User
		if user.Directory == nil && user.Email != "" && (strings.EqualFold(user.Email, profile.UserName) || strings.EqualFold(user.Email, profile.Email)) {
			candidates = append(candidates, record)
		}
		return true
	})
	return candidates, err
}

// ReplaceUser stores a new directory profile and active state. A nonzero
// expected revision must match the stored one.
func (d *Directory) ReplaceUser(ctx context.Context, id string, profile DirectoryProfile, active bool, expected uint64) (UserRecord, error) {
	if err := profile.validate(); err != nil {
		return UserRecord{}, err
	}
	current, err := d.User(ctx, id)
	if err != nil {
		return UserRecord{}, err
	}
	if expected != 0 && expected != current.Revision {
		return UserRecord{}, ErrUserConflict
	}
	// The store refuses a user name another directory user holds with
	// ErrDirectoryUserTaken.
	next := current.User
	next.Directory = &profile
	next.Deactivated = !active
	if next.Unlinked() {
		// Authentication owns the profile of a linked user. Until then the
		// directory's values are the only ones.
		next.Email, next.DisplayName = profile.Email, profile.DisplayName
	}
	return d.repositories.Users.Update(ctx, next, current.Revision)
}

// DeleteUser removes a directory user with its memberships and grants.
// Usage and audit records name the user and stay.
func (d *Directory) DeleteUser(ctx context.Context, id string, expected uint64) error {
	current, err := d.User(ctx, id)
	if err != nil {
		return err
	}
	if expected != 0 && expected != current.Revision {
		return ErrUserConflict
	}
	return d.repositories.Users.Delete(ctx, id, current.Revision)
}

// UserGroups returns the directory teams one user belongs to.
func (d *Directory) UserGroups(ctx context.Context, userID string) ([]Team, error) {
	return d.groups().list(ctx, userID)
}

// DirectoryTeam is a directory team with its member user IDs.
type DirectoryTeam struct {
	Record  TeamRecord
	Members []string
}

// Groups returns every directory team in id order.
func (d *Directory) Groups(ctx context.Context) ([]DirectoryTeam, error) {
	var records []TeamRecord
	err := eachTeam(ctx, d.repositories.Teams, func(record TeamRecord) {
		if record.Team.Managed() {
			records = append(records, record)
		}
	})
	if err != nil {
		return nil, err
	}
	groups := make([]DirectoryTeam, 0, len(records))
	for _, record := range records {
		members, err := d.members(ctx, record.Team.ID)
		if err != nil {
			return nil, err
		}
		groups = append(groups, DirectoryTeam{Record: record, Members: members})
	}
	return groups, nil
}

// Group returns one directory team. A team the directory does not manage
// reads as not found.
func (d *Directory) Group(ctx context.Context, id string) (DirectoryTeam, error) {
	record, err := d.repositories.Teams.GetByID(ctx, id)
	if err != nil {
		return DirectoryTeam{}, err
	}
	if !record.Team.Managed() {
		return DirectoryTeam{}, ErrTeamNotFound
	}
	members, err := d.members(ctx, id)
	if err != nil {
		return DirectoryTeam{}, err
	}
	return DirectoryTeam{Record: record, Members: members}, nil
}

func (d *Directory) members(ctx context.Context, teamID string) ([]string, error) {
	memberships, err := d.repositories.Memberships.ListByTeam(ctx, teamID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(memberships))
	for _, membership := range memberships {
		ids = append(ids, membership.UserID)
	}
	return ids, nil
}

// CreateGroup provisions a team with its members and maps each member's
// role again.
func (d *Directory) CreateGroup(ctx context.Context, name, externalID string, members []string) (DirectoryTeam, []RoleChange, error) {
	if err := d.groupWritable(ctx, "", name, members); err != nil {
		return DirectoryTeam{}, nil, err
	}
	created, err := d.repositories.Teams.Create(ctx, Team{
		ID: uuid.NewString(), Name: name, Directory: &DirectoryGroup{ExternalID: externalID},
	})
	if err != nil {
		return DirectoryTeam{}, nil, err
	}
	stored, err := d.setMembers(ctx, created.Team.ID, nil, members)
	if err != nil {
		return DirectoryTeam{}, nil, err
	}
	changes, err := d.remap(ctx, d.affected([]string{name}, stored))
	return DirectoryTeam{Record: created, Members: stored}, changes, err
}

// ReplaceGroup stores a new name and member set, and maps the role of each
// user the change affects. A nonzero expected revision must match.
func (d *Directory) ReplaceGroup(ctx context.Context, id, name, externalID string, members []string, expected uint64) (DirectoryTeam, []RoleChange, error) {
	current, err := d.Group(ctx, id)
	if err != nil {
		return DirectoryTeam{}, nil, err
	}
	if expected != 0 && expected != current.Record.Revision {
		return DirectoryTeam{}, nil, ErrTeamConflict
	}
	if err := d.groupWritable(ctx, id, name, members); err != nil {
		return DirectoryTeam{}, nil, err
	}
	next := current.Record.Team
	next.Name = name
	next.Directory = &DirectoryGroup{ExternalID: externalID}
	// The team update comes first: its revision guard orders concurrent
	// writers, and it moves the group version even when only members change.
	updated, err := d.repositories.Teams.Update(ctx, next, current.Record.Revision)
	if err != nil {
		return DirectoryTeam{}, nil, err
	}
	stored, err := d.setMembers(ctx, id, current.Members, members)
	if err != nil {
		return DirectoryTeam{}, nil, err
	}
	changes, err := d.remap(ctx, d.affected([]string{current.Record.Team.Name, name}, current.Members, stored))
	return DirectoryTeam{Record: updated, Members: stored}, changes, err
}

// DeleteGroup removes a directory team and maps each former member's role
// again.
func (d *Directory) DeleteGroup(ctx context.Context, id string, expected uint64) ([]RoleChange, error) {
	current, err := d.Group(ctx, id)
	if err != nil {
		return nil, err
	}
	if expected != 0 && expected != current.Record.Revision {
		return nil, ErrTeamConflict
	}
	if err := d.repositories.Teams.Delete(ctx, id, current.Record.Revision); err != nil {
		return nil, err
	}
	return d.remap(ctx, d.affected([]string{current.Record.Team.Name}, current.Members))
}

// affected returns the users whose role a change to the named groups can
// move. Only a group the role mapping names moves a role. Every member is
// mapped again, so a retry repairs a remap that failed earlier.
func (d *Directory) affected(names []string, members ...[]string) []string {
	if len(d.roles.named(names)) == 0 {
		return nil
	}
	return union(members...)
}

// groupWritable checks a team name against every other team, and each
// member against the directory users.
func (d *Directory) groupWritable(ctx context.Context, id, name string, members []string) error {
	if strings.TrimSpace(name) == "" || len(name) > maxNameLength {
		return ErrInvalidName
	}
	taken := false
	err := eachTeam(ctx, d.repositories.Teams, func(record TeamRecord) {
		if record.Team.ID != id && strings.EqualFold(record.Team.Name, name) {
			taken = true
		}
	})
	if err != nil {
		return err
	}
	if taken {
		return ErrDirectoryGroupTaken
	}
	for _, member := range members {
		if _, err := d.User(ctx, member); errors.Is(err, ErrUserNotFound) || errors.Is(err, ErrMissingID) {
			return fmt.Errorf("%w: %s", ErrDirectoryMemberUnknown, member)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// setMembers moves the stored memberships from current to wanted and
// returns the stored set.
func (d *Directory) setMembers(ctx context.Context, teamID string, current, wanted []string) ([]string, error) {
	wanted = union(wanted)
	for _, userID := range wanted {
		if slices.Contains(current, userID) {
			continue
		}
		_, err := d.repositories.Memberships.Add(ctx, Membership{UserID: userID, TeamID: teamID})
		if err != nil && !errors.Is(err, ErrMembershipConflict) {
			return nil, err
		}
	}
	for _, userID := range current {
		if slices.Contains(wanted, userID) {
			continue
		}
		err := d.repositories.Memberships.Remove(ctx, userID, teamID)
		if err != nil && !errors.Is(err, ErrMembershipNotFound) {
			return nil, err
		}
	}
	return wanted, nil
}

// remap applies the role mapping to each user again and returns the role
// changes it stored.
func (d *Directory) remap(ctx context.Context, userIDs []string) ([]RoleChange, error) {
	var changes []RoleChange
	for _, userID := range userIDs {
		change, err := d.remapOne(ctx, userID)
		if err != nil {
			return changes, err
		}
		if change != nil {
			changes = append(changes, *change)
		}
	}
	return changes, nil
}

func (d *Directory) remapOne(ctx context.Context, userID string) (*RoleChange, error) {
	for range resolveAttempts {
		record, err := d.repositories.Users.GetByID(ctx, userID)
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		groups, err := d.groups().names(ctx, userID)
		if err != nil {
			return nil, err
		}
		updated := d.roles.apply(record.User, roleClaims(record.User, groups))
		if updated.Role == record.User.Role && updated.RoleSource == record.User.RoleSource {
			return nil, nil
		}
		_, err = d.repositories.Users.Update(ctx, updated, record.Revision)
		if errors.Is(err, ErrUserConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return roleChange(userID, record.User.EffectiveRole(), updated.EffectiveRole()), nil
	}
	return nil, fmt.Errorf("map role for %s: %w after %d attempts", userID, ErrUserConflict, resolveAttempts)
}

// union returns the distinct values of every list in first-seen order.
func union(lists ...[]string) []string {
	var values []string
	for _, list := range lists {
		for _, value := range list {
			if !slices.Contains(values, value) {
				values = append(values, value)
			}
		}
	}
	return values
}
