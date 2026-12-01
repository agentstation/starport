package authorization

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/authorization/revision"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
)

// TestRoleScopes holds the one role-to-scope rule: member holds the account
// scopes, auditor adds admin:read, admin adds admin, and nothing below admin
// holds admin.
func TestRoleScopes(t *testing.T) {
	member := RoleScopes(identity.RoleMember)
	require.Equal(t, apikey.DefaultAnonymousScopes(), member)
	require.Equal(t, apikey.AdminAccessNone, apikey.APIKey{Scopes: member}.AdminAccess())

	auditor := RoleScopes(identity.RoleAuditor)
	require.Contains(t, auditor, apikey.ScopeAdminRead)
	require.NotContains(t, auditor, apikey.ScopeAdmin)
	require.Equal(t, apikey.AdminAccessRead, apikey.APIKey{Scopes: auditor}.AdminAccess())

	admin := RoleScopes(identity.RoleAdmin)
	require.Contains(t, admin, apikey.ScopeAdmin)
	require.Equal(t, apikey.AdminAccessWrite, apikey.APIKey{Scopes: admin}.AdminAccess())

	// A value that is not a role never reaches the admin plane.
	require.Equal(t, member, RoleScopes("owner"))
	require.Equal(t, member, RoleScopes(""))

	// Each call returns a fresh slice, so a caller cannot widen the next.
	first := RoleScopes(identity.RoleMember)
	first[0] = apikey.ScopeAdmin
	require.NotContains(t, RoleScopes(identity.RoleMember), apikey.ScopeAdmin)
}

// TestAnonymousHoldsNoAdminScope keeps the auth-disabled default below the
// whole admin plane, the read half included.
func TestAnonymousHoldsNoAdminScope(t *testing.T) {
	require.Equal(t, apikey.AdminAccessNone, apikey.Anonymous(nil).AdminAccess())
	require.NotContains(t, apikey.DefaultAnonymousScopes(), apikey.ScopeAdminRead)
}

// TestSessionScopesFollowTheRole holds the minting contract: a console
// session carries the scopes its user's role names, and no other path to
// the admin plane exists.
func TestSessionScopesFollowTheRole(t *testing.T) {
	for _, tc := range []struct {
		user   identity.User
		access apikey.AdminAccess
	}{
		{identity.User{ID: "person", Subject: "issuer:person"}, apikey.AdminAccessNone},
		{identity.User{ID: "person", Subject: "issuer:person", Role: identity.RoleAuditor, RoleSource: identity.RoleSourceConsole}, apikey.AdminAccessRead},
		{identity.User{ID: "person", Subject: "issuer:person", Role: identity.RoleAdmin, RoleSource: identity.RoleSourceMapping}, apikey.AdminAccessWrite},
	} {
		t.Run(string(tc.user.EffectiveRole()), func(t *testing.T) {
			source, _ := sourceFixture(t)
			source.users = userFunc(func(context.Context, string) (identity.UserRecord, error) {
				return identity.UserRecord{Revision: 3, User: tc.user}, nil
			})
			source.grants = grantFunc(func(context.Context, string, string) (string, error) { return "account", nil })
			loaded, err := source.Load(t.Context(), Identity{Subject: SessionSubjectPrefix + "issuer:person", Tenant: "account"})
			require.NoError(t, err)
			key := loaded.Key.APIKey
			require.Equal(t, tc.access, key.AdminAccess())
			require.ElementsMatch(t, RoleScopes(tc.user.EffectiveRole()), key.Scopes)
			require.Equal(t, "account", key.AccountID)
		})
	}
}

// liveSessionFixture opens a revision-fenced cache over SQL identity and an
// admin user with a grant to one account.
type liveSessionFixture struct {
	identities identity.Repositories
	cache      *Cache
	caller     Identity
	userID     string
}

