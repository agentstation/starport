package identity

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/markbates/goth"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/sqlstore"
)

func TestParseRole(t *testing.T) {
	for _, name := range []string{"member", "auditor", "admin"} {
		role, err := ParseRole(name)
		require.NoError(t, err)
		require.Equal(t, Role(name), role)
	}
	for _, name := range []string{"", "Admin", "owner", " admin"} {
		_, err := ParseRole(name)
		require.ErrorIs(t, err, ErrInvalidRole, name)
	}
}

// TestUserRoleCanonicalForm holds the stored form: member is the absent
// field, and only auditor or admin with a known source is written.
func TestUserRoleCanonicalForm(t *testing.T) {
	base := User{ID: "u", Subject: "google:1"}
	require.NoError(t, base.Validate())
	require.Equal(t, RoleMember, base.EffectiveRole())

	for _, valid := range []User{
		base.withRole(RoleAuditor, RoleSourceConsole),
		base.withRole(RoleAdmin, RoleSourceMapping),
		base.withRole(RoleAdmin, RoleSourceMapping).withRole(RoleMember, RoleSourceConsole),
	} {
		require.NoError(t, valid.Validate())
	}
	require.Equal(t, base, base.withRole(RoleAdmin, RoleSourceMapping).withRole(RoleMember, RoleSourceConsole))

	invalid := []User{
		{ID: "u", Subject: "google:1", Role: RoleMember},
		{ID: "u", Subject: "google:1", Role: "owner", RoleSource: RoleSourceConsole},
		{ID: "u", Subject: "google:1", Role: RoleAdmin},
		{ID: "u", Subject: "google:1", Role: RoleAdmin, RoleSource: "scim"},
		{ID: "u", Subject: "google:1", RoleSource: RoleSourceConsole},
	}
	for _, user := range invalid {
		require.Error(t, user.Validate(), "%+v", user)
	}
}

// TestLegacyUserRecordReadsAsMember holds the no-migration claim: a record
// written before roles existed decodes, validates, and reads as member.
func TestLegacyUserRecordReadsAsMember(t *testing.T) {
	legacy := `{"schema_version":1,"revision":3,"user":{"id":"u","subject":"google:1","email":"a@example.com","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}}`
	stored, err := decodeUser(legacy)
	require.NoError(t, err)
	require.Equal(t, RoleMember, stored.User.EffectiveRole())

	corrupt := `{"schema_version":1,"revision":3,"user":{"id":"u","subject":"google:1","role":"member","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}}`
	_, err = decodeUser(corrupt)
	require.ErrorIs(t, err, ErrCorruptUser)
}

// TestRoleRoundTripsThroughTheRepository holds the durable half on the
// embedded store, or on PostgreSQL when TEST_IDENTITY_POSTGRES_URL names
// one: the role lives in the record document, so every dialect stores it
// with no migration, and it reads back by id and by subject.
func TestRoleRoundTripsThroughTheRepository(t *testing.T) {
	cfg := sqlstore.Config{Type: sqlstore.TypeSQLite}
	if address := os.Getenv("TEST_IDENTITY_POSTGRES_URL"); address != "" {
		cfg = sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: address}}
	}
	db, err := sqlstore.Open(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(t.Context()))
	repositories, err := Open(db)
	require.NoError(t, err)
	users := repositories.Users
	ctx := context.Background()
	suffix := rand.Text()
	userID, subject := "u-role-"+suffix, "google:role-"+suffix
	created, err := users.Create(ctx, User{ID: userID, Subject: subject})
	require.NoError(t, err)
	require.Equal(t, RoleMember, created.User.EffectiveRole())

	updated, change, err := AssignRole(ctx, users, userID, RoleAuditor)
	require.NoError(t, err)
	require.Equal(t, &RoleChange{UserID: userID, From: RoleMember, To: RoleAuditor}, change)
	require.Equal(t, RoleSourceConsole, updated.User.RoleSource)

	read, err := users.GetBySubject(ctx, subject)
	require.NoError(t, err)
	require.Equal(t, RoleAuditor, read.User.EffectiveRole())
	require.Equal(t, updated.Revision, read.Revision)

	// An assignment that changes nothing writes nothing.
	same, change, err := AssignRole(ctx, users, userID, RoleAuditor)
	require.NoError(t, err)
	require.Nil(t, change)
	require.Equal(t, read.Revision, same.Revision)

	_, _, err = AssignRole(ctx, users, userID, Role("owner"))
	require.ErrorIs(t, err, ErrInvalidRole)
	_, _, err = AssignRole(ctx, users, "missing", RoleAdmin)
	require.ErrorIs(t, err, ErrUserNotFound)
}

