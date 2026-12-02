package usage

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

// Keep real-store fixtures inside retention as the calendar advances.
// Noon keeps nearby records in the same day, week, and month windows.
var testBase = func() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC)
}()

func testRecord(keyID, requestID string, at time.Time) Record {
	return Record{
		RequestID:      requestID,
		KeyID:          keyID,
		Timestamp:      at,
		Protocol:       "openrouter",
		Operation:      "chat",
		ModelRequested: "openai/gpt-4o",
		ModelUsed:      "openai/gpt-4o",
		Provider:       "openai",
		Status:         StatusOK,
		StatusCode:     200,
		Tokens:         Tokens{Input: 100, Output: 50, Total: 150, CacheRead: 10},
		LatencyMS:      420,
		Attempts:       1,
		Cost:           &Cost{NanoUSD: 1_250_000, Currency: "USD"},
	}
}

func TestRepositoryPutAndListByKey(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		mine := testRecord("key-a", "req-1", testBase)
		require.NoError(t, repository.Put(ctx, mine))
		require.NoError(t, repository.Put(ctx, testRecord("key-b", "req-2", testBase.Add(time.Second))))

		page, err := repository.List(ctx, Query{KeyID: "key-a"})
		require.NoError(t, err)
		require.Len(t, page.Records, 1)
		require.Empty(t, page.NextCursor)

		got := page.Records[0]
		require.Equal(t, mine.RequestID, got.RequestID)
		require.Equal(t, mine.KeyID, got.KeyID)
		require.True(t, mine.Timestamp.Equal(got.Timestamp))
		require.Equal(t, mine.Tokens, got.Tokens)
		require.NotNil(t, got.Cost)
		require.Equal(t, int64(1_250_000), got.Cost.NanoUSD)
		require.Equal(t, "USD", got.Cost.Currency)
	})
}

func TestListByKeyOrdersNewestFirstAcrossBackends(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		// Insertion order deliberately differs from time order.
		for _, offset := range []time.Duration{3 * time.Second, time.Second, 4 * time.Second, 2 * time.Second} {
			record := testRecord("key-a", "req-"+offset.String(), testBase.Add(offset))
			require.NoError(t, repository.Put(ctx, record))
		}

		page, err := repository.List(ctx, Query{KeyID: "key-a"})
		require.NoError(t, err)
		require.Len(t, page.Records, 4)
		for i := 1; i < len(page.Records); i++ {
			require.True(t, page.Records[i-1].Timestamp.After(page.Records[i].Timestamp),
				"records must order newest-first")
		}
	})
}

func TestListFiltersAndCursorPagination(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		for i := range 10 {
			record := testRecord("key-a", "req-"+string(rune('a'+i)), testBase.Add(time.Duration(i)*time.Minute))
			if i%2 == 1 {
				record.Provider = "groq"
				record.ModelUsed = "meta-llama/llama-3.3-70b"
				record.Status = StatusError
				record.StatusCode = 502
			}
			require.NoError(t, repository.Put(ctx, record))
		}

		filtered, err := repository.List(ctx, Query{KeyID: "key-a", Provider: "groq", Status: StatusError})
		require.NoError(t, err)
		require.Len(t, filtered.Records, 5)
		for _, record := range filtered.Records {
			require.Equal(t, "groq", record.Provider)
			require.Equal(t, StatusError, record.Status)
		}

		ranged, err := repository.List(ctx, Query{
			KeyID: "key-a",
			Since: testBase.Add(2 * time.Minute),
			Until: testBase.Add(5 * time.Minute),
		})
		require.NoError(t, err)
		require.Len(t, ranged.Records, 4)

		// Walk every record in pages of three without overlap or loss.
		seen := map[string]bool{}
		cursor := ""
		for {
			page, err := repository.List(ctx, Query{KeyID: "key-a", Limit: 3, Cursor: cursor})
			require.NoError(t, err)
			for _, record := range page.Records {
				require.False(t, seen[record.RequestID], "no request may repeat across pages")
				seen[record.RequestID] = true
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		require.Len(t, seen, 10)
	})
}

func TestAdminListSpansKeys(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		require.NoError(t, repository.Put(ctx, testRecord("key-a", "req-1", testBase)))
		require.NoError(t, repository.Put(ctx, testRecord("key-b", "req-2", testBase.Add(time.Second))))

		page, err := repository.List(ctx, Query{})
		require.NoError(t, err)
		require.Len(t, page.Records, 2)
		require.Equal(t, "key-b", page.Records[0].KeyID)
		require.Equal(t, "key-a", page.Records[1].KeyID)
	})
}