func newLiveSessionFixture(t *testing.T, store storage.KVStore, profile *identity.DirectoryProfile) liveSessionFixture {
	t.Helper()
	config := sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "identity.db")}}
	if address := os.Getenv("TEST_AUTHORIZATION_POSTGRES_URL"); address != "" {
		config = sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: address}}
	}
	db, err := sqlstore.Open(config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Migrate(t.Context()))
	kv, sql := revision.NewKV(store, nil), revision.NewSQL(db, nil)
	ks, err := kv.Initialize(t.Context())
	require.NoError(t, err)
	ss, err := sql.Initialize(t.Context())
	require.NoError(t, err)
	kf, sf := NewFence("kv", ks.Epoch), NewFence("sql", ss.Epoch)
	authorities, err := NewAuthoritySet(kf, sf)
	require.NoError(t, err)
	identities, err := identity.Open(db, identity.WithAuthorizationFence(sf.BeginMutation))
	require.NoError(t, err)
	accounts, err := account.Open(store, account.WithAuthorizationFence(kf.BeginMutation))
	require.NoError(t, err)
	_, err = accounts.Create(t.Context(), account.Account{ID: "account", Name: "account", Active: true})
	require.NoError(t, err)
	keys, err := apikey.Open(store, apikey.WithAuthorizationFence(kf.BeginMutation))
	require.NoError(t, err)

	subject := "issuer:" + t.Name()
	now := time.Now().UTC()
	created, err := identities.Users.Create(t.Context(), identity.User{
		ID: "user-" + filepath.Base(t.Name()), Subject: subject, Directory: profile, CreatedAt: now, UpdatedAt: now,
	})
	require.NoError(t, err)
	_, _, err = identity.AssignRole(t.Context(), identities.Users, created.User.ID, identity.RoleAdmin)
	require.NoError(t, err)
	_, err = identities.AccountGrants.Add(t.Context(), identity.AccountGrant{AccountID: "account", UserID: created.User.ID})
	require.NoError(t, err)

	source, err := NewRepositorySource(RepositorySources{
		Users: identities.Users, Grants: identities.AccountGrants,
		Keys: keys, Accounts: accounts, Teams: identities.Teams,
		KV: kv, SQL: sql, KVAuthority: "kv", SQLAuthority: "sql",
	}, authorities, func() (time.Time, bool) { return time.Now(), true }, 5*time.Minute)
	require.NoError(t, err)
	cache, err := NewCache(source, authorities, cacheTestLimits(), source.clock, testElapsedClock(source.clock))
	require.NoError(t, err)
	t.Cleanup(cache.Close)
	return liveSessionFixture{
		identities: identities,
		cache:      cache,
		caller:     Identity{Subject: SessionSubjectPrefix + subject, Tenant: "account"},
		userID:     created.User.ID,
	}
}

// TestSessionRoleDemotionReachesTheLiveSession holds the revision fence for
// roles: an admin demoted from the console loses the admin scope on the
// next request of a session already open, with no new authentication.
func TestSessionRoleDemotionReachesTheLiveSession(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		fixture := newLiveSessionFixture(t, store, nil)
		admin, err := fixture.cache.Resolve(t.Context(), fixture.caller)
		require.NoError(t, err)
		require.Equal(t, apikey.AdminAccessWrite, admin.Key().APIKey.AdminAccess())

		_, change, err := identity.AssignRole(t.Context(), fixture.identities.Users, fixture.userID, identity.RoleMember)
		require.NoError(t, err)
		require.Equal(t, &identity.RoleChange{UserID: fixture.userID, From: identity.RoleAdmin, To: identity.RoleMember}, change)

		if err := admin.Permit().Check(time.Now(), true); !errors.Is(err, ErrWithdrawn) {
			t.Fatalf("the admin permit survived the demotion: %v", err)
		}
		member, err := fixture.cache.Resolve(t.Context(), fixture.caller)
		require.NoError(t, err)
		require.Equal(t, apikey.AdminAccessNone, member.Key().APIKey.AdminAccess())
	})
}

// TestSessionDeactivationReachesTheLiveSession holds deprovisioning: a
// directory deactivation withdraws a live session's permit, and the next
// resolve of that session is denied.
func TestSessionDeactivationReachesTheLiveSession(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		profile := identity.DirectoryProfile{UserName: "ada@example.com"}
		fixture := newLiveSessionFixture(t, store, &profile)
		admin, err := fixture.cache.Resolve(t.Context(), fixture.caller)
		require.NoError(t, err)

		directory, err := identity.NewDirectory(fixture.identities, identity.RoleMapping{})
		require.NoError(t, err)
		_, err = directory.ReplaceUser(t.Context(), fixture.userID, profile, false, 0)
		require.NoError(t, err)

		if err := admin.Permit().Check(time.Now(), true); !errors.Is(err, ErrWithdrawn) {
			t.Fatalf("the permit survived the deactivation: %v", err)
		}
		_, err = fixture.cache.Resolve(t.Context(), fixture.caller)
		require.ErrorIs(t, err, ErrDenied)
	})
}
