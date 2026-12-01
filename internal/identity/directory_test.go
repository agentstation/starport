package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/markbates/goth"
	"github.com/stretchr/testify/require"
)

// directoryFixture is one set of repositories behind both the directory and
// an OAuth acquisition path.
type directoryFixture struct {
	repositories Repositories
	directory    *Directory
	path         *Authenticator
	provider     *fakeProvider
}

func newDirectoryFixture(t *testing.T, mapping RoleMapping) directoryFixture {
	t.Helper()
	repositories := newTestRepositories(t)
	provider := &fakeProvider{name: "google"}
	goth.UseProviders(provider)
	t.Cleanup(func() { delete(goth.GetProviders(), provider.Name()) })
	require.NoError(t, ensureGothicStore())
	path, err := newAuthenticator(repositories.Users, map[string]acquisitionPath{"google": &gothicPath{}})
	require.NoError(t, err)
	path.roles = mapping
	path.groups = groupReader{teams: repositories.Teams, memberships: repositories.Memberships}
	directory, err := NewDirectory(repositories, mapping)
	require.NoError(t, err)
	return directoryFixture{repositories: repositories, directory: directory, path: path, provider: provider}
}

// arrive drives one Google dance for the given profile and returns what
// Complete returned.
func (f directoryFixture) arrive(t *testing.T, id, email string, verified bool) (Completion, error) {
	t.Helper()
	f.provider.profile = goth.User{UserID: id, Email: email, RawData: map[string]any{"verified_email": verified}}
	begin := httptest.NewRecorder()
	require.NoError(t, f.path.Begin(begin, httptest.NewRequest(http.MethodGet, "/console/identity/google", nil), "google"))
	consent, err := url.Parse(begin.Header().Get("Location"))
	require.NoError(t, err)
	callback := httptest.NewRequest(http.MethodGet,
		CallbackPath("google")+"?state="+url.QueryEscape(consent.Query().Get("state"))+"&code=granted", nil)
	for _, cookie := range begin.Result().Cookies() {
		callback.AddCookie(cookie)
	}
	return f.path.Complete(httptest.NewRecorder(), callback, "google")
}

func (f directoryFixture) user(t *testing.T, id string) User {
	t.Helper()
	record, err := f.repositories.Users.GetByID(context.Background(), id)
	require.NoError(t, err)
	return record.User
}

func TestDirectoryUserLinksAtTheFirstVerifiedAuthentication(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{})
	created, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "ada@example.com", Email: "ada@example.com", DisplayName: "Ada"}, true)
	require.NoError(t, err)
	require.True(t, created.User.Unlinked())
	require.Equal(t, "ada@example.com", created.User.Email)
	require.False(t, created.User.EmailVerified, "a directory email is never verified")

	// An unverified email links nothing: the arrival is a different person.
	_, err = fixture.arrive(t, "g-other", "ada@example.com", false)
	require.NoError(t, err)
	require.True(t, fixture.user(t, created.User.ID).Unlinked())

	completion, err := fixture.arrive(t, "g-ada", "ADA@example.com", true)
	require.NoError(t, err)
	require.Equal(t, "google:g-ada", completion.Subject)
	linked := fixture.user(t, created.User.ID)
	require.Equal(t, "google:g-ada", linked.Subject)
	require.False(t, linked.Unlinked())
	require.True(t, linked.EmailVerified)
	require.Equal(t, "ada@example.com", linked.Directory.UserName)

	// The link is final: a second provider subject with the same email is refused.
	_, err = fixture.arrive(t, "g-imposter", "ada@example.com", true)
	require.ErrorIs(t, err, ErrDirectoryLinkRefused)
}

func TestTheLinkSubjectStaysUnique(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{})
	_, err := fixture.arrive(t, "g-taken", "someone@example.com", true)
	require.NoError(t, err)
	created, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "grace@example.com"}, true)
	require.NoError(t, err)
	next := created.User
	next.Subject = "google:g-taken"
	_, err = fixture.repositories.Users.Update(ctx, next, created.Revision)
	require.ErrorIs(t, err, ErrUserConflict)

	// A linked subject never changes again.
	next.Subject = "google:g-grace"
	linked, err := fixture.repositories.Users.Update(ctx, next, created.Revision)
	require.NoError(t, err)
	linked.User.Subject = "google:g-moved"
	moved, err := fixture.repositories.Users.Update(ctx, linked.User, linked.Revision)
	require.NoError(t, err)
	require.Equal(t, "google:g-grace", moved.User.Subject)
}