func TestAggregateCountersAccumulate(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		require.NoError(t, repository.Put(ctx, testRecord("key-a", "req-1", testBase)))
		second := testRecord("key-a", "req-2", testBase.Add(time.Minute))
		second.Tokens = Tokens{Input: 10, Output: 40, Total: 50}
		second.Cost = &Cost{NanoUSD: 750_000, Currency: "USD"}
		require.NoError(t, repository.Put(ctx, second))
		require.NoError(t, repository.Put(ctx, testRecord("key-b", "req-3", testBase)))

		for _, interval := range []string{IntervalDay, IntervalWeek, IntervalMonth} {
			totals, err := repository.Totals(ctx, KeyScope("key-a"), interval, testBase)
			require.NoError(t, err)
			require.Equal(t, Totals{Requests: 2, Tokens: 200, SpendNanoUSD: 2_000_000}, totals, interval)
		}

		all, err := repository.Totals(ctx, GatewayScope(), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 3, Tokens: 350, SpendNanoUSD: 3_250_000}, all)

		// A different window is empty.
		empty, err := repository.Totals(ctx, KeyScope("key-a"), IntervalDay, testBase.AddDate(0, 0, -2))
		require.NoError(t, err)
		require.Equal(t, Totals{}, empty)
	})
}

func TestCostlessRecordCarriesReasonNotZero(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		record := testRecord("key-a", "req-1", testBase)
		record.Cost = nil
		record.CostUnavailableReason = CostReasonNoPricing
		require.NoError(t, repository.Put(ctx, record))

		page, err := repository.List(ctx, Query{KeyID: "key-a"})
		require.NoError(t, err)
		require.Len(t, page.Records, 1)
		require.Nil(t, page.Records[0].Cost)
		require.Equal(t, CostReasonNoPricing, page.Records[0].CostUnavailableReason)

		totals, err := repository.Totals(ctx, KeyScope("key-a"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 1, Tokens: 150}, totals)
	})
}

func TestRetentionTTLApplied(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		retention := 48 * time.Hour
		repository, err := Open(store, Options{Retention: retention})
		require.NoError(t, err)

		record := testRecord("key-a", "req-1", time.Now().UTC())
		require.NoError(t, repository.Put(ctx, record))

		ttl, err := store.GetTTL(ctx, recordKey(record.KeyID, record.Timestamp, record.RequestID))
		require.NoError(t, err)
		require.Greater(t, ttl, time.Duration(0))
		require.LessOrEqual(t, ttl, retention)

		start, end := window(IntervalDay, record.Timestamp)
		counterTTL, err := store.GetTTL(ctx, aggregateKey(KeyScope(record.KeyID), IntervalDay, start, "requests"))
		require.NoError(t, err)
		require.Greater(t, counterTTL, time.Duration(0))
		require.LessOrEqual(t, counterTTL, time.Until(end.Add(retention))+time.Minute)
	})
}

func TestPutRejectsInvalidRecords(t *testing.T) {
	repository, err := Open(storage.NewMockStore(), Options{})
	require.NoError(t, err)
	ctx := context.Background()

	missingCost := testRecord("key-a", "req-1", testBase)
	missingCost.Cost = nil
	missingCost.CostUnavailableReason = ""
	require.ErrorIs(t, repository.Put(ctx, missingCost), ErrInvalidRecord)

	badStatus := testRecord("key-a", "req-1", testBase)
	badStatus.Status = "weird"
	require.ErrorIs(t, repository.Put(ctx, badStatus), ErrInvalidRecord)

	noKey := testRecord("", "req-1", testBase)
	require.ErrorIs(t, repository.Put(ctx, noKey), ErrInvalidRecord)

	_, err = repository.Totals(ctx, KeyScope("key-a"), "hour", testBase)
	require.ErrorIs(t, err, ErrInvalidInterval)

	// A scope that names no subject reads no counter set. Answering it with
	// the gateway total would report every account's spend as one account's.
	_, err = repository.Totals(ctx, AccountScope(""), IntervalDay, testBase)
	require.ErrorIs(t, err, ErrInvalidScope)
}

// TestAccountCounterSumsEveryKeyItHolds proves that the account meter includes every key.
// Individual key totals cannot replace their sum when enforcing an account cap.
func TestAccountCounterSumsEveryKeyItHolds(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		for _, spec := range []struct{ keyID, requestID, accountID string }{
			{"key-a", "req-1", "acme"},
			{"key-b", "req-2", "acme"},
			{"key-c", "req-3", "globex"},
		} {
			record := testRecord(spec.keyID, spec.requestID, testBase)
			record.AccountID = spec.accountID
			require.NoError(t, repository.Put(ctx, record))
		}

		perKey, err := repository.Totals(ctx, KeyScope("key-a"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 1, Tokens: 150, SpendNanoUSD: 1_250_000}, perKey)

		account, err := repository.Totals(ctx, AccountScope("acme"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 2, Tokens: 300, SpendNanoUSD: 2_500_000}, account,
			"the account total must be the sum over every key it holds")

		other, err := repository.Totals(ctx, AccountScope("globex"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 1, Tokens: 150, SpendNanoUSD: 1_250_000}, other,
			"one account's traffic must not reach another account's counter")
	})
}

