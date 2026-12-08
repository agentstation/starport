package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/sqlstore"
)

// chainConfigs returns SQLite and, when their URLs are set, PostgreSQL and
// MySQL stores, each isolated to this test.
func chainConfigs(t *testing.T) map[string]sqlstore.Config {
	t.Helper()
	configs := map[string]sqlstore.Config{
		sqlstore.TypeSQLite: {Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "starport.db")}},
	}
	if address := os.Getenv("TEST_POSTGRES_URL"); address != "" {
		configs[sqlstore.TypePostgres] = isolatedChainConfig(t, sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: address}})
	} else {
		t.Log("UNVERIFIED: TEST_POSTGRES_URL is required for the PostgreSQL case")
	}
	if dsn := os.Getenv("TEST_MYSQL_DSN"); dsn != "" {
		configs[sqlstore.TypeMySQL] = isolatedChainConfig(t, sqlstore.Config{Type: sqlstore.TypeMySQL, MySQL: sqlstore.MySQLConfig{DSN: dsn}})
	} else {
		t.Log("UNVERIFIED: TEST_MYSQL_DSN is required for the MySQL case")
	}
	return configs
}

// isolatedChainConfig keeps the test in a schema or database that it owns.
func isolatedChainConfig(t *testing.T, config sqlstore.Config) sqlstore.Config {
	t.Helper()
	admin, err := sqlstore.Open(config)
	require.NoError(t, err)
	name := "starport_audit_" + strings.ToLower(rand.Text())
	var create, drop string
	switch config.Type {
	case sqlstore.TypePostgres:
		parsed, err := url.Parse(config.Postgres.URL)
		require.NoError(t, err)
		query := parsed.Query()
		query.Set("search_path", name)
		parsed.RawQuery = query.Encode()
		config.Postgres.URL = parsed.String()
		quoted := pgx.Identifier{name}.Sanitize()
		create, drop = "CREATE SCHEMA "+quoted, "DROP SCHEMA "+quoted+" CASCADE"
	case sqlstore.TypeMySQL:
		parsed, err := mysql.ParseDSN(config.MySQL.DSN)
		require.NoError(t, err)
		parsed.DBName = name
		config.MySQL.DSN = parsed.FormatDSN()
		create, drop = "CREATE DATABASE `"+name+"`", "DROP DATABASE `"+name+"`"
	}
	if _, err := admin.ExecContext(t.Context(), create); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, drop); err != nil {
			t.Error(err)
		}
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	return config
}

func openChainRepository(t *testing.T, config sqlstore.Config, retention time.Duration) *Repository {
	t.Helper()
	db, err := sqlstore.Open(config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(t.Context()))
	repository, err := Open(db, retention)
	require.NoError(t, err)
	return repository
}

func recordN(t *testing.T, repository *Repository, n int) {
	t.Helper()
	for index := range n {
		require.NoError(t, repository.Record(t.Context(), Record{
			Actor: "key:ci", Action: "key.create", Subject: fmt.Sprintf("key-%d", index), Outcome: OutcomeOK,
		}))
	}
}

func requireVerified(t *testing.T, repository *Repository) Verification {
	t.Helper()
	result, err := repository.Verify(t.Context())
	require.NoError(t, err)
	require.True(t, result.OK, "verification failed at seq %d: %s", result.BrokenSeq, result.Reason)
	return result
}

func requireBroken(t *testing.T, repository *Repository, seq int64, reason string) {
	t.Helper()
	result, err := repository.Verify(t.Context())
	require.NoError(t, err)
	require.False(t, result.OK)
	require.Equal(t, seq, result.BrokenSeq)
	require.Contains(t, result.Reason, reason)
}

func execRaw(t *testing.T, repository *Repository, statement string, arguments ...any) {
	t.Helper()
	_, err := repository.db.ExecContext(t.Context(), repository.db.Bind(statement), arguments...)
	require.NoError(t, err)
}

func TestChainAppendLinksEachRecordToTheLast(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			repository := openChainRepository(t, config, 0)
			empty := requireVerified(t, repository)
			require.Zero(t, empty.Checked)

			recordN(t, repository, 3)
			records, err := repository.Export(t.Context(), ExportQuery{})
			require.NoError(t, err)
			require.Len(t, records, 3)
			previous := ""
			for index, record := range records {
				require.Equal(t, int64(index+1), record.Seq)
				require.Equal(t, previous, record.PrevHash)
				require.Equal(t, ChainVersion, record.ChainVersion)
				require.Len(t, record.Hash, 64)
				require.Equal(t, fieldsOf(record).hash(), record.Hash)
				previous = record.Hash
			}
			result := requireVerified(t, repository)
			require.Equal(t, int64(3), result.Checked)
			require.Equal(t, int64(1), result.FirstSeq)
			require.Equal(t, int64(3), result.LastSeq)
		})
	}
}

