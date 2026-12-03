package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentstation/starport/internal/authorization/revision"
	"github.com/agentstation/starport/internal/policyrecord"
	"github.com/agentstation/starport/internal/sqlstore"
)

// StorageSchemaVersion identifies the only supported identity record schema.
const StorageSchemaVersion = 1

const defaultListLimit = 1000

// ErrRepositoryRequired reports a missing relational store.
var ErrRepositoryRequired = errors.New("identity storage is required")

// UserRecord is one versioned user repository value.
type UserRecord struct {
	Revision uint64
	User     User
}

// TeamRecord is one versioned team repository value.
type TeamRecord struct {
	Revision uint64
	Team     Team
}

// UserRepository is the durable user contract. Users are relational — a
// subject lookup, memberships, and later grants all join on them — so the
// repository rides sqlstore.
type UserRepository interface {
	Create(context.Context, User) (UserRecord, error)
	GetByID(context.Context, string) (UserRecord, error)
	// GetBySubject resolves the external identity subject an acquisition
	// path hands back to the one user it names.
	GetBySubject(context.Context, string) (UserRecord, error)
	List(context.Context, int, int) ([]UserRecord, error)
	// GetByDirectoryUserName returns the directory user that holds a user
	// name, compared without case.
	GetByDirectoryUserName(context.Context, string) (UserRecord, error)
	// ListDirectory returns one page of directory users in id order and the
	// number of directory users the query matches.
	ListDirectory(context.Context, DirectoryUserQuery) ([]UserRecord, int, error)
	// Create and Update refuse a directory user name that another user
	// holds with ErrDirectoryUserTaken. The store enforces it, so two
	// concurrent writes cannot both keep the same name.
	Update(context.Context, User, uint64) (UserRecord, error)
	Delete(context.Context, string, uint64) error
}

// DirectoryUserQuery selects directory users. An empty UserName or
// ExternalID matches every directory user. UserName compares without case,
// and ExternalID compares exactly.
type DirectoryUserQuery struct {
	UserName   string
	ExternalID string
	// Limit bounds the page. A value above the list bound is the bound, and
	// zero or less returns only the count.
	Limit  int
	Offset int
}

// TeamRepository is the durable team contract.
type TeamRepository interface {
	Create(context.Context, Team) (TeamRecord, error)
	GetByID(context.Context, string) (TeamRecord, error)
	List(context.Context, int, int) ([]TeamRecord, error)
	Update(context.Context, Team, uint64) (TeamRecord, error)
	Delete(context.Context, string, uint64) error
}

// MembershipRepository is the durable membership contract. A membership is
// a link row: it is added and removed, never edited, so it carries no
// revision.
type MembershipRepository interface {
	Add(context.Context, Membership) (Membership, error)
	Remove(ctx context.Context, userID, teamID string) error
	ListByUser(context.Context, string) ([]Membership, error)
	ListByTeam(context.Context, string) ([]Membership, error)
}

// AccountGrantRepository is the durable account-grant contract. A grant is
// a link row like a membership: added and removed, never edited.
type AccountGrantRepository interface {
	Add(context.Context, AccountGrant) (AccountGrant, error)
	// Remove deletes the exact grant its argument states; only the grantee
	// fields and the account matter, not the timestamp.
	Remove(context.Context, AccountGrant) error
	ListByAccount(context.Context, string) ([]AccountGrant, error)
	ListByUser(context.Context, string) ([]AccountGrant, error)
	ListByTeam(context.Context, string) ([]AccountGrant, error)
	// ReachableAccounts reports every account a user's grants reach: the
	// ones granted to the user directly and the ones granted to any team
	// the user belongs to, deduplicated and ordered.
	ReachableAccounts(ctx context.Context, userID string) ([]string, error)
	// ResolveAccount verifies an explicit grant or selects the only reachable account.
	ResolveAccount(ctx context.Context, userID, selected string) (string, error)
}

// Repositories bundles the identity repositories one store opens.
type Repositories struct {
	Users         UserRepository
	Teams         TeamRepository
	Memberships   MembershipRepository
	AccountGrants AccountGrantRepository
}

