package identity

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// directoryBackends are the SQL dialects the directory keys run on. The
// PostgreSQL and MySQL runs skip as UNVERIFIED without their test DSNs.
var directoryBackends = []string{"sqlite", "postgres", "mysql"}

// directoryStore opens migrated identity repositories on one dialect. The
// SQLite store is a file, so concurrent writers share it as in production.
func directoryStore(t *testing.T, backend string) Repositories {
	t.Helper()
	repositories, err := Open(identityReplayDB(t, identityReplayConfig(t, backend)))
	require.NoError(t, err)
	return repositories
}

func directoryUser(id, userName, externalID string) User {
	return User{
		ID: id, Subject: placeholderSubject(id),
		Directory: &DirectoryProfile{UserName: userName, ExternalID: externalID},
	}
}

// TestUserNameKeyMatchesEqualFold proves that two user names share a key
// exactly when strings.EqualFold reports them equal, which is the SCIM
// comparison the controller used before the store owned it.
func TestUserNameKeyMatchesEqualFold(t *testing.T) {
	pairs := [][2]string{
		{"ada@example.com", "ADA@Example.COM"},
		{"kelvin", "Kelvin"},  // KELVIN SIGN folds to k.
		{"sam", "ſam"},        // LATIN SMALL LETTER LONG S folds to s.
		{"strasse", "straße"}, // EqualFold does not expand ß.
		{"ǆ", "ǅ"},
		{"ada", "ada "},
		{"Ωmega", "ωMEGA"},
	}
	for _, pair := range pairs {
		require.Equal(t, strings.EqualFold(pair[0], pair[1]), userNameKey(pair[0]) == userNameKey(pair[1]), "%q and %q", pair[0], pair[1])
	}
	require.Len(t, userNameKey("ada"), 64)
}

// TestDirectoryUserNameIsUniqueUnderConcurrentCreates is the race the read
// before the write could not close: concurrent creates of one user name
// with different case. The store keeps exactly one.
func TestDirectoryUserNameIsUniqueUnderConcurrentCreates(t *testing.T) {
	for _, backend := range directoryBackends {
		t.Run(backend, func(t *testing.T) {
			users := directoryStore(t, backend).Users
			const writers = 8
			errs := make([]error, writers)
			var start, done sync.WaitGroup
			start.Add(1)
			for i := range writers {
				done.Go(func() {
					start.Wait()
					name := "ada@example.com"
					if i%2 == 1 {
						name = "ADA@example.com"
					}
					_, errs[i] = users.Create(t.Context(), directoryUser(fmt.Sprintf("user-%d", i), name, ""))
				})
			}
			start.Done()
			done.Wait()
			created := 0
			for _, err := range errs {
				if err == nil {
					created++
					continue
				}
				require.ErrorIs(t, err, ErrDirectoryUserTaken)
			}
			require.Equal(t, 1, created)
			_, total, err := users.ListDirectory(t.Context(), DirectoryUserQuery{UserName: "Ada@Example.com", Limit: 10})
			require.NoError(t, err)
			require.Equal(t, 1, total)
		})
	}
}

// TestDirectoryUserNameUpdateKeepsUniqueness proves the update path: a
// rename to a held name is refused, a case change of the user's own name is
// not, and the freed name is open to another user.
func TestDirectoryUserNameUpdateKeepsUniqueness(t *testing.T) {
	for _, backend := range directoryBackends {
		t.Run(backend, func(t *testing.T) {
			users := directoryStore(t, backend).Users
			ctx := t.Context()
			ada, err := users.Create(ctx, directoryUser("ada", "ada@example.com", ""))
			require.NoError(t, err)
			bea, err := users.Create(ctx, directoryUser("bea", "bea@example.com", ""))
			require.NoError(t, err)

			renamed := bea.User
			renamed.Directory = &DirectoryProfile{UserName: "Ada@example.com"}
			_, err = users.Update(ctx, renamed, bea.Revision)
			require.ErrorIs(t, err, ErrDirectoryUserTaken)

			recased := ada.User
			recased.Directory = &DirectoryProfile{UserName: "ADA@example.com"}
			ada, err = users.Update(ctx, recased, ada.Revision)
			require.NoError(t, err)

			moved := ada.User
			moved.Directory = &DirectoryProfile{UserName: "ada.l@example.com"}
			_, err = users.Update(ctx, moved, ada.Revision)
			require.NoError(t, err)
			_, err = users.Update(ctx, renamed, bea.Revision)
			require.NoError(t, err, "a freed user name is open to another user")

			// A revision conflict stays a revision conflict.
			_, err = users.Update(ctx, renamed, bea.Revision)
			require.ErrorIs(t, err, ErrUserConflict)
			require.False(t, errors.Is(err, ErrDirectoryUserTaken))
		})
	}
}