func TestChainEncodingSeparatesFields(t *testing.T) {
	base := chainFields{seq: 1, occurredAt: "2026-01-01T00:00:00Z", actor: "key:a", action: "b"}
	shifted := base
	shifted.actor, shifted.action = "key:ab", ""
	require.NotEqual(t, base.hash(), shifted.hash())
}

func TestVerifyDetectsAnEditedRecord(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			repository := openChainRepository(t, config, 0)
			recordN(t, repository, 4)
			execRaw(t, repository, `UPDATE audit_log SET subject = 'forged' WHERE seq = 2`)
			requireBroken(t, repository, 2, "hash does not match")
		})
	}
}

func TestVerifyDetectsADeletedRecord(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			middle := openChainRepository(t, config, 0)
			recordN(t, middle, 4)
			execRaw(t, middle, `DELETE FROM audit_log WHERE seq = 2`)
			requireBroken(t, middle, 2, "expected seq 2, found seq 3")
		})
	}
	t.Run("oldest", func(t *testing.T) {
		repository := openAuditRepository(t, 0)
		recordN(t, repository, 3)
		execRaw(t, repository, `DELETE FROM audit_log WHERE seq = 1`)
		requireBroken(t, repository, 1, "expected seq 1, found seq 2")
	})
	t.Run("newest", func(t *testing.T) {
		repository := openAuditRepository(t, 0)
		recordN(t, repository, 3)
		execRaw(t, repository, `DELETE FROM audit_log WHERE seq = 3`)
		requireBroken(t, repository, 3, "the head is seq 3")
	})
	t.Run("all", func(t *testing.T) {
		repository := openAuditRepository(t, 0)
		recordN(t, repository, 3)
		execRaw(t, repository, `DELETE FROM audit_log`)
		requireBroken(t, repository, 1, "the head is seq 3")
	})
}

func TestVerifyDetectsAReorderedRecord(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			repository := openChainRepository(t, config, 0)
			recordN(t, repository, 4)
			// Swap the positions of two records and keep their hashes.
			execRaw(t, repository, `UPDATE audit_log SET seq = 100 WHERE seq = 2`)
			execRaw(t, repository, `UPDATE audit_log SET seq = 2 WHERE seq = 3`)
			execRaw(t, repository, `UPDATE audit_log SET seq = 3 WHERE seq = 100`)
			requireBroken(t, repository, 2, "prev_hash does not match")
		})
	}
}

func TestVerifyDetectsAnUnchainedRecordAfterAdoption(t *testing.T) {
	repository := openAuditRepository(t, 0)
	recordN(t, repository, 2)
	execRaw(t, repository, `INSERT INTO audit_log (occurred_at, actor, action, subject, outcome, request_id) VALUES (?, 'key:x', 'key.create', 'side-door', 'ok', '')`,
		time.Now().UTC().Format(time.RFC3339Nano))
	result, err := repository.Verify(t.Context())
	require.NoError(t, err)
	require.False(t, result.OK)
	require.Contains(t, result.Reason, "has no chain position")
}

func TestPruneRecordsAnAnchorThatVerificationAccepts(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			repository := openChainRepository(t, config, 24*time.Hour)
			now := time.Now().UTC()
			for index, age := range []time.Duration{72 * time.Hour, 48 * time.Hour, 30 * time.Hour, time.Hour, 0} {
				_, err := repository.appendOwn(t, Record{Time: now.Add(-age), Actor: "key:ci", Action: "key.create",
					Subject: fmt.Sprintf("key-%d", index), Outcome: OutcomeOK})
				require.NoError(t, err)
			}
			removed, err := repository.Prune(t.Context())
			require.NoError(t, err)
			require.Equal(t, int64(3), removed)

			result := requireVerified(t, repository)
			require.NotNil(t, result.Anchor)
			require.Equal(t, int64(3), result.Anchor.Seq)
			require.Equal(t, int64(3), result.Anchor.RowCount)
			require.Equal(t, "prune", result.Anchor.Reason)
			require.Equal(t, int64(4), result.FirstSeq)
			require.Equal(t, int64(2), result.Checked)

			again, err := repository.Prune(t.Context())
			require.NoError(t, err)
			require.Zero(t, again)

			// A deletion past the anchor is still a break.
			execRaw(t, repository, `DELETE FROM audit_log WHERE seq = 4`)
			requireBroken(t, repository, 4, "expected seq 4, found seq 5")
		})
	}
}