// TestAssignRoleRefusesAMappedRole holds the ownership rule: a role the
// operator's mapping set is not the console's to change.
func TestAssignRoleRefusesAMappedRole(t *testing.T) {
	users := newTestRepositories(t).Users
	ctx := context.Background()
	_, err := users.Create(ctx, User{ID: "u-mapped", Subject: "workos:1", Role: RoleAdmin, RoleSource: RoleSourceMapping})
	require.NoError(t, err)
	_, change, err := AssignRole(ctx, users, "u-mapped", RoleMember)
	require.ErrorIs(t, err, ErrRoleManagedByMapping)
	require.Nil(t, change)
	read, err := users.GetByID(ctx, "u-mapped")
	require.NoError(t, err)
	require.Equal(t, RoleAdmin, read.User.EffectiveRole())
}

// TestRoleMappingResolve holds the mapping rule: groups match exactly,
// emails match without case and only when verified, and the highest
// matching role wins.
func TestRoleMappingResolve(t *testing.T) {
	mapping := RoleMapping{
		AdminGroups:   []string{"platform-admins"},
		AdminEmails:   []string{"Root@Example.com"},
		AuditorGroups: []string{"auditors", "platform-admins-readonly"},
		AuditorEmails: []string{"audit@example.com"},
	}
	for _, tc := range []struct {
		name    string
		claims  RoleClaims
		role    Role
		matched bool
	}{
		{"no facts", RoleClaims{}, RoleMember, false},
		{"admin group", RoleClaims{Groups: []string{"platform-admins"}}, RoleAdmin, true},
		{"group case differs", RoleClaims{Groups: []string{"Platform-Admins"}}, RoleMember, false},
		{"auditor group", RoleClaims{Groups: []string{"auditors"}}, RoleAuditor, true},
		{"both groups pick admin", RoleClaims{Groups: []string{"auditors", "platform-admins"}}, RoleAdmin, true},
		{"verified admin email", RoleClaims{Email: "root@example.com", EmailVerified: true}, RoleAdmin, true},
		{"unverified admin email", RoleClaims{Email: "root@example.com"}, RoleMember, false},
		{"verified auditor email and admin group", RoleClaims{Email: "audit@example.com", EmailVerified: true, Groups: []string{"platform-admins"}}, RoleAdmin, true},
		{"unknown group", RoleClaims{Groups: []string{"engineering"}}, RoleMember, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			role, matched := mapping.Resolve(tc.claims)
			require.Equal(t, tc.role, role)
			require.Equal(t, tc.matched, matched)
		})
	}
	require.NoError(t, mapping.Validate())
	require.ErrorIs(t, RoleMapping{AdminGroups: []string{" "}}.Validate(), ErrInvalidRoleMapping)
	require.False(t, RoleMapping{}.Configured())
	require.True(t, mapping.Configured())
}

// newMappedGothic opens the OAuth path under a role mapping, with the
// GitHub email list served by a stub so the verification call stays
// in-process.
func newMappedGothic(t *testing.T, provider *fakeProvider, mapping RoleMapping, githubEmails string) *Authenticator {
	t.Helper()
	authenticator := newTestGothic(t, provider)
	authenticator.roles = mapping
	path := &gothicPath{}
	if githubEmails != "" {
		stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer access-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(githubEmails))
		}))
		t.Cleanup(stub.Close)
		path.githubEmailURL = stub.URL
	}
	authenticator.paths[provider.Name()] = path
	return authenticator
}

// complete drives one dance and returns the whole completion.
func completeDance(t *testing.T, path *Authenticator, provider string) Completion {
	t.Helper()
	begin := httptest.NewRecorder()
	require.NoError(t, path.Begin(begin, httptest.NewRequest(http.MethodGet, "/console/identity/"+provider, nil), provider))
	consent, err := url.Parse(begin.Header().Get("Location"))
	require.NoError(t, err)
	callback := httptest.NewRequest(http.MethodGet,
		CallbackPath(provider)+"?state="+url.QueryEscape(consent.Query().Get("state"))+"&code=granted", nil)
	for _, cookie := range begin.Result().Cookies() {
		callback.AddCookie(cookie)
	}
	completion, err := path.Complete(httptest.NewRecorder(), callback, provider)
	require.NoError(t, err)
	return completion
}