// TestListDirectoryFiltersAndPagesInTheStore pins the indexed listing: only
// directory users, both filters, a deactivated user kept, a bounded page in
// id order, and a count with no page.
func TestListDirectoryFiltersAndPagesInTheStore(t *testing.T) {
	for _, backend := range directoryBackends {
		t.Run(backend, func(t *testing.T) {
			users := directoryStore(t, backend).Users
			ctx := t.Context()
			for i, name := range []string{"ada@example.com", "bea@example.com", "cy@example.com", "di@example.com"} {
				user := directoryUser(fmt.Sprintf("user-%d", i), name, fmt.Sprintf("ext-%d", i))
				user.Deactivated = i == 3
				_, err := users.Create(ctx, user)
				require.NoError(t, err)
			}
			_, err := users.Create(ctx, User{ID: "console", Subject: "google:console", Email: "ada@example.com"})
			require.NoError(t, err)

			page, total, err := users.ListDirectory(ctx, DirectoryUserQuery{Limit: 2, Offset: 1})
			require.NoError(t, err)
			require.Equal(t, 4, total, "a user outside the directory is not listed")
			require.Equal(t, []string{"user-1", "user-2"}, userIDs(page))

			page, total, err = users.ListDirectory(ctx, DirectoryUserQuery{Limit: 10, Offset: 3})
			require.NoError(t, err)
			require.Equal(t, 4, total)
			require.Equal(t, []string{"user-3"}, userIDs(page), "a deactivated user stays listed")
			require.True(t, page[0].User.Deactivated)

			page, total, err = users.ListDirectory(ctx, DirectoryUserQuery{Limit: 10, Offset: 9})
			require.NoError(t, err)
			require.Equal(t, 4, total)
			require.Empty(t, page)

			page, total, err = users.ListDirectory(ctx, DirectoryUserQuery{Limit: 0})
			require.NoError(t, err)
			require.Equal(t, 4, total, "count=0 returns only the total")
			require.Empty(t, page)

			page, total, err = users.ListDirectory(ctx, DirectoryUserQuery{UserName: "BEA@EXAMPLE.COM", Limit: 10})
			require.NoError(t, err)
			require.Equal(t, 1, total)
			require.Equal(t, []string{"user-1"}, userIDs(page))

			page, total, err = users.ListDirectory(ctx, DirectoryUserQuery{ExternalID: "ext-2", Limit: 10})
			require.NoError(t, err)
			require.Equal(t, 1, total)
			require.Equal(t, []string{"user-2"}, userIDs(page))

			_, total, err = users.ListDirectory(ctx, DirectoryUserQuery{ExternalID: "EXT-2", Limit: 10})
			require.NoError(t, err)
			require.Zero(t, total, "an external ID compares exactly")

			_, total, err = users.ListDirectory(ctx, DirectoryUserQuery{UserName: "bea@example.com", ExternalID: "ext-2", Limit: 10})
			require.NoError(t, err)
			require.Zero(t, total, "both filters must match")

			found, err := users.GetByDirectoryUserName(ctx, "Cy@Example.com")
			require.NoError(t, err)
			require.Equal(t, "user-2", found.User.ID)
			_, err = users.GetByDirectoryUserName(ctx, "console@example.com")
			require.ErrorIs(t, err, ErrUserNotFound)
		})
	}
}