// appendOwn appends one record in its own transaction without pruning.
func (r *Repository) appendOwn(t *testing.T, record Record) (Record, error) {
	t.Helper()
	tx, err := r.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	chained, err := r.AppendTx(t.Context(), tx, record)
	if err != nil {
		_ = tx.Rollback()
		return Record{}, err
	}
	return chained, tx.Commit()
}

func TestPruneKeepsAnOldRecordThatFollowsANewerOne(t *testing.T) {
	repository := openAuditRepository(t, 24*time.Hour)
	now := time.Now().UTC()
	for _, age := range []time.Duration{48 * time.Hour, time.Hour, 48 * time.Hour} {
		_, err := repository.appendOwn(t, Record{Time: now.Add(-age), Actor: "key:ci", Action: "key.create", Subject: "s", Outcome: OutcomeOK})
		require.NoError(t, err)
	}
	removed, err := repository.Prune(t.Context())
	require.NoError(t, err)
	require.Equal(t, int64(1), removed)
	requireVerified(t, repository)
}

func TestPruneOfEveryRecordLeavesAVerifiedChain(t *testing.T) {
	repository := openAuditRepository(t, 24*time.Hour)
	_, err := repository.appendOwn(t, Record{Time: time.Now().Add(-48 * time.Hour), Actor: "key:ci", Action: "key.create", Subject: "s", Outcome: OutcomeOK})
	require.NoError(t, err)
	removed, err := repository.Prune(t.Context())
	require.NoError(t, err)
	require.Equal(t, int64(1), removed)
	requireVerified(t, repository)
	recordN(t, repository, 1)
	result := requireVerified(t, repository)
	require.Equal(t, int64(2), result.FirstSeq)
}

func TestRecordPrunesAtMostOncePerInterval(t *testing.T) {
	repository := openAuditRepository(t, 24*time.Hour)
	clock := time.Now().UTC()
	repository.now = func() time.Time { return clock }
	old := Record{Time: clock.Add(-48 * time.Hour), Actor: "key:ci", Action: "key.create", Subject: "old", Outcome: OutcomeOK}
	fresh := Record{Actor: "key:ci", Action: "key.create", Subject: "fresh", Outcome: OutcomeOK}

	require.NoError(t, repository.Record(t.Context(), fresh))
	require.NoError(t, repository.Record(t.Context(), old))
	page, err := repository.List(t.Context(), Query{})
	require.NoError(t, err)
	require.Len(t, page.Records, 2, "the second write is inside the interval and does not prune")

	clock = clock.Add(pruneInterval)
	require.NoError(t, repository.Record(t.Context(), fresh))
	page, err = repository.List(t.Context(), Query{})
	require.NoError(t, err)
	require.Len(t, page.Records, 3, "the old record follows a newer one, so the prefix rule keeps it")
	requireVerified(t, repository)
}

func TestAdoptionChainsRecordsWrittenBeforeTheChain(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			repository := openChainRepository(t, config, 0)
			base := time.Now().UTC().Truncate(time.Second)
			for index := range 3 {
				// The pre-chain write path: migration 0014 leaves these columns at their defaults.
				execRaw(t, repository, `INSERT INTO audit_log (occurred_at, actor, action, subject, outcome, request_id) VALUES (?, ?, ?, ?, ?, ?)`,
					base.Add(time.Duration(index)*time.Second).Format(time.RFC3339Nano), "key:ci", "key.create", fmt.Sprintf("legacy-%d", index), OutcomeOK, "")
			}
			before, err := repository.Verify(t.Context())
			require.NoError(t, err)
			require.True(t, before.OK, "records waiting for adoption are not a break")

			require.NoError(t, repository.Prepare(t.Context()))
			require.NoError(t, repository.Prepare(t.Context()))
			recordN(t, repository, 1)
			result := requireVerified(t, repository)
			require.Equal(t, int64(4), result.Checked)
			require.NotNil(t, result.Anchor)
			require.Equal(t, "adopt", result.Anchor.Reason)
			require.Equal(t, int64(3), result.Anchor.RowCount)

			records, err := repository.Export(t.Context(), ExportQuery{})
			require.NoError(t, err)
			require.Len(t, records, 4)
			require.Equal(t, "legacy-0", records[0].Subject)
			require.Equal(t, int64(1), records[0].Seq)
			require.Equal(t, "key-0", records[3].Subject)
		})
	}
}