// TestTeamCounterSumsEveryAttributedKey proves team aggregation across keys and accounts.
// A teamless record advances no team counter. One team's traffic never reaches another's.
func TestTeamCounterSumsEveryAttributedKey(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		for _, spec := range []struct{ keyID, requestID, accountID, teamID string }{
			{"key-a", "req-1", "acme", "platform"},
			{"key-b", "req-2", "globex", "platform"},
			{"key-c", "req-3", "acme", ""},
			{"key-d", "req-4", "acme", "research"},
		} {
			record := testRecord(spec.keyID, spec.requestID, testBase)
			record.AccountID = spec.accountID
			record.TeamID = spec.teamID
			require.NoError(t, repository.Put(ctx, record))
		}

		team, err := repository.Totals(ctx, TeamScope("platform"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 2, Tokens: 300, SpendNanoUSD: 2_500_000}, team,
			"the team total must span every attributed key, across accounts")

		other, err := repository.Totals(ctx, TeamScope("research"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 1, Tokens: 150, SpendNanoUSD: 1_250_000}, other,
			"one team's traffic must not reach another team's counter")

		account, err := repository.Totals(ctx, AccountScope("acme"), IntervalDay, testBase)
		require.NoError(t, err)
		require.Equal(t, Totals{Requests: 3, Tokens: 450, SpendNanoUSD: 3_750_000}, account,
			"team attribution must not change what the account counter reads")

		_, err = repository.Totals(ctx, TeamScope(""), IntervalDay, testBase)
		require.ErrorIs(t, err, ErrInvalidScope,
			"a team scope without a subject must refuse rather than read the wrong counters")
	})
}

// TestListByAccountSpansEveryKey covers the per-provider aggregation read path.
// The repository indexes records by key. An account query scans and filters those records to return every account key's records.
func TestListByAccountSpansEveryKey(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		for _, spec := range []struct{ keyID, requestID, accountID string }{
			{"key-a", "req-1", "acme"},
			{"key-b", "req-2", "acme"},
			{"key-c", "req-3", "globex"},
		} {
			record := testRecord(spec.keyID, spec.requestID, testBase)
			record.AccountID = spec.accountID
			require.NoError(t, repository.Put(ctx, record))
		}

		page, err := repository.List(ctx, Query{AccountID: "acme"})
		require.NoError(t, err)
		require.Len(t, page.Records, 2)

		keys := []string{page.Records[0].KeyID, page.Records[1].KeyID}
		require.ElementsMatch(t, []string{"key-a", "key-b"}, keys)
	})
}

func TestListFiltersByGuardrailVerdictAndKeepsCacheFields(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := context.Background()
		repository, err := Open(store, Options{})
		require.NoError(t, err)

		for i := range 6 {
			record := testRecord("key-a", "req-"+string(rune('a'+i)), testBase.Add(time.Duration(i)*time.Minute))
			switch i % 3 {
			case 1:
				record.GuardrailVerdict = "refuse"
				record.GuardrailCheck = "prompt-injection"
			case 2:
				record.GuardrailVerdict = "redact"
			}
			if i == 0 {
				record.CacheStatus = "HIT"
				record.CacheSimilarity = 0.91
				record.CacheSemantic = true
			}
			require.NoError(t, repository.Put(ctx, record))
		}

		refused, err := repository.List(ctx, Query{KeyID: "key-a", GuardrailVerdict: "refuse"})
		require.NoError(t, err)
		require.Len(t, refused.Records, 2)
		for _, record := range refused.Records {
			require.Equal(t, "refuse", record.GuardrailVerdict)
			require.Equal(t, "prompt-injection", record.GuardrailCheck)
		}

		redacted, err := repository.List(ctx, Query{KeyID: "key-a", GuardrailVerdict: "redact"})
		require.NoError(t, err)
		require.Len(t, redacted.Records, 2)

		// The cache fields survive the round trip through the stored blob.
		semantic, err := repository.List(ctx, Query{KeyID: "key-a", RequestID: "req-a"})
		require.NoError(t, err)
		require.Len(t, semantic.Records, 1)
		require.Equal(t, "HIT", semantic.Records[0].CacheStatus)
		require.InDelta(t, 0.91, semantic.Records[0].CacheSimilarity, 1e-9)
		require.True(t, semantic.Records[0].CacheSemantic)
	})
}

// TestListBoundsTheCallerLimit holds the allocation bound. The activity route
// passes any positive ?limit= value through, so the repository must size the
// page from the clamped limit and never from the caller's number.
func TestListBoundsTheCallerLimit(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		repository, err := Open(store, Options{})
		require.NoError(t, err)
		require.NoError(t, repository.Put(t.Context(), testRecord("key-a", "req-1", testBase)))

		for _, limit := range []int{MaxListLimit + 1, math.MaxInt32, math.MaxInt} {
			page, err := repository.List(t.Context(), Query{Limit: limit})
			require.NoError(t, err)
			require.Len(t, page.Records, 1)
			require.LessOrEqual(t, cap(page.Records), MaxListLimit,
				"a caller limit of %d must not size the page", limit)
		}
	})
}