// Open returns sqlstore-backed identity repositories. The caller has
// already migrated the store; this constructor only refuses a nil one.
func Open(db *sqlstore.DB, options ...Option) (Repositories, error) {
	if db == nil {
		return Repositories{}, ErrRepositoryRequired
	}
	settings := repositoryOptions{}
	for _, option := range options {
		option(&settings)
	}
	authority := revision.NewSQL(db, settings.begin)
	now := time.Now
	return Repositories{
		Users:         &userRepository{db: db, now: now, authority: authority},
		Teams:         &teamRepository{db: db, now: now, authority: authority},
		Memberships:   &membershipRepository{db: db, now: now, authority: authority},
		AccountGrants: &accountGrantRepository{db: db, now: now, authority: authority},
	}, nil
}

// userRecord is the stored JSON document. The id, subject, and revision
// also live in their own columns so SQL can address and guard them; the
// record column stays the one source of the user's content.
type userRecord struct {
	SchemaVersion int    `json:"schema_version"`
	Revision      uint64 `json:"revision"`
	User          User   `json:"user"`
}

type userRepository struct {
	authority *revision.SQL
	db        *sqlstore.DB
	now       func() time.Time
}

func (r *userRepository) Create(ctx context.Context, value User) (UserRecord, error) {
	stored := userRecord{SchemaVersion: StorageSchemaVersion, Revision: 1, User: value}
	created := r.now().UTC()
	stored.User.CreatedAt = created
	stored.User.UpdatedAt = created
	if err := stored.User.Validate(); err != nil {
		return UserRecord{}, err
	}
	data, err := policyrecord.Marshal(stored)
	if err != nil {
		return UserRecord{}, fmt.Errorf("encode user record: %w", err)
	}
	userKey, externalKey := directoryColumns(stored.User)
	// #nosec G701 -- The SQL is a compile-time constant; the OAuth-derived
	// values only ever ride placeholders.
	err = r.authority.Apply(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, r.db.Bind(`INSERT INTO users (id, subject, revision, record, directory_user_key, directory_external_key) VALUES (?, ?, ?, ?, ?, ?)`), stored.User.ID, stored.User.Subject, stored.Revision, string(data), userKey, externalKey)
		return err
	})
	if err != nil {
		// The insert has three unique constraints: the id, the subject, and
		// the directory user name key. The dialects name a violation
		// differently, so the store is read again to name the one that held.
		if taken, takenErr := r.userNameTaken(ctx, stored.User.ID, userKey); takenErr == nil && taken {
			return UserRecord{}, ErrDirectoryUserTaken
		}
		if taken, takenErr := r.taken(ctx, stored.User.ID, stored.User.Subject); takenErr == nil && taken {
			return UserRecord{}, ErrUserConflict
		}
		return UserRecord{}, fmt.Errorf("create user: %w", err)
	}
	return UserRecord{Revision: stored.Revision, User: stored.User}, nil
}

func (r *userRepository) GetByID(ctx context.Context, id string) (UserRecord, error) {
	if id == "" {
		return UserRecord{}, ErrMissingID
	}
	return r.getWhere(ctx, `SELECT record FROM users WHERE id = ?`, id)
}

func (r *userRepository) GetBySubject(ctx context.Context, subject string) (UserRecord, error) {
	if subject == "" {
		return UserRecord{}, ErrMissingSubject
	}
	return r.getWhere(ctx, `SELECT record FROM users WHERE subject = ?`, subject)
}

// getWhere takes the whole query rather than a clause fragment so every SQL
// string in this file is a compile-time constant; the argument only ever
// rides a placeholder.
func (r *userRepository) getWhere(ctx context.Context, query, argument string) (UserRecord, error) {
	var data sql.NullString
	// #nosec G701 -- Both callers pass a compile-time constant query; the
	// argument only ever rides the placeholder.
	err := r.db.QueryRowContext(ctx, r.db.Bind(boundedIdentityQuery(r.db.Dialect(), query)), policyrecord.MaxBytes, argument).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return UserRecord{}, ErrUserNotFound
	}
	if err != nil {
		return UserRecord{}, fmt.Errorf("get user: %w", err)
	}
	if !data.Valid {
		return UserRecord{}, policyrecord.ErrTooLarge
	}
	stored, err := decodeUser(data.String)
	if err != nil {
		return UserRecord{}, err
	}
	return UserRecord{Revision: stored.Revision, User: stored.User}, nil
}