func TestPrepareOnAnEmptyTrailWritesNothing(t *testing.T) {
	repository := openAuditRepository(t, 0)
	require.NoError(t, repository.Prepare(t.Context()))
	var heads int
	require.NoError(t, repository.db.QueryRowContext(t.Context(), `SELECT count(*) FROM audit_chain_head`).Scan(&heads))
	require.Zero(t, heads)
}

func TestConcurrentAppendsFormOneChain(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			const writers, each = 4, 15
			// On PostgreSQL and MySQL, each writer holds its own pool, like
			// separate gateway replicas. SQLite serves one gateway for each
			// state root (the seat lock), so its writers share that gateway's
			// pool. SQLite has no queue for writers in different pools: a
			// writer that commits takes the lock again before a waiter wakes.
			// Separate SQLite pools in a loop would make the result depend on
			// the busy timeout, not on the chain.
			repositories := make([]*Repository, writers)
			for index := range repositories {
				if config.Type == sqlstore.TypeSQLite && index > 0 {
					shared, err := Open(repositories[0].db, 0)
					require.NoError(t, err)
					repositories[index] = shared
					continue
				}
				repositories[index] = openChainRepository(t, config, 0)
			}
			var group sync.WaitGroup
			errs := make(chan error, writers*each)
			for index, repository := range repositories {
				group.Go(func() {
					for item := range each {
						errs <- repository.Record(t.Context(), Record{Actor: fmt.Sprintf("key:w%d", index),
							Action: "key.create", Subject: fmt.Sprintf("k%d", item), Outcome: OutcomeOK})
					}
				})
			}
			group.Wait()
			close(errs)
			for err := range errs {
				require.NoError(t, err)
			}
			result := requireVerified(t, repositories[0])
			require.Equal(t, int64(writers*each), result.Checked)
			require.Equal(t, int64(writers*each), result.LastSeq)
		})
	}
}

func TestAppendFromAnotherPoolWaitsForTheHeldHead(t *testing.T) {
	for name, config := range chainConfigs(t) {
		t.Run(name, func(t *testing.T) {
			// Two pools on one store, like a CLI command next to a gateway.
			holder := openChainRepository(t, config, 0)
			waiter := openChainRepository(t, config, 0)
			recordN(t, holder, 1)

			tx, err := holder.db.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			held, err := holder.AppendTx(t.Context(), tx, Record{Actor: "key:holder", Action: "config.commit", Subject: "held", Outcome: OutcomeOK})
			require.NoError(t, err)

			done := make(chan error, 1)
			go func() {
				done <- waiter.Record(t.Context(), Record{Actor: "key:waiter", Action: "key.create", Subject: "waited", Outcome: OutcomeOK})
			}()
			// Let the waiter reach the held lock before the holder commits.
			time.Sleep(100 * time.Millisecond)
			require.NoError(t, tx.Commit())
			require.NoError(t, <-done)

			records, err := waiter.Export(t.Context(), ExportQuery{})
			require.NoError(t, err)
			require.Len(t, records, 3)
			require.Equal(t, "held", records[1].Subject)
			require.Equal(t, int64(3), records[2].Seq, "the waiter chains after the record that held the head")
			require.Equal(t, held.Hash, records[2].PrevHash)
			requireVerified(t, waiter)
		})
	}
}

func TestRecordTakesTheSourceFromTheContext(t *testing.T) {
	repository := openAuditRepository(t, 0)
	ctx := WithSource(t.Context(), Source{IP: "203.0.113.9", UserAgent: "starport-cli/1.0 " + strings.Repeat("x", 600)})
	require.NoError(t, repository.Record(ctx, Record{Actor: "key:ci", Action: "key.create", Subject: "a", Outcome: OutcomeOK}))
	page, err := repository.List(t.Context(), Query{})
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	require.Equal(t, "203.0.113.9", page.Records[0].SourceIP)
	require.Len(t, page.Records[0].UserAgent, MaxUserAgentBytes)
	requireVerified(t, repository)
}

func TestRecordPublishesEachCommittedRecord(t *testing.T) {
	repository := openAuditRepository(t, 0)
	var published []Record
	repository.OnRecorded(func(record Record) { published = append(published, record) })
	recordN(t, repository, 2)

	tx, err := repository.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, repository.RecordTx(t.Context(), tx, Record{Actor: "key:ci", Action: "config.commit", Subject: "rolled-back", Outcome: OutcomeOK}))
	require.NoError(t, tx.Rollback())

	require.Len(t, published, 2, "a transactional append publishes only when its caller does")
	require.Equal(t, int64(2), published[1].Seq)
	require.Equal(t, published[0].Hash, published[1].PrevHash)
}

