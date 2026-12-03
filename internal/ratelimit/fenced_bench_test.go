package ratelimit

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
)

// sqlCheckedAuthority is the earlier fenced counter path. It reads the SQL
// approval before and after the native guarded write, as a budget write does.
type sqlCheckedAuthority struct{ *recovery.Authority }

func (s sqlCheckedAuthority) CompareAndSwapCounter(ctx context.Context, mutation storage.CompareAndSwapMutation) error {
	return s.CompareAndSwapInWindow(ctx, []storage.CompareAndSwapMutation{mutation}, storage.TimeWindow{})
}

// openBenchmarkAuthority opens a recovery authority on real Valkey with a real
// PostgreSQL approval witness, as a shared fleet deployment does.
func openBenchmarkAuthority(b *testing.B, valkeyURL, postgresURL string) (*recovery.Authority, storage.KVStore) {
	b.Helper()
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: postgresURL}})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(b.Context()); err != nil {
		b.Fatal(err)
	}
	witness, err := recovery.New(db)
	if err != nil {
		b.Fatal(err)
	}
	deployment := "ratelimit-bench-" + rand.Text()
	b.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), db.Bind("DELETE FROM catalog_recovery WHERE deployment_id = ?"), deployment)
	})
	kv, err := storage.OpenValkey(storage.ValkeyConfig{DeploymentID: deployment, URL: valkeyURL})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if keys, err := kv.ScanWithPrefix(context.Background(), "", 1000); err == nil && len(keys) > 0 {
			_ = kv.BatchDelete(context.Background(), keys)
		}
		_ = kv.Close()
	})
	backend := kv.(storage.IncarnationProvider)
	identity, err := backend.ObserveIncarnation(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	closed, err := witness.Initialize(b.Context(), deployment)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := witness.ApproveAuthority(b.Context(), backend, closed, identity, "ratelimit-bench-fixture", "first"); err != nil {
		b.Fatal(err)
	}
	authority, err := witness.OpenAuthority(b.Context(), backend, deployment)
	if err != nil {
		b.Fatal(err)
	}
	return authority, kv
}

// BenchmarkFencedConsumeLatency measures the rate-limit cost of one request.
// A request consumes one counter for each rule in sequence, as the server
// middleware does. Each iteration runs one request on each path in a rotated
// order, so host load affects the three paths equally. Run it with a fixed
// count, for example -benchtime=3000x, to get a stable p99.
func BenchmarkFencedConsumeLatency(b *testing.B) {
	valkeyURL, postgresURL := os.Getenv("TEST_VALKEY_URL"), os.Getenv("TEST_POSTGRES_URL")
	if valkeyURL == "" || postgresURL == "" {
		b.Skip("UNVERIFIED: real Valkey and PostgreSQL are required")
	}
	authority, kv := openBenchmarkAuthority(b, valkeyURL, postgresURL)
	unfenced, err := Open(kv, nil)
	if err != nil {
		b.Fatal(err)
	}
	sqlChecked, err := OpenFenced(sqlCheckedAuthority{authority}, nil)
	if err != nil {
		b.Fatal(err)
	}
	native, err := OpenFenced(authority, nil)
	if err != nil {
		b.Fatal(err)
	}
	paths := []struct {
		name       string
		repository Repository
	}{{"unfenced", unfenced}, {"sql-checked", sqlChecked}, {"native", native}}

	for _, rules := range []int{1, 3} {
		b.Run(fmt.Sprintf("rules=%d", rules), func(b *testing.B) {
			subjects := make([][]string, len(paths))
			for index, path := range paths {
				for rule := range rules {
					subjects[index] = append(subjects[index], fmt.Sprintf("bench:%s:%d:rule-%d", path.name, rules, rule))
				}
			}
			request := func(ctx context.Context, index int) time.Duration {
				start := time.Now()
				for _, subject := range subjects[index] {
					decision, err := paths[index].repository.Consume(ctx, subject, 1<<40, time.Hour)
					if err != nil || !decision.Allowed {
						b.Fatalf("%s: allowed=%t err=%v", paths[index].name, decision.Allowed, err)
					}
				}
				return time.Since(start)
			}
			for range 200 {
				for index := range paths {
					request(b.Context(), index)
				}
			}
			samples := make([][]time.Duration, len(paths))
			iteration := 0
			for b.Loop() {
				for offset := range paths {
					index := (iteration + offset) % len(paths)
					samples[index] = append(samples[index], request(b.Context(), index))
				}
				iteration++
			}
			for index, path := range paths {
				slices.Sort(samples[index])
				b.ReportMetric(percentile(samples[index], 50), path.name+"-p50-us")
				b.ReportMetric(percentile(samples[index], 99), path.name+"-p99-us")
			}
		})
	}
}

func percentile(sorted []time.Duration, rank int) float64 {
	if len(sorted) == 0 {
		return 0
	}
	index := min(len(sorted)-1, (len(sorted)*rank+99)/100-1)
	return float64(sorted[max(index, 0)].Nanoseconds()) / 1e3
}