// TestKeylessDirectoryRowWaitsForItsNextWrite pins the stated behavior for
// a directory user stored before the keys existed: it is not listed and its
// name is not held until the next write stores its keys.
func TestKeylessDirectoryRowWaitsForItsNextWrite(t *testing.T) {
	for _, backend := range directoryBackends {
		t.Run(backend, func(t *testing.T) {
			db := identityReplayDB(t, identityReplayConfig(t, backend))
			repositories, err := Open(db)
			require.NoError(t, err)
			users := repositories.Users
			ctx := t.Context()
			created, err := users.Create(ctx, directoryUser("ada", "ada@example.com", "ext-ada"))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `UPDATE users SET directory_user_key = NULL, directory_external_key = NULL WHERE id = 'ada'`)
			require.NoError(t, err)

			_, total, err := users.ListDirectory(ctx, DirectoryUserQuery{Limit: 10})
			require.NoError(t, err)
			require.Zero(t, total)
			_, err = users.GetByDirectoryUserName(ctx, "ada@example.com")
			require.ErrorIs(t, err, ErrUserNotFound)

			directory, err := NewDirectory(repositories, RoleMapping{})
			require.NoError(t, err)
			_, err = directory.ReplaceUser(ctx, "ada", DirectoryProfile{UserName: "ada@example.com", ExternalID: "ext-ada"}, true, created.Revision)
			require.NoError(t, err)
			page, total, err := users.ListDirectory(ctx, DirectoryUserQuery{ExternalID: "ext-ada", Limit: 10})
			require.NoError(t, err)
			require.Equal(t, 1, total)
			require.Equal(t, []string{"ada"}, userIDs(page))
		})
	}
}

// TestDirectoryCreateUserRaceAnswersTaken drives the directory itself: of
// concurrent provisioning calls with one user name, one creates and every
// other gets ErrDirectoryUserTaken, also when they race to adopt the same
// existing user.
func TestDirectoryCreateUserRaceAnswersTaken(t *testing.T) {
	for _, run := range []struct {
		backend string
		adopt   bool
	}{
		{"sqlite", false}, {"sqlite", true},
		{"postgres", false}, {"postgres", true},
		{"mysql", false}, {"mysql", true},
	} {
		backend, adopt := run.backend, run.adopt
		t.Run(fmt.Sprintf("%s/adopt=%t", backend, adopt), func(t *testing.T) {
			repositories := directoryStore(t, backend)
			ctx := t.Context()
			if adopt {
				_, err := repositories.Users.Create(ctx, User{ID: "existing", Subject: "google:ada", Email: "ada@example.com", EmailVerified: true})
				require.NoError(t, err)
			}
			directory, err := NewDirectory(repositories, RoleMapping{})
			require.NoError(t, err)
			const writers = 6
			errs := make([]error, writers)
			var start, done sync.WaitGroup
			start.Add(1)
			for i := range writers {
				done.Go(func() {
					start.Wait()
					_, errs[i] = directory.CreateUser(ctx, DirectoryProfile{UserName: "ada@example.com", Email: "ada@example.com"}, true)
				})
			}
			start.Done()
			done.Wait()
			created := 0
			for _, err := range errs {
				if err == nil {
					created++
					continue
				}
				require.ErrorIs(t, err, ErrDirectoryUserTaken)
			}
			require.Equal(t, 1, created)
			page, total, err := directory.Users(ctx, DirectoryUserQuery{Limit: 10})
			require.NoError(t, err)
			require.Equal(t, 1, total)
			if adopt {
				require.Equal(t, "existing", page[0].User.ID, "the existing user is adopted, not copied")
			}
		})
	}
}

func userIDs(records []UserRecord) []string {
	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.User.ID)
	}
	return ids
}