func TestExportRoundTripReverifies(t *testing.T) {
	repository := openAuditRepository(t, 24*time.Hour)
	now := time.Now().UTC()
	for index, age := range []time.Duration{48 * time.Hour, 3 * time.Hour, 2 * time.Hour, time.Hour} {
		_, err := repository.appendOwn(t, Record{Time: now.Add(-age), Actor: "key:ci", Action: "key.create",
			Subject: fmt.Sprintf("k%d", index), Outcome: OutcomeOK, RequestID: "req", SourceIP: "198.51.100.4", UserAgent: "ua"})
		require.NoError(t, err)
	}
	_, err := repository.Prune(t.Context())
	require.NoError(t, err)
	live := requireVerified(t, repository)

	var stream bytes.Buffer
	for after := int64(0); ; {
		page, err := repository.Export(t.Context(), ExportQuery{AfterSeq: after, Limit: 2})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		for _, record := range page {
			require.NoError(t, json.MarshalWrite(&stream, record))
			stream.WriteByte('\n')
		}
		after = page[len(page)-1].Seq
	}
	var decoded []Record
	scanner := bufio.NewScanner(&stream)
	for scanner.Scan() {
		var record Record
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &record))
		decoded = append(decoded, record)
	}
	require.Len(t, decoded, 3)
	result := VerifyRecords(live.Anchor, decoded)
	require.True(t, result.OK, result.Reason)

	decoded[1].Subject = "forged"
	result = VerifyRecords(live.Anchor, decoded)
	require.False(t, result.OK)
	require.Equal(t, decoded[1].Seq, result.BrokenSeq)

	window, err := repository.Export(t.Context(), ExportQuery{From: now.Add(-150 * time.Minute), To: now.Add(-30 * time.Minute)})
	require.NoError(t, err)
	require.Len(t, window, 2)
	require.Equal(t, "k2", window[0].Subject)
}

// TestExportWindowStaysOneRunOfTheChain exports a window over records whose
// times are out of seq order. The export keeps every seq between the ends.
func TestExportWindowStaysOneRunOfTheChain(t *testing.T) {
	repository := openAuditRepository(t, 0)
	now := time.Now().UTC()
	for index, age := range []time.Duration{5 * time.Hour, 2 * time.Hour, 10 * time.Hour, time.Hour, 6 * time.Hour} {
		_, err := repository.appendOwn(t, Record{Time: now.Add(-age), Actor: "key:ci", Action: "key.create",
			Subject: fmt.Sprintf("k%d", index), Outcome: OutcomeOK})
		require.NoError(t, err)
	}
	window, err := repository.Export(t.Context(), ExportQuery{From: now.Add(-3 * time.Hour), To: now.Add(-30 * time.Minute)})
	require.NoError(t, err)
	require.Len(t, window, 3, "seq 3 is outside the window but sits between seq 2 and seq 4")
	require.Equal(t, []int64{2, 3, 4}, []int64{window[0].Seq, window[1].Seq, window[2].Seq})
	start := &Anchor{Seq: window[0].Seq - 1, Hash: window[0].PrevHash}
	result := VerifyRecords(start, window)
	require.True(t, result.OK, result.Reason)

	page, err := repository.Export(t.Context(), ExportQuery{From: now.Add(-3 * time.Hour), To: now.Add(-30 * time.Minute), AfterSeq: 2, Limit: 1})
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, int64(3), page[0].Seq)

	empty, err := repository.Export(t.Context(), ExportQuery{From: now.Add(time.Hour)})
	require.NoError(t, err)
	require.Empty(t, empty)
}

func TestMySQLBoundsAreRefusedBeforeHashing(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("UNVERIFIED: TEST_MYSQL_DSN is required for the MySQL bound")
	}
	repository := openChainRepository(t, isolatedChainConfig(t, sqlstore.Config{Type: sqlstore.TypeMySQL, MySQL: sqlstore.MySQLConfig{DSN: dsn}}), 0)
	err := repository.Record(t.Context(), Record{Actor: "key:" + strings.Repeat("a", 200), Action: "key.create", Outcome: OutcomeOK})
	require.ErrorContains(t, err, "actor exceeds 191 characters")
	requireVerified(t, repository)
}
