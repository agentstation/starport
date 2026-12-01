package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentstation/starport/internal/sqlstore"
)

const (
	// DefaultRetention bounds how far back the trail reaches: 400 days, past
	// an annual compliance review with margin for the review to run late.
	DefaultRetention = 400 * 24 * time.Hour
	// MaxListLimit caps one page. It matches the usage listing's cap, so
	// every admin listing honors the same ceiling.
	MaxListLimit = 1000
	// defaultListLimit is the page size a query without a limit gets.
	defaultListLimit = 100
)

// ErrStoreRequired reports a missing relational store.
var ErrStoreRequired = errors.New("audit storage is required")

// ErrInvalidQuery reports a query the repository refuses to run: a bad
// cursor or a limit outside its bounds.
var ErrInvalidQuery = errors.New("invalid audit query")

// Query filters one page of the trail. Zero values place no filter.
type Query struct {
	// Action keeps only records with this exact action.
	Action string
	// Actor keeps only records with this exact actor.
	Actor string
	// Since and Until bound the time window, inclusive of Since and
	// exclusive of Until.
	Since time.Time
	Until time.Time
	// Limit caps the page, defaulting to defaultListLimit and refusing
	// values above MaxListLimit.
	Limit int
	// Cursor resumes a walk from a previous page's NextCursor.
	Cursor string
}

// Page is one bounded read of the trail, newest first.
type Page struct {
	Records []Record
	// NextCursor resumes the walk, or is empty on the last page.
	NextCursor string
}

// Repository is the sqlstore-backed trail. It appends each record to the
// hash chain under a lock on the chain head, and prunes past the retention
// window at most once per pruneInterval.
type Repository struct {
	db        *sqlstore.DB
	retention time.Duration
	now       func() time.Time

	mu        sync.Mutex
	lastPrune time.Time
	publish   func(Record)
}

// pruneInterval bounds how often one process prunes the trail.
const pruneInterval = time.Hour

// Open returns a repository over an already-migrated store. A retention at
// or below zero selects the default window. Open writes nothing.
func Open(db *sqlstore.DB, retention time.Duration) (*Repository, error) {
	if db == nil {
		return nil, ErrStoreRequired
	}
	if retention <= 0 {
		retention = DefaultRetention
	}
	return &Repository{db: db, retention: retention, now: time.Now}, nil
}

// OnRecorded sets the function that receives each committed record. Call it
// before the repository serves writes. The function must not block.
func (r *Repository) OnRecorded(publish func(Record)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.publish = publish
}

// Publish hands a committed record to the OnRecorded function. A caller of
// AppendTx calls it after its transaction commits.
func (r *Repository) Publish(record Record) {
	r.mu.Lock()
	publish := r.publish
	r.mu.Unlock()
	if publish != nil {
		publish(record)
	}
}

// Record appends one audit record in its own transaction, publishes it, and
// prunes the trail when the prune interval has passed. A zero time takes the
// clock's now.
func (r *Repository) Record(ctx context.Context, record Record) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	chained, err := r.append(ctx, tx, record)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	r.Publish(chained)
	if !r.pruneDue() {
		return nil
	}
	if _, err := r.Prune(ctx); err != nil {
		return err
	}
	return nil
}

// RecordTx appends one audit record inside the caller transaction. The record
// commits or rolls back with the mutation it describes. It does not publish
// or prune; AppendTx returns the record a caller publishes after commit.
func (r *Repository) RecordTx(ctx context.Context, tx *sql.Tx, record Record) error {
	_, err := r.AppendTx(ctx, tx, record)
	return err
}

// AppendTx appends one audit record inside the caller transaction and
// returns it with its chain fields. Lock the chain head last in the
// transaction, so every writer takes locks in the same order.
func (r *Repository) AppendTx(ctx context.Context, tx *sql.Tx, record Record) (Record, error) {
	if tx == nil {
		return Record{}, ErrStoreRequired
	}
	return r.append(ctx, tx, record)
}