func (r *userRepository) List(ctx context.Context, limit, offset int) ([]UserRecord, error) {
	return listRecords(ctx, r.db,
		`SELECT record FROM users ORDER BY id LIMIT ? OFFSET ?`, "users",
		limit, offset, func(data string) (UserRecord, error) {
			stored, err := decodeUser(data)
			if err != nil {
				return UserRecord{}, err
			}
			return UserRecord{Revision: stored.Revision, User: stored.User}, nil
		})
}

// GetByDirectoryUserName reads the one row whose user name key matches.
func (r *userRepository) GetByDirectoryUserName(ctx context.Context, name string) (UserRecord, error) {
	if name == "" {
		return UserRecord{}, ErrUserNotFound
	}
	return r.getWhere(ctx, `SELECT record FROM users WHERE directory_user_key = ?`, userNameKey(name))
}

// Each directory listing filter is one of these constant clauses, so the
// assembled SQL never holds a request value.
const (
	directoryUsers            = ` FROM users WHERE directory_user_key IS NOT NULL`
	directoryUserNameClause   = ` AND directory_user_key = ?`
	directoryExternalIDClause = ` AND directory_external_key = ?`
)

// ListDirectory counts the matching directory users and reads one page of
// them through the key indexes.
func (r *userRepository) ListDirectory(ctx context.Context, query DirectoryUserQuery) ([]UserRecord, int, error) {
	where := directoryUsers
	var arguments []any
	if query.UserName != "" {
		where += directoryUserNameClause
		arguments = append(arguments, userNameKey(query.UserName))
	}
	if query.ExternalID != "" {
		where += directoryExternalIDClause
		arguments = append(arguments, directoryKey(query.ExternalID))
	}
	var total int
	// #nosec G701 -- The SQL joins compile-time constant clauses; the
	// request-derived keys only ever ride placeholders.
	if err := r.db.QueryRowContext(ctx, r.db.Bind(`SELECT COUNT(*)`+where), arguments...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count directory users: %w", err)
	}
	limit, offset := min(query.Limit, defaultListLimit), max(query.Offset, 0)
	if limit <= 0 || offset >= total {
		return []UserRecord{}, total, nil
	}
	// #nosec G701 -- The SQL joins compile-time constant clauses; the
	// request-derived keys and the window only ever ride placeholders.
	rows, err := r.db.QueryContext(ctx,
		r.db.Bind(boundedIdentityQuery(r.db.Dialect(), `SELECT record`+where+` ORDER BY id LIMIT ? OFFSET ?`)),
		slices.Concat([]any{policyrecord.MaxBytes}, arguments, []any{limit, offset})...)
	if err != nil {
		return nil, 0, fmt.Errorf("list directory users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	// codeql[go/uncontrolled-allocation-size] Capacity is at most limit, which min caps at defaultListLimit (1000) above.
	records := make([]UserRecord, 0, min(limit, total-offset))
	for rows.Next() {
		var data sql.NullString
		if err := rows.Scan(&data); err != nil {
			return nil, 0, fmt.Errorf("read listed directory user: %w", err)
		}
		if !data.Valid {
			return nil, 0, policyrecord.ErrTooLarge
		}
		stored, err := decodeUser(data.String)
		if err != nil {
			return nil, 0, err
		}
		records = append(records, UserRecord{Revision: stored.Revision, User: stored.User})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list directory users: %w", err)
	}
	return records, total, nil
}

func (r *userRepository) Update(ctx context.Context, value User, expectedRevision uint64) (UserRecord, error) {
	current, err := r.GetByID(ctx, value.ID)
	if err != nil {
		return UserRecord{}, err
	}
	if current.Revision != expectedRevision {
		return UserRecord{}, ErrUserConflict
	}
	updated := userRecord{
		SchemaVersion: StorageSchemaVersion,
		Revision:      current.Revision + 1,
		User:          value,
	}
	// The subject and creation time belong to the record, not the caller's
	// payload: a user's external identity never changes once set. The one
	// exception links a provisioned user's placeholder to a real subject.
	if !current.User.Unlinked() || value.Subject == "" || value.Unlinked() {
		updated.User.Subject = current.User.Subject
	}
	updated.User.CreatedAt = current.User.CreatedAt
	updated.User.UpdatedAt = r.now().UTC()
	if err := updated.User.Validate(); err != nil {
		return UserRecord{}, err
	}
	data, err := policyrecord.Marshal(updated)
	if err != nil {
		return UserRecord{}, fmt.Errorf("encode user update: %w", err)
	}
	userKey, externalKey := directoryColumns(updated.User)
	// The revision guard in the WHERE clause is the compare-and-swap.
	// #nosec G701 -- The SQL is a compile-time constant; the OAuth-derived
	// values only ever ride placeholders.
	err = r.authority.Apply(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, r.db.Bind(`UPDATE users SET subject = ?, revision = ?, record = ?, directory_user_key = ?, directory_external_key = ? WHERE id = ? AND revision = ?`), updated.User.Subject, updated.Revision, string(data), userKey, externalKey, updated.User.ID, expectedRevision)
		if err != nil {
			return err
		}
		return oneRowMoved(result, ErrUserConflict)
	})
	if err != nil && !errors.Is(err, ErrUserConflict) {
		// Another user holds this directory user name: the unique index
		// refused the write.
		if taken, takenErr := r.userNameTaken(ctx, updated.User.ID, userKey); takenErr == nil && taken {
			return UserRecord{}, ErrDirectoryUserTaken
		}
	}
	if err != nil && updated.User.Subject != current.User.Subject {
		// A link to a subject another user holds violates the unique index.
		if _, takenErr := r.GetBySubject(ctx, updated.User.Subject); takenErr == nil {
			return UserRecord{}, ErrUserConflict
		}
	}
	if err != nil {
		return UserRecord{}, fmt.Errorf("update user: %w", err)
	}
	return UserRecord{Revision: updated.Revision, User: updated.User}, nil
}