func TestADeactivatedUserCannotAuthenticate(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{})
	created, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "lin@example.com"}, true)
	require.NoError(t, err)
	_, err = fixture.arrive(t, "g-lin", "lin@example.com", true)
	require.NoError(t, err)

	current := fixture.user(t, created.User.ID)
	resolver, err := NewAccountResolver(fixture.repositories.Users, fixture.repositories.AccountGrants)
	require.NoError(t, err)
	_, err = fixture.repositories.AccountGrants.Add(ctx, AccountGrant{UserID: current.ID, AccountID: "account-one"})
	require.NoError(t, err)
	reachable, err := resolver.ReachableAccounts(ctx, "google:g-lin")
	require.NoError(t, err)
	require.Equal(t, []string{"account-one"}, reachable)

	record, err := fixture.repositories.Users.GetByID(ctx, current.ID)
	require.NoError(t, err)
	_, err = fixture.directory.ReplaceUser(ctx, current.ID, *current.Directory, false, record.Revision)
	require.NoError(t, err)
	_, err = fixture.arrive(t, "g-lin", "lin@example.com", true)
	require.ErrorIs(t, err, ErrUserDeactivated)

	// An unlinked user provisioned inactive cannot link either.
	_, err = fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "max@example.com"}, false)
	require.NoError(t, err)
	_, err = fixture.arrive(t, "g-max", "max@example.com", true)
	require.ErrorIs(t, err, ErrUserDeactivated)

	reachable, err = resolver.ReachableAccounts(ctx, "google:g-lin")
	require.NoError(t, err)
	require.Empty(t, reachable)
}

func TestDirectoryAdoptsOnlyAVerifiedExistingUser(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{})
	verified, err := fixture.arrive(t, "g-ver", "verified@example.com", true)
	require.NoError(t, err)
	_, err = fixture.arrive(t, "g-unver", "unverified@example.com", false)
	require.NoError(t, err)

	adopted, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "verified@example.com"}, true)
	require.NoError(t, err)
	require.Equal(t, verified.Subject, adopted.User.Subject)
	require.NotNil(t, adopted.User.Directory)

	_, err = fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "unverified@example.com"}, true)
	require.ErrorIs(t, err, ErrDirectoryAdoptionRefused)
	_, err = fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "VERIFIED@example.com"}, true)
	require.ErrorIs(t, err, ErrDirectoryUserTaken)
	_, err = fixture.directory.CreateUser(ctx, DirectoryProfile{}, true)
	require.ErrorIs(t, err, ErrInvalidName)
}

func TestDirectoryReplaceAndDeleteUser(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{})
	first, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "one@example.com"}, true)
	require.NoError(t, err)
	second, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "two@example.com"}, true)
	require.NoError(t, err)

	_, err = fixture.directory.ReplaceUser(ctx, first.User.ID, DirectoryProfile{UserName: "Two@example.com"}, true, 0)
	require.ErrorIs(t, err, ErrDirectoryUserTaken)
	_, err = fixture.directory.ReplaceUser(ctx, first.User.ID, DirectoryProfile{UserName: "one@example.com"}, true, first.Revision+5)
	require.ErrorIs(t, err, ErrUserConflict)
	replaced, err := fixture.directory.ReplaceUser(ctx, first.User.ID, DirectoryProfile{UserName: "uno@example.com", DisplayName: "Uno"}, true, first.Revision)
	require.NoError(t, err)
	require.Equal(t, "Uno", replaced.User.DisplayName)
	require.Greater(t, replaced.Revision, first.Revision)

	group, _, err := fixture.directory.CreateGroup(ctx, "Engineering", "ext-eng", []string{first.User.ID, second.User.ID})
	require.NoError(t, err)
	require.NoError(t, fixture.directory.DeleteUser(ctx, second.User.ID, 0))
	_, err = fixture.directory.User(ctx, second.User.ID)
	require.ErrorIs(t, err, ErrUserNotFound)
	current, err := fixture.directory.Group(ctx, group.Record.Team.ID)
	require.NoError(t, err)
	require.Equal(t, []string{first.User.ID}, current.Members)

	users, total, err := fixture.directory.Users(ctx, DirectoryUserQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, users, 1)
	require.Equal(t, 1, total)
}

func TestDirectoryGroupMembershipMapsTheRole(t *testing.T) {
	ctx := context.Background()
	mapping := RoleMapping{AdminGroups: []string{"Starport Admins"}, AuditorGroups: []string{"Starport Auditors"}}
	fixture := newDirectoryFixture(t, mapping)
	ada, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "ada@example.com"}, true)
	require.NoError(t, err)
	bob, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "bob@example.com"}, true)
	require.NoError(t, err)

	admins, changes, err := fixture.directory.CreateGroup(ctx, "Starport Admins", "", []string{ada.User.ID})
	require.NoError(t, err)
	require.Equal(t, []RoleChange{{UserID: ada.User.ID, From: RoleMember, To: RoleAdmin}}, changes)
	require.Equal(t, RoleAdmin, fixture.user(t, ada.User.ID).Role)
	require.Equal(t, RoleSourceMapping, fixture.user(t, ada.User.ID).RoleSource)

	// A group with no rule changes nothing.
	_, changes, err = fixture.directory.CreateGroup(ctx, "Engineering", "", []string{ada.User.ID, bob.User.ID})
	require.NoError(t, err)
	require.Empty(t, changes)

	// The member moves: one demotion, one promotion, and the group version moves.
	moved, changes, err := fixture.directory.ReplaceGroup(ctx, admins.Record.Team.ID, "Starport Admins", "", []string{bob.User.ID}, admins.Record.Revision)
	require.NoError(t, err)
	require.ElementsMatch(t, []RoleChange{
		{UserID: ada.User.ID, From: RoleAdmin, To: RoleMember},
		{UserID: bob.User.ID, From: RoleMember, To: RoleAdmin},
	}, changes)
	require.Greater(t, moved.Record.Revision, admins.Record.Revision)
	_, _, err = fixture.directory.ReplaceGroup(ctx, admins.Record.Team.ID, "Starport Admins", "", nil, admins.Record.Revision)
	require.ErrorIs(t, err, ErrTeamConflict)

	// A rename to an auditor group maps every member again.
	_, changes, err = fixture.directory.ReplaceGroup(ctx, admins.Record.Team.ID, "Starport Auditors", "", []string{bob.User.ID}, 0)
	require.NoError(t, err)
	require.Equal(t, []RoleChange{{UserID: bob.User.ID, From: RoleAdmin, To: RoleAuditor}}, changes)

	changes, err = fixture.directory.DeleteGroup(ctx, admins.Record.Team.ID, 0)
	require.NoError(t, err)
	require.Equal(t, []RoleChange{{UserID: bob.User.ID, From: RoleAuditor, To: RoleMember}}, changes)
}