func (r *Repository) pruneDue() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if !r.lastPrune.IsZero() && now.Sub(r.lastPrune) < pruneInterval {
		return false
	}
	r.lastPrune = now
	return true
}

// mysqlCharacterBounds are the MySQL column widths, in characters. MySQL
// refuses or truncates a longer value, so the repository refuses it first.
var mysqlCharacterBounds = []struct {
	name  string
	limit int
	value func(Record) string
}{
	{"actor", 191, func(r Record) string { return r.Actor }},
	{"action", 64, func(r Record) string { return r.Action }},
	{"subject", 191, func(r Record) string { return r.Subject }},
	{"outcome", 32, func(r Record) string { return r.Outcome }},
	{"request_id", 191, func(r Record) string { return r.RequestID }},
}

func (r *Repository) append(ctx context.Context, tx *sql.Tx, record Record) (Record, error) {
	if record.Time.IsZero() {
		record.Time = r.now()
	}
	record.Time = record.Time.UTC()
	source := SourceFrom(ctx)
	if record.SourceIP == "" {
		record.SourceIP = source.IP
	}
	if record.UserAgent == "" {
		record.UserAgent = source.UserAgent
	}
	record.SourceIP = boundText(record.SourceIP, maxSourceIPBytes)
	record.UserAgent = boundText(record.UserAgent, MaxUserAgentBytes)
	if r.db.Dialect() == sqlstore.TypeMySQL {
		for _, bound := range mysqlCharacterBounds {
			if utf8.RuneCountInString(bound.value(record)) > bound.limit {
				return Record{}, fmt.Errorf("record audit entry: %s exceeds %d characters", bound.name, bound.limit)
			}
		}
	}
	head, err := r.lockHead(ctx, tx)
	if err != nil {
		return Record{}, fmt.Errorf("record audit entry: %w", err)
	}
	record.Seq, record.PrevHash, record.ChainVersion = head.seq+1, head.hash, ChainVersion
	record.Hash = fieldsOf(record).hash()
	id, err := r.insert(ctx, tx, record)
	if err != nil {
		return Record{}, fmt.Errorf("record audit entry: %w", err)
	}
	record.ID = id
	if _, err := tx.ExecContext(ctx, r.db.Bind(`UPDATE audit_chain_head SET seq = ?, hash = ? WHERE id = 1`),
		record.Seq, record.Hash); err != nil {
		return Record{}, fmt.Errorf("record audit entry: %w", err)
	}
	return record, nil
}