func (r *userRepository) Delete(ctx context.Context, id string, expectedRevision uint64) error {
	current, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if expectedRevision != 0 && current.Revision != expectedRevision {
		return ErrUserConflict
	}
	return deletePrincipal(ctx, r.db, r.authority, userPrincipal, id, current.Revision)
}

func (r *userRepository) taken(ctx context.Context, id, subject string) (bool, error) {
	var count int
	// #nosec G701 -- The SQL is a compile-time constant; the OAuth-derived
	// values only ever ride placeholders.
	err := r.db.QueryRowContext(ctx,
		r.db.Bind(`SELECT COUNT(*) FROM users WHERE id = ? OR subject = ?`), id, subject,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// userNameTaken reports whether a user other than id holds the directory
// user name key. A nil key is no directory user name, so nothing holds it.
func (r *userRepository) userNameTaken(ctx context.Context, id string, key any) (bool, error) {
	if key == nil {
		return false, nil
	}
	var count int
	// #nosec G701 -- The SQL is a compile-time constant; the key and the id
	// only ever ride placeholders.
	err := r.db.QueryRowContext(ctx,
		r.db.Bind(`SELECT COUNT(*) FROM users WHERE directory_user_key = ? AND id <> ?`), key, id,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func decodeUser(data string) (userRecord, error) {
	var stored userRecord
	if err := json.Unmarshal([]byte(data), &stored); err != nil {
		return userRecord{}, fmt.Errorf("%w: %s", ErrCorruptUser, err)
	}
	if stored.SchemaVersion != StorageSchemaVersion {
		return userRecord{}, fmt.Errorf("%w: unsupported schema version %d", ErrCorruptUser, stored.SchemaVersion)
	}
	if stored.Revision == 0 {
		return userRecord{}, fmt.Errorf("%w: user revision is zero", ErrCorruptUser)
	}
	if err := stored.User.Validate(); err != nil {
		return userRecord{}, fmt.Errorf("%w: %s", ErrCorruptUser, err)
	}
	return stored, nil
}

// teamRecord is the stored JSON document, shaped like userRecord.
type teamRecord struct {
	SchemaVersion int    `json:"schema_version"`
	Revision      uint64 `json:"revision"`
	Team          Team   `json:"team"`
}

type teamRepository struct {
	authority *revision.SQL
	db        *sqlstore.DB
	now       func() time.Time
}

func (r *teamRepository) Create(ctx context.Context, value Team) (TeamRecord, error) {
	stored := teamRecord{SchemaVersion: StorageSchemaVersion, Revision: 1, Team: value}
	stored.Team.Budget = value.Budget.WithBudgetHistory(nil)
	created := r.now().UTC()
	stored.Team.CreatedAt = created
	stored.Team.UpdatedAt = created
	if err := stored.Team.Validate(); err != nil {
		return TeamRecord{}, err
	}
	data, err := policyrecord.Marshal(stored)
	if err != nil {
		return TeamRecord{}, fmt.Errorf("encode team record: %w", err)
	}
	err = r.authority.Apply(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, r.db.Bind(`INSERT INTO teams (id, revision, record) VALUES (?, ?, ?)`), stored.Team.ID, stored.Revision, string(data))
		if err != nil {
			return err
		}
		return r.retainBudgetOrigin(ctx, tx, stored.Team)
	})
	if err != nil {
		if exists, existsErr := r.exists(ctx, stored.Team.ID); existsErr == nil && exists {
			return TeamRecord{}, ErrTeamConflict
		}
		return TeamRecord{}, fmt.Errorf("create team: %w", err)
	}
	return TeamRecord{Revision: stored.Revision, Team: stored.Team}, nil
}

func (r *teamRepository) GetByID(ctx context.Context, id string) (TeamRecord, error) {
	if id == "" {
		return TeamRecord{}, ErrMissingID
	}
	var data sql.NullString
	// #nosec G701 -- The SQL is a compile-time constant; the request-derived
	// ID only ever rides a placeholder.
	err := r.db.QueryRowContext(ctx,
		r.db.Bind(boundedIdentityQuery(r.db.Dialect(), `SELECT record FROM teams WHERE id = ?`)), policyrecord.MaxBytes, id,
	).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return TeamRecord{}, ErrTeamNotFound
	}
	if err != nil {
		return TeamRecord{}, fmt.Errorf("get team: %w", err)
	}
	if !data.Valid {
		return TeamRecord{}, policyrecord.ErrTooLarge
	}
	stored, err := decodeTeam(data.String)
	if err != nil {
		return TeamRecord{}, err
	}
	return TeamRecord{Revision: stored.Revision, Team: stored.Team}, nil
}

func (r *teamRepository) List(ctx context.Context, limit, offset int) ([]TeamRecord, error) {
	return listRecords(ctx, r.db,
		`SELECT record FROM teams ORDER BY id LIMIT ? OFFSET ?`, "teams",
		limit, offset, func(data string) (TeamRecord, error) {
			stored, err := decodeTeam(data)
			if err != nil {
				return TeamRecord{}, err
			}
			return TeamRecord{Revision: stored.Revision, Team: stored.Team}, nil
		})
}

func (r *teamRepository) Update(ctx context.Context, value Team, expectedRevision uint64) (TeamRecord, error) {
	current, err := r.GetByID(ctx, value.ID)
	if err != nil {
		return TeamRecord{}, err
	}
	if current.Revision != expectedRevision {
		return TeamRecord{}, ErrTeamConflict
	}
	updated := teamRecord{
		SchemaVersion: StorageSchemaVersion,
		Revision:      current.Revision + 1,
		Team:          value,
	}
	updated.Team.Budget = value.Budget.WithBudgetHistory(current.Team.Budget)
	updated.Team.CreatedAt = current.Team.CreatedAt
	updated.Team.UpdatedAt = r.now().UTC()
	if err := updated.Team.Validate(); err != nil {
		return TeamRecord{}, err
	}
	data, err := policyrecord.Marshal(updated)
	if err != nil {
		return TeamRecord{}, fmt.Errorf("encode team update: %w", err)
	}
	err = r.authority.Apply(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, r.db.Bind(`UPDATE teams SET revision = ?, record = ? WHERE id = ? AND revision = ?`), updated.Revision, string(data), updated.Team.ID, expectedRevision)
		if err != nil {
			return err
		}
		return oneRowMoved(result, ErrTeamConflict)
	})
	if err != nil {
		return TeamRecord{}, fmt.Errorf("update team: %w", err)
	}
	return TeamRecord{Revision: updated.Revision, Team: updated.Team}, nil
}