func TestDirectoryRemapLeavesAConsoleRoleAlone(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{AdminGroups: []string{"Starport Admins"}})
	ada, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "ada@example.com"}, true)
	require.NoError(t, err)
	_, _, err = AssignRole(ctx, fixture.repositories.Users, ada.User.ID, RoleAuditor)
	require.NoError(t, err)
	_, changes, err := fixture.directory.CreateGroup(ctx, "Engineering", "", []string{ada.User.ID})
	require.NoError(t, err)
	require.Empty(t, changes)
	require.Equal(t, RoleSourceConsole, fixture.user(t, ada.User.ID).RoleSource)
}

func TestDirectoryAndProviderGroupsBothFeedTheRole(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{AdminGroups: []string{"Starport Admins"}})
	ada, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "ada@example.com"}, true)
	require.NoError(t, err)
	_, _, err = fixture.directory.CreateGroup(ctx, "Starport Admins", "", []string{ada.User.ID})
	require.NoError(t, err)

	// Google sends no groups. The directory group keeps the admin role.
	completion, err := fixture.arrive(t, "g-ada", "ada@example.com", true)
	require.NoError(t, err)
	require.Nil(t, completion.RoleChange)
	require.Equal(t, RoleAdmin, fixture.user(t, ada.User.ID).Role)

	// A provider group the mapping names survives a directory change.
	bob, err := fixture.directory.CreateUser(ctx, DirectoryProfile{UserName: "bob@example.com"}, true)
	require.NoError(t, err)
	record, err := fixture.repositories.Users.GetByID(ctx, bob.User.ID)
	require.NoError(t, err)
	next := record.User
	next.ProviderGroups = fixture.path.roles.named([]string{"Engineering", "Starport Admins", "Starport Admins"})
	require.Equal(t, []string{"Starport Admins"}, next.ProviderGroups)
	next = fixture.path.roles.apply(next, roleClaims(next, nil))
	_, err = fixture.repositories.Users.Update(ctx, next, record.Revision)
	require.NoError(t, err)
	_, changes, err := fixture.directory.CreateGroup(ctx, "Engineering", "", []string{bob.User.ID})
	require.NoError(t, err)
	require.Empty(t, changes)
	require.Equal(t, RoleAdmin, fixture.user(t, bob.User.ID).Role)
}

func TestDirectoryGroupRefusals(t *testing.T) {
	ctx := context.Background()
	fixture := newDirectoryFixture(t, RoleMapping{})
	_, err := fixture.repositories.Teams.Create(ctx, Team{ID: "console-team", Name: "Platform"})
	require.NoError(t, err)
	_, err = fixture.arrive(t, "g-plain", "plain@example.com", true)
	require.NoError(t, err)
	plain, err := fixture.repositories.Users.GetBySubject(ctx, "google:g-plain")
	require.NoError(t, err)

	_, _, err = fixture.directory.CreateGroup(ctx, "platform", "", nil)
	require.ErrorIs(t, err, ErrDirectoryGroupTaken)
	_, _, err = fixture.directory.CreateGroup(ctx, "Data", "", []string{plain.User.ID})
	require.ErrorIs(t, err, ErrDirectoryMemberUnknown)
	_, _, err = fixture.directory.CreateGroup(ctx, "Data", "", []string{"missing"})
	require.ErrorIs(t, err, ErrDirectoryMemberUnknown)
	_, _, err = fixture.directory.CreateGroup(ctx, " ", "", nil)
	require.ErrorIs(t, err, ErrInvalidName)

	// A console team is not a directory group.
	_, err = fixture.directory.Group(ctx, "console-team")
	require.ErrorIs(t, err, ErrTeamNotFound)
	_, err = fixture.directory.User(ctx, plain.User.ID)
	require.ErrorIs(t, err, ErrUserNotFound)
	groups, err := fixture.directory.Groups(ctx)
	require.NoError(t, err)
	require.Empty(t, groups)
}