func (r *Repository) insert(ctx context.Context, tx *sql.Tx, record Record) (int64, error) {
	statement := `INSERT INTO audit_log (occurred_at, actor, action, subject, outcome, request_id, seq, prev_hash, hash, chain_version, source_ip, user_agent) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	arguments := []any{record.Time.Format(time.RFC3339Nano), record.Actor, record.Action, record.Subject,
		record.Outcome, record.RequestID, record.Seq, record.PrevHash, record.Hash, record.ChainVersion,
		record.SourceIP, record.UserAgent}
	if r.db.Dialect() == sqlstore.TypePostgres {
		var id int64
		err := tx.QueryRowContext(ctx, r.db.Bind(statement+` RETURNING id`), arguments...).Scan(&id)
		return id, err
	}
	result, err := tx.ExecContext(ctx, statement, arguments...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// chainHead is the locked head row.
type chainHead struct {
	seq  int64
	hash string
}

// lockHead takes the write lock on the head row, creating it on first use,
// and chains pre-chain records once. Its first statement writes, so SQLite
// takes its write lock before any read.
func (r *Repository) lockHead(ctx context.Context, tx *sql.Tx) (chainHead, error) {
	upsert := `INSERT INTO audit_chain_head (id, seq, hash, adopted) VALUES (1, 0, '', 0) ON CONFLICT (id) DO UPDATE SET seq = audit_chain_head.seq`
	read := `SELECT seq, hash, adopted FROM audit_chain_head WHERE id = 1`
	switch r.db.Dialect() {
	case sqlstore.TypeMySQL:
		// An upsert takes an exclusive lock. INSERT IGNORE takes a shared
		// lock, and two shared holders deadlock on the upgrade.
		upsert = `INSERT INTO audit_chain_head (id, seq, hash, adopted) VALUES (1, 0, '', 0) ON DUPLICATE KEY UPDATE seq = seq`
		read += ` FOR UPDATE`
	case sqlstore.TypePostgres:
		read += ` FOR UPDATE`
	}
	if _, err := tx.ExecContext(ctx, upsert); err != nil {
		return chainHead{}, fmt.Errorf("lock audit chain head: %w", err)
	}
	var head chainHead
	var adopted int
	if err := tx.QueryRowContext(ctx, read).Scan(&head.seq, &head.hash, &adopted); err != nil {
		return chainHead{}, fmt.Errorf("read audit chain head: %w", err)
	}
	if adopted != 0 {
		return head, nil
	}
	return r.adopt(ctx, tx, head)
}

// adopt chains the records written before the chain existed, in id order,
// and records an adopt anchor when there were any.
func (r *Repository) adopt(ctx context.Context, tx *sql.Tx, head chainHead) (chainHead, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, occurred_at, actor, action, subject, outcome, request_id, source_ip, user_agent FROM audit_log WHERE seq = 0 ORDER BY id`)
	if err != nil {
		return chainHead{}, fmt.Errorf("read pre-chain audit records: %w", err)
	}
	type pending struct {
		id     int64
		fields chainFields
	}
	var records []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.fields.occurredAt, &p.fields.actor, &p.fields.action, &p.fields.subject,
			&p.fields.outcome, &p.fields.requestID, &p.fields.sourceIP, &p.fields.userAgent); err != nil {
			return chainHead{}, errors.Join(fmt.Errorf("scan pre-chain audit record: %w", err), rows.Close())
		}
		records = append(records, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return chainHead{}, fmt.Errorf("read pre-chain audit records: %w", err)
	}
	update := r.db.Bind(`UPDATE audit_log SET seq = ?, prev_hash = ?, hash = ?, chain_version = ? WHERE id = ?`)
	for _, p := range records {
		p.fields.seq, p.fields.prevHash = head.seq+1, head.hash
		hash := p.fields.hash()
		if _, err := tx.ExecContext(ctx, update, p.fields.seq, p.fields.prevHash, hash, ChainVersion, p.id); err != nil {
			return chainHead{}, fmt.Errorf("chain pre-chain audit record: %w", err)
		}
		head.seq, head.hash = p.fields.seq, hash
	}
	if len(records) > 0 {
		if err := r.insertAnchor(ctx, tx, Anchor{Seq: 0, RowCount: int64(len(records)), Reason: anchorAdopt}); err != nil {
			return chainHead{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, r.db.Bind(`UPDATE audit_chain_head SET seq = ?, hash = ?, adopted = 1 WHERE id = 1`),
		head.seq, head.hash); err != nil {
		return chainHead{}, fmt.Errorf("adopt pre-chain audit records: %w", err)
	}
	return head, nil
}

func (r *Repository) insertAnchor(ctx context.Context, tx *sql.Tx, anchor Anchor) error {
	if _, err := tx.ExecContext(ctx, r.db.Bind(`INSERT INTO audit_chain_anchors (seq, hash, row_count, reason, recorded_at) VALUES (?, ?, ?, ?, ?)`),
		anchor.Seq, anchor.Hash, anchor.RowCount, anchor.Reason, r.now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("record audit chain anchor: %w", err)
	}
	return nil
}

// Prepare chains the records written before the chain existed. The gateway
// calls it at startup, so the first audited mutation does not pay for it.
// It writes nothing when the chain is already adopted or the trail is empty.
func (r *Repository) Prepare(ctx context.Context) error {
	var adopted int
	err := r.db.QueryRowContext(ctx, `SELECT adopted FROM audit_chain_head WHERE id = 1`).Scan(&adopted)
	switch {
	case err == nil && adopted != 0:
		return nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("read audit chain head: %w", err)
	}
	var pending int64
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE seq = 0`).Scan(&pending); err != nil {
		return fmt.Errorf("count pre-chain audit records: %w", err)
	}
	if pending == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("adopt pre-chain audit records: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := r.lockHead(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("adopt pre-chain audit records: %w", err)
	}
	return nil
}

// Prune removes the oldest records past the retention window and records an
// anchor for them in the same transaction. It removes a contiguous seq
// prefix, so an old record after a newer one waits until that one expires.
// It reports how many records it removed.
func (r *Repository) Prune(ctx context.Context) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	head, err := r.lockHead(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	// RFC 3339 strings in UTC order lexicographically, so the cutoff can be
	// compared as text the way the rows are stored.
	cutoff := r.now().UTC().Add(-r.retention).Format(time.RFC3339Nano)
	var oldestKept sql.NullInt64
	if err := tx.QueryRowContext(ctx, r.db.Bind(`SELECT MIN(seq) FROM audit_log WHERE seq > 0 AND occurred_at >= ?`), cutoff).Scan(&oldestKept); err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	last := head.seq
	if oldestKept.Valid {
		last = oldestKept.Int64 - 1
	}
	var anchored int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM audit_chain_anchors`).Scan(&anchored); err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	if last <= anchored {
		return 0, nil
	}
	var lastHash string
	if err := tx.QueryRowContext(ctx, r.db.Bind(`SELECT hash FROM audit_log WHERE seq = ?`), last).Scan(&lastHash); err != nil {
		return 0, fmt.Errorf("prune audit log: read the hash of seq %d: %w", last, err)
	}
	result, err := tx.ExecContext(ctx, r.db.Bind(`DELETE FROM audit_log WHERE seq > 0 AND seq <= ?`), last)
	if err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	if err := r.insertAnchor(ctx, tx, Anchor{Seq: last, Hash: lastHash, RowCount: removed, Reason: anchorPrune}); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	return removed, nil
}