func (r *teamRepository) Delete(ctx context.Context, id string, expectedRevision uint64) error {
	current, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if expectedRevision != 0 && current.Revision != expectedRevision {
		return ErrTeamConflict
	}
	return deletePrincipal(ctx, r.db, r.authority, teamPrincipal, id, current.Revision)
}

func (r *teamRepository) exists(ctx context.Context, id string) (bool, error) {
	var count int
	err := r.db.QueryRowContext(ctx,
		r.db.Bind(`SELECT COUNT(*) FROM teams WHERE id = ?`), id,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func decodeTeam(data string) (teamRecord, error) {
	var stored teamRecord
	if err := json.Unmarshal([]byte(data), &stored); err != nil {
		return teamRecord{}, fmt.Errorf("%w: %s", ErrCorruptTeam, err)
	}
	if stored.SchemaVersion != StorageSchemaVersion {
		return teamRecord{}, fmt.Errorf("%w: unsupported schema version %d", ErrCorruptTeam, stored.SchemaVersion)
	}
	if stored.Revision == 0 {
		return teamRecord{}, fmt.Errorf("%w: team revision is zero", ErrCorruptTeam)
	}
	if err := stored.Team.Validate(); err != nil {
		return teamRecord{}, fmt.Errorf("%w: %s", ErrCorruptTeam, err)
	}
	return stored, nil
}

type membershipRepository struct {
	authority *revision.SQL
	db        *sqlstore.DB
	now       func() time.Time
}

func (r *membershipRepository) Add(ctx context.Context, value Membership) (Membership, error) {
	if err := value.Validate(); err != nil {
		return Membership{}, err
	}
	value.CreatedAt = r.now().UTC()
	err := r.authority.Apply(ctx, func(tx *sql.Tx) error {
		if err := requireIdentityEndpoint(ctx, tx, r.db.Bind(`SELECT id FROM users WHERE id = ?`), value.UserID, ErrUserNotFound); err != nil {
			return err
		}
		if err := requireIdentityEndpoint(ctx, tx, r.db.Bind(`SELECT id FROM teams WHERE id = ?`), value.TeamID, ErrTeamNotFound); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, r.db.Bind(`INSERT INTO team_memberships (user_id, team_id, created_at) VALUES (?, ?, ?)`), value.UserID, value.TeamID, value.CreatedAt.Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		if exists, existsErr := r.exists(ctx, value.UserID, value.TeamID); existsErr == nil && exists {
			return Membership{}, ErrMembershipConflict
		}
		return Membership{}, fmt.Errorf("add membership: %w", err)
	}
	return value, nil
}

func (r *membershipRepository) Remove(ctx context.Context, userID, teamID string) error {
	if !validID(userID) || !validID(teamID) {
		return ErrMissingID
	}
	return r.authority.Apply(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, r.db.Bind(`DELETE FROM team_memberships WHERE user_id = ? AND team_id = ?`), userID, teamID)
		if err != nil {
			return err
		}
		return oneRowMoved(result, ErrMembershipNotFound)
	})
}

func (r *membershipRepository) ListByUser(ctx context.Context, userID string) ([]Membership, error) {
	if userID == "" {
		return nil, ErrMissingID
	}
	return r.list(ctx, `user_id = ? ORDER BY team_id`, userID)
}

func (r *membershipRepository) ListByTeam(ctx context.Context, teamID string) ([]Membership, error) {
	if teamID == "" {
		return nil, ErrMissingID
	}
	return r.list(ctx, `team_id = ? ORDER BY user_id`, teamID)
}

func (r *membershipRepository) list(ctx context.Context, clause, argument string) ([]Membership, error) {
	// #nosec G701 -- Each caller passes a compile-time constant clause; the
	// argument only ever rides the placeholder.
	rows, err := r.db.QueryContext(ctx,
		r.db.Bind(`SELECT user_id, team_id, created_at FROM team_memberships WHERE `+clause),
		argument)
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	defer func() { _ = rows.Close() }()
	memberships := make([]Membership, 0)
	for rows.Next() {
		var userID, teamID, created string
		if err := rows.Scan(&userID, &teamID, &created); err != nil {
			return nil, fmt.Errorf("read listed membership: %w", err)
		}
		createdAt, err := time.Parse(time.RFC3339Nano, created)
		if err != nil {
			return nil, fmt.Errorf("read listed membership: %w", err)
		}
		memberships = append(memberships, Membership{UserID: userID, TeamID: teamID, CreatedAt: createdAt})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	return memberships, nil
}

func (r *membershipRepository) exists(ctx context.Context, userID, teamID string) (bool, error) {
	var count int
	err := r.db.QueryRowContext(ctx,
		r.db.Bind(`SELECT COUNT(*) FROM team_memberships WHERE user_id = ? AND team_id = ?`),
		userID, teamID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

type accountGrantRepository struct {
	authority *revision.SQL
	db        *sqlstore.DB
	now       func() time.Time
}

func (r *accountGrantRepository) Add(ctx context.Context, value AccountGrant) (AccountGrant, error) {
	if err := value.Validate(); err != nil {
		return AccountGrant{}, err
	}
	value.CreatedAt = r.now().UTC()
	err := r.authority.Apply(ctx, func(tx *sql.Tx) error {
		if value.UserID != "" {
			if err := requireIdentityEndpoint(ctx, tx, r.db.Bind(`SELECT id FROM users WHERE id = ?`), value.UserID, ErrUserNotFound); err != nil {
				return err
			}
		}
		if value.TeamID != "" {
			if err := requireIdentityEndpoint(ctx, tx, r.db.Bind(`SELECT id FROM teams WHERE id = ?`), value.TeamID, ErrTeamNotFound); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, r.db.Bind(`INSERT INTO account_grants (account_id, user_id, team_id, created_at) VALUES (?, ?, ?, ?)`), value.AccountID, value.UserID, value.TeamID, value.CreatedAt.Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		if exists, existsErr := r.exists(ctx, value); existsErr == nil && exists {
			return AccountGrant{}, ErrAccountGrantConflict
		}
		return AccountGrant{}, fmt.Errorf("add account grant: %w", err)
	}
	return value, nil
}

func (r *accountGrantRepository) Remove(ctx context.Context, value AccountGrant) error {
	if err := value.Validate(); err != nil {
		return err
	}
	return r.authority.Apply(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, r.db.Bind(`DELETE FROM account_grants WHERE account_id = ? AND user_id = ? AND team_id = ?`), value.AccountID, value.UserID, value.TeamID)
		if err != nil {
			return err
		}
		return oneRowMoved(result, ErrAccountGrantNotFound)
	})
}

func (r *accountGrantRepository) ListByAccount(ctx context.Context, accountID string) ([]AccountGrant, error) {
	if accountID == "" {
		return nil, ErrMissingID
	}
	return r.list(ctx, `account_id = ? ORDER BY user_id, team_id`, accountID)
}

func (r *accountGrantRepository) ListByUser(ctx context.Context, userID string) ([]AccountGrant, error) {
	if userID == "" {
		return nil, ErrMissingID
	}
	return r.list(ctx, `user_id = ? ORDER BY account_id`, userID)
}

func (r *accountGrantRepository) ListByTeam(ctx context.Context, teamID string) ([]AccountGrant, error) {
	if teamID == "" {
		return nil, ErrMissingID
	}
	return r.list(ctx, `team_id = ? ORDER BY account_id`, teamID)
}

func (r *accountGrantRepository) ReachableAccounts(ctx context.Context, userID string) ([]string, error) {
	if userID == "" {
		return nil, ErrMissingID
	}
	// UNION deduplicates, so an account granted to the user and to one of
	// their teams appears once. A grant row's empty grantee side can never
	// match a real id or a membership, so each branch reads only its kind.
	rows, err := r.db.QueryContext(ctx, r.db.Bind(
		`SELECT account_id FROM account_grants WHERE user_id = ?
		 UNION
		 SELECT g.account_id FROM account_grants g
		 JOIN team_memberships m ON m.team_id = g.team_id
		 WHERE m.user_id = ?
		 ORDER BY account_id`),
		userID, userID)
	if err != nil {
		return nil, fmt.Errorf("resolve reachable accounts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	accounts := make([]string, 0)
	for rows.Next() {
		var accountID string
		if err := rows.Scan(&accountID); err != nil {
			return nil, fmt.Errorf("read reachable account: %w", err)
		}
		accounts = append(accounts, accountID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve reachable accounts: %w", err)
	}
	return accounts, nil
}

func (r *accountGrantRepository) list(ctx context.Context, clause, argument string) ([]AccountGrant, error) {
	rows, err := r.db.QueryContext(ctx,
		r.db.Bind(`SELECT account_id, user_id, team_id, created_at FROM account_grants WHERE `+clause),
		argument)
	if err != nil {
		return nil, fmt.Errorf("list account grants: %w", err)
	}
	defer func() { _ = rows.Close() }()
	grants := make([]AccountGrant, 0)
	for rows.Next() {
		var accountID, userID, teamID, created string
		if err := rows.Scan(&accountID, &userID, &teamID, &created); err != nil {
			return nil, fmt.Errorf("read listed account grant: %w", err)
		}
		createdAt, err := time.Parse(time.RFC3339Nano, created)
		if err != nil {
			return nil, fmt.Errorf("read listed account grant: %w", err)
		}
		grants = append(grants, AccountGrant{
			AccountID: accountID, UserID: userID, TeamID: teamID, CreatedAt: createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list account grants: %w", err)
	}
	return grants, nil
}

func (r *accountGrantRepository) exists(ctx context.Context, value AccountGrant) (bool, error) {
	var count int
	err := r.db.QueryRowContext(ctx,
		r.db.Bind(`SELECT COUNT(*) FROM account_grants WHERE account_id = ? AND user_id = ? AND team_id = ?`),
		value.AccountID, value.UserID, value.TeamID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// listRecords pages one record column and decodes each row, so the user
// and team listings share the loop instead of restating it.
func listRecords[T any](
	ctx context.Context,
	db *sqlstore.DB,
	query, noun string,
	limit, offset int,
	decode func(string) (T, error),
) ([]T, error) {
	limit, offset = listWindow(limit, offset)
	// #nosec G701 -- Each caller passes a compile-time constant query; only the
	// window rides the placeholders.
	rows, err := db.QueryContext(ctx, db.Bind(query), limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", noun, err)
	}
	defer func() { _ = rows.Close() }()
	records := make([]T, 0)
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("read listed %s record: %w", noun, err)
		}
		record, err := decode(data)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s: %w", noun, err)
	}
	return records, nil
}

func listWindow(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultListLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func oneRowMoved(result sql.Result, conflict error) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return conflict
	}
	return nil
}

type repositoryOptions struct{ begin func() func() }

// Option configures local authorization mutation fencing.
type Option func(*repositoryOptions)

// WithAuthorizationFence revokes cached grants before each relational mutation.
func WithAuthorizationFence(begin func() func()) Option {
	return func(options *repositoryOptions) { options.begin = begin }
}

func requireIdentityEndpoint(ctx context.Context, tx *sql.Tx, query, id string, missing error) error {
	var found string
	err := tx.QueryRowContext(ctx, query, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return missing
	}
	return err
}