// TestMappingAppliesAtAuthentication holds the mapping across the seam: a
// verified Google email maps to admin, the change is reported for the
// audit trail, and a later arrival that no longer matches returns a mapped
// role to member.
func TestMappingAppliesAtAuthentication(t *testing.T) {
	provider := &fakeProvider{name: "google", profile: goth.User{
		UserID: "g-1", Email: "root@example.com", RawData: map[string]any{"verified_email": true},
	}}
	mapping := RoleMapping{AdminEmails: []string{"root@example.com"}}
	path := newMappedGothic(t, provider, mapping, "")

	first := completeDance(t, path, "google")
	require.Equal(t, "google:g-1", first.Subject)
	require.NotNil(t, first.RoleChange)
	require.Equal(t, RoleMember, first.RoleChange.From)
	require.Equal(t, RoleAdmin, first.RoleChange.To)
	record, err := path.users.GetBySubject(context.Background(), "google:g-1")
	require.NoError(t, err)
	require.Equal(t, RoleAdmin, record.User.Role)
	require.Equal(t, RoleSourceMapping, record.User.RoleSource)
	require.Equal(t, first.RoleChange.UserID, record.User.ID)

	// The same facts again change nothing and report nothing.
	again := completeDance(t, path, "google")
	require.Nil(t, again.RoleChange)

	// The operator removes the rule: the mapped role returns to member.
	path.roles = RoleMapping{}
	removed := completeDance(t, path, "google")
	require.Equal(t, &RoleChange{UserID: record.User.ID, From: RoleAdmin, To: RoleMember}, removed.RoleChange)
	record, err = path.users.GetBySubject(context.Background(), "google:g-1")
	require.NoError(t, err)
	require.Equal(t, RoleMember, record.User.EffectiveRole())
	require.Empty(t, record.User.RoleSource)
}

// racingUsers changes the user under the first Update, the way a second
// arrival or a console write between resolveUser's read and its write does.
type racingUsers struct {
	UserRepository
	raced bool
}

func (r *racingUsers) Update(ctx context.Context, value User, revision uint64) (UserRecord, error) {
	if !r.raced {
		r.raced = true
		current, err := r.GetByID(ctx, value.ID)
		if err != nil {
			return UserRecord{}, err
		}
		current.User.DisplayName = "changed by another writer"
		if _, err := r.UserRepository.Update(ctx, current.User, current.Revision); err != nil {
			return UserRecord{}, err
		}
	}
	return r.UserRepository.Update(ctx, value, revision)
}

// TestARacedArrivalStillDemotes holds the fail-closed half of the mapping:
// an arrival whose write loses a race reads the user again, so a mapped
// role the operator removed does not survive the race.
func TestARacedArrivalStillDemotes(t *testing.T) {
	provider := &fakeProvider{name: "google", profile: goth.User{
		UserID: "g-race", Email: "root@example.com", RawData: map[string]any{"verified_email": true},
	}}
	path := newMappedGothic(t, provider, RoleMapping{AdminEmails: []string{"root@example.com"}}, "")
	completeDance(t, path, "google")

	racing := &racingUsers{UserRepository: path.users}
	path.users = racing
	path.roles = RoleMapping{}
	completion := completeDance(t, path, "google")
	require.True(t, racing.raced)
	require.NotNil(t, completion.RoleChange)
	require.Equal(t, RoleMember, completion.RoleChange.To)
	record, err := path.users.GetBySubject(context.Background(), "google:g-race")
	require.NoError(t, err)
	require.Equal(t, RoleMember, record.User.EffectiveRole())
}