// Verify walks the chain in one consistent snapshot. It starts after the
// newest anchor and checks each link, each hash, and the head.
func (r *Repository) Verify(ctx context.Context) (Verification, error) {
	options := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if r.db.Dialect() == sqlstore.TypeSQLite {
		options.Isolation = sql.LevelSerializable
	}
	tx, err := r.db.BeginTx(ctx, options)
	if err != nil {
		return Verification{}, fmt.Errorf("verify audit chain: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var head chainHead
	var adopted int
	headErr := tx.QueryRowContext(ctx, `SELECT seq, hash, adopted FROM audit_chain_head WHERE id = 1`).Scan(&head.seq, &head.hash, &adopted)
	if headErr != nil && !errors.Is(headErr, sql.ErrNoRows) {
		return Verification{}, fmt.Errorf("verify audit chain: %w", headErr)
	}
	anchor, err := newestAnchor(ctx, tx)
	if err != nil {
		return Verification{}, err
	}
	if errors.Is(headErr, sql.ErrNoRows) || adopted == 0 {
		return r.verifyUnstarted(ctx, tx, anchor, headErr == nil)
	}
	var unchained sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MIN(id) FROM audit_log WHERE seq = 0`).Scan(&unchained); err != nil {
		return Verification{}, fmt.Errorf("verify audit chain: %w", err)
	}

	walk := newChainWalk(anchor)
	rows, err := tx.QueryContext(ctx, r.db.Bind(`SELECT seq, prev_hash, occurred_at, actor, action, subject, outcome, request_id, source_ip, user_agent, hash, chain_version FROM audit_log WHERE seq > ? ORDER BY seq`), walk.prevSeq)
	if err != nil {
		return Verification{}, fmt.Errorf("verify audit chain: %w", err)
	}
	for rows.Next() {
		var f chainFields
		var stored string
		var version int
		if err := rows.Scan(&f.seq, &f.prevHash, &f.occurredAt, &f.actor, &f.action, &f.subject, &f.outcome,
			&f.requestID, &f.sourceIP, &f.userAgent, &stored, &version); err != nil {
			return Verification{}, errors.Join(fmt.Errorf("verify audit chain: %w", err), rows.Close())
		}
		if !walk.next(f, stored, version) {
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return Verification{}, fmt.Errorf("verify audit chain: %w", err)
	}
	result := walk.end(head.seq, head.hash)
	if result.OK && unchained.Valid {
		result.OK, result.Reason = false, fmt.Sprintf("record id %d has no chain position", unchained.Int64)
	}
	return result, nil
}

// verifyUnstarted accepts a store whose chain has not begun: no chained
// record and no anchor. Records still waiting for adoption are not a break.
func (r *Repository) verifyUnstarted(ctx context.Context, tx *sql.Tx, anchor *Anchor, headExists bool) (Verification, error) {
	var chained int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE seq > 0`).Scan(&chained); err != nil {
		return Verification{}, fmt.Errorf("verify audit chain: %w", err)
	}
	if chained == 0 && anchor == nil {
		return Verification{OK: true}, nil
	}
	reason := "chained records exist but the chain head is missing"
	if headExists {
		reason = "chained records exist but the chain head is not adopted"
	}
	return Verification{OK: false, BrokenSeq: 1, Reason: reason, Anchor: anchor}, nil
}

func newestAnchor(ctx context.Context, tx *sql.Tx) (*Anchor, error) {
	var anchor Anchor
	var recorded string
	err := tx.QueryRowContext(ctx, `SELECT seq, hash, row_count, reason, recorded_at FROM audit_chain_anchors ORDER BY seq DESC LIMIT 1`).
		Scan(&anchor.Seq, &anchor.Hash, &anchor.RowCount, &anchor.Reason, &recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read audit chain anchor: %w", err)
	}
	if parsed, parseErr := time.Parse(time.RFC3339Nano, recorded); parseErr == nil {
		anchor.RecordedAt = parsed.UTC()
	}
	return &anchor, nil
}

// List returns one page of the trail, newest first, honoring the query's
// filters and cursor.
func (r *Repository) List(ctx context.Context, query Query) (Page, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > MaxListLimit {
		return Page{}, fmt.Errorf("%w: limit must not exceed %d", ErrInvalidQuery, MaxListLimit)
	}

	conditions := []string{"1=1"}
	arguments := []any{}
	if query.Action != "" {
		conditions = append(conditions, "action = ?")
		arguments = append(arguments, query.Action)
	}
	if query.Actor != "" {
		conditions = append(conditions, "actor = ?")
		arguments = append(arguments, query.Actor)
	}
	if !query.Since.IsZero() {
		conditions = append(conditions, "occurred_at >= ?")
		arguments = append(arguments, query.Since.UTC().Format(time.RFC3339Nano))
	}
	if !query.Until.IsZero() {
		conditions = append(conditions, "occurred_at < ?")
		arguments = append(arguments, query.Until.UTC().Format(time.RFC3339Nano))
	}
	if query.Cursor != "" {
		cursor, err := strconv.ParseInt(query.Cursor, 10, 64)
		if err != nil || cursor <= 0 {
			return Page{}, fmt.Errorf("%w: bad cursor", ErrInvalidQuery)
		}
		conditions = append(conditions, "id < ?")
		arguments = append(arguments, cursor)
	}
	// One extra row separates "page full" from "more pages exist".
	arguments = append(arguments, limit+1)

	statement := `SELECT ` + recordColumns + ` FROM audit_log WHERE ` +
		strings.Join(conditions, " AND ") + ` ORDER BY id DESC LIMIT ?`
	rows, err := r.db.QueryContext(ctx, r.db.Bind(statement), arguments...)
	if err != nil {
		return Page{}, fmt.Errorf("read audit log: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []Record
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return Page{}, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("read audit log: %w", err)
	}

	page := Page{Records: records}
	if len(records) > limit {
		page.Records = records[:limit]
		page.NextCursor = strconv.FormatInt(page.Records[limit-1].ID, 10)
	}
	return page, nil
}

// recordColumns is the column list scanRecord reads.
const recordColumns = `id, occurred_at, actor, action, subject, outcome, request_id, source_ip, user_agent, seq, prev_hash, hash, chain_version`

func scanRecord(rows *sql.Rows) (Record, error) {
	var record Record
	var occurred string
	if err := rows.Scan(&record.ID, &occurred, &record.Actor, &record.Action, &record.Subject, &record.Outcome,
		&record.RequestID, &record.SourceIP, &record.UserAgent, &record.Seq, &record.PrevHash, &record.Hash,
		&record.ChainVersion); err != nil {
		return Record{}, fmt.Errorf("scan audit entry: %w", err)
	}
	occurredAt, err := time.Parse(time.RFC3339Nano, occurred)
	if err != nil {
		return Record{}, fmt.Errorf("parse audit entry time: %w", err)
	}
	record.Time = occurredAt.UTC()
	return record, nil
}

// ExportQuery bounds one export page. From is inclusive and To exclusive.
// The window selects the seq range from its first record to its last.
type ExportQuery struct {
	From time.Time
	To   time.Time
	// AfterSeq resumes after the last seq of the previous page.
	AfterSeq int64
	// Limit caps the page at MaxListLimit.
	Limit int
}

// Export returns one page of chained records in seq order, oldest first.
// Records that have no chain position are left out. A window returns every
// record between its first and last seq, so the page stays one run of the chain.
func (r *Repository) Export(ctx context.Context, query ExportQuery) ([]Record, error) {
	limit := query.Limit
	if limit <= 0 || limit > MaxListLimit {
		limit = MaxListLimit
	}
	conditions := []string{"seq > ?"}
	arguments := []any{query.AfterSeq}
	if !query.From.IsZero() || !query.To.IsZero() {
		first, last, found, err := r.exportSeqRange(ctx, query.From, query.To)
		if err != nil {
			return nil, err
		}
		if !found {
			return []Record{}, nil
		}
		conditions = append(conditions, "seq >= ?", "seq <= ?")
		arguments = append(arguments, first, last)
	}
	arguments = append(arguments, limit)
	statement := `SELECT ` + recordColumns + ` FROM audit_log WHERE ` + strings.Join(conditions, " AND ") + ` ORDER BY seq LIMIT ?`
	rows, err := r.db.QueryContext(ctx, r.db.Bind(statement), arguments...)
	if err != nil {
		return nil, fmt.Errorf("export audit log: %w", err)
	}
	defer func() { _ = rows.Close() }()
	records := []Record{}
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("export audit log: %w", err)
	}
	return records, nil
}

// exportSeqRange finds the first and last chained seq whose time is inside
// the window. Time order can differ from seq order, so the range can hold
// records outside the window.
func (r *Repository) exportSeqRange(ctx context.Context, from, to time.Time) (first, last int64, found bool, err error) {
	conditions := []string{"seq > 0"}
	arguments := []any{}
	if !from.IsZero() {
		conditions = append(conditions, "occurred_at >= ?")
		arguments = append(arguments, from.UTC().Format(time.RFC3339Nano))
	}
	if !to.IsZero() {
		conditions = append(conditions, "occurred_at < ?")
		arguments = append(arguments, to.UTC().Format(time.RFC3339Nano))
	}
	statement := `SELECT MIN(seq), MAX(seq) FROM audit_log WHERE ` + strings.Join(conditions, " AND ")
	var low, high sql.NullInt64
	if err := r.db.QueryRowContext(ctx, r.db.Bind(statement), arguments...).Scan(&low, &high); err != nil {
		return 0, 0, false, fmt.Errorf("export audit log window: %w", err)
	}
	if !low.Valid || !high.Valid {
		return 0, 0, false, nil
	}
	return low.Int64, high.Int64, true, nil
}