// TestMappingLeavesAConsoleRoleAlone holds the other half of ownership: a
// role an admin set from the console survives an arrival that matches no
// rule, and a matching rule takes the role over.
func TestMappingLeavesAConsoleRoleAlone(t *testing.T) {
	provider := &fakeProvider{name: "google", profile: goth.User{UserID: "g-2", Email: "person@example.com"}}
	path := newMappedGothic(t, provider, RoleMapping{AuditorEmails: []string{"other@example.com"}}, "")
	completeDance(t, path, "google")
	record, err := path.users.GetBySubject(context.Background(), "google:g-2")
	require.NoError(t, err)
	_, _, err = AssignRole(context.Background(), path.users, record.User.ID, RoleAuditor)
	require.NoError(t, err)

	unmatched := completeDance(t, path, "google")
	require.Nil(t, unmatched.RoleChange)
	record, err = path.users.GetBySubject(context.Background(), "google:g-2")
	require.NoError(t, err)
	require.Equal(t, RoleAuditor, record.User.Role)
	require.Equal(t, RoleSourceConsole, record.User.RoleSource)
}

// TestUnverifiedEmailNeverMaps holds the escalation guard: an email the
// provider did not verify never earns a role, on Google or on GitHub.
func TestUnverifiedEmailNeverMaps(t *testing.T) {
	mapping := RoleMapping{AdminEmails: []string{"root@example.com"}}

	google := &fakeProvider{name: "google", profile: goth.User{
		UserID: "g-3", Email: "root@example.com", RawData: map[string]any{"verified_email": false},
	}}
	path := newMappedGothic(t, google, mapping, "")
	require.Nil(t, completeDance(t, path, "google").RoleChange)

	github := &fakeProvider{name: "github", profile: goth.User{UserID: "h-1", Email: "root@example.com", AccessToken: "access-token"}}
	unverified := newMappedGothic(t, github, mapping, `[{"email":"root@example.com","verified":false,"primary":true}]`)
	require.Nil(t, completeDance(t, unverified, "github").RoleChange)
}

// TestGitHubVerifiedEmailMaps holds the GitHub proof: the path asks the
// email list with the dance's token and maps only a verified address.
func TestGitHubVerifiedEmailMaps(t *testing.T) {
	github := &fakeProvider{name: "github", profile: goth.User{UserID: "h-2", Email: "Root@Example.com", AccessToken: "access-token"}}
	path := newMappedGothic(t, github, RoleMapping{AuditorEmails: []string{"root@example.com"}},
		`[{"email":"other@example.com","verified":true},{"email":"root@example.com","verified":true}]`)
	completion := completeDance(t, path, "github")
	require.NotNil(t, completion.RoleChange)
	require.Equal(t, RoleAuditor, completion.RoleChange.To)
}

// TestWorkOSGroupsMap holds the enterprise path: WorkOS groups feed the
// mapping, and a WorkOS email alone, which WorkOS does not mark verified,
// never does.
func TestWorkOSGroupsMap(t *testing.T) {
	open := func(t *testing.T, profile map[string]any, mapping RoleMapping) *Authenticator {
		t.Helper()
		stub := stubWorkOS(t, profile, http.StatusOK)
		path, err := NewAuthenticator(AcquisitionConfig{
			CallbackBaseURL: "http://localhost:7827",
			WorkOS:          WorkOSConfig{APIKey: "sk_test", ClientID: "client_01", Organization: "org_01H", Endpoint: stub.URL},
			Roles:           mapping,
		}, newTestRepositories(t).Users)
		require.NoError(t, err)
		return path
	}

	grouped := open(t, map[string]any{"id": "prof_g", "email": "a@enterprise.example.com", "groups": []string{"Engineering", "Starport Admins"}},
		RoleMapping{AdminGroups: []string{"Starport Admins"}})
	completion := completeDance(t, grouped, "workos")
	require.NotNil(t, completion.RoleChange)
	require.Equal(t, RoleAdmin, completion.RoleChange.To)

	emailOnly := open(t, map[string]any{"id": "prof_e", "email": "root@enterprise.example.com"},
		RoleMapping{AdminEmails: []string{"root@enterprise.example.com"}})
	require.Nil(t, completeDance(t, emailOnly, "workos").RoleChange)
}

// TestAcquisitionRefusesAnInvalidMapping keeps a malformed rule from
// starting the gateway.
func TestAcquisitionRefusesAnInvalidMapping(t *testing.T) {
	err := AcquisitionConfig{
		CallbackBaseURL: "http://localhost:7827",
		OAuthProviders:  []OAuthProvider{{Name: "google", ClientID: "id", ClientSecret: "secret"}},
		Roles:           RoleMapping{AuditorEmails: []string{""}},
	}.Validate()
	require.ErrorIs(t, err, ErrInvalidRoleMapping)
}
