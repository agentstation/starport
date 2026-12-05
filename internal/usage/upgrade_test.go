package usage

import (
	"encoding/json/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

func loadUpgradeUsage(t *testing.T) []storage.TransferRecord {
	t.Helper()
	data, err := os.ReadFile("testdata/upgrade-v121.jsonl")
	require.NoError(t, err)
	var records []storage.TransferRecord
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var row struct {
			Key     string `json:"key"`
			Value   string `json:"value"`
			Expires int64  `json:"expires_at_millis"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &row, json.RejectUnknownMembers(true)))
		records = append(records, storage.TransferRecord{Key: row.Key, Value: []byte(row.Value), ExpiresAtMillis: row.Expires})
	}
	return records
}

func upgradeUsageScope(value UpgradeWindowUsage) Scope {
	switch value.Kind {
	case scopeKindAccount:
		return AccountScope(value.Holder)
	case scopeKindKey:
		return KeyScope(value.Holder)
	case scopeKindTeam:
		return TeamScope(value.Holder)
	}
	return GatewayScope()
}

func TestUpgradeWindowUsagesReadsFixture(t *testing.T) {
	records := loadUpgradeUsage(t)
	require.Len(t, records, 54)
	values, err := UpgradeWindowUsages(records)
	require.NoError(t, err)
	require.Len(t, values, len(records))

	// Each value maps back to the key that the counter writer builds.
	keys := make([]string, 0, len(values))
	for _, value := range values {
		keys = append(keys, aggregateKey(upgradeUsageScope(value), value.Interval, value.Start, value.Counter))
	}
	want := make([]string, 0, len(records))
	for _, record := range records {
		want = append(want, record.Key)
	}
	slices.Sort(keys)
	slices.Sort(want)
	require.Equal(t, want, keys)

	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	require.Contains(t, values, UpgradeWindowUsage{Kind: scopeKindAccount, Holder: "acct-alpha", Interval: "month", Start: month, Counter: counterSpend, Amount: 36012000})
	require.Contains(t, values, UpgradeWindowUsage{Kind: scopeKindAccount, Holder: "acct-alpha", Interval: "day", Start: day, Counter: counterTokens, Amount: 90})
	require.Contains(t, values, UpgradeWindowUsage{Kind: scopeKindKey, Holder: "STARPORT_06MDKTW1X7AJQV2PF3KBA14BW82P", Interval: "day", Start: day, Counter: counterSpend, Amount: 36009000})
	require.True(t, slices.IsSortedFunc(values, func(a, b UpgradeWindowUsage) int { return strings.Compare(a.Kind, b.Kind) }))
	gateway := 0
	for _, value := range values {
		if value.Kind == scopeKindGateway {
			require.Empty(t, value.Holder)
			gateway++
		}
	}
	require.Equal(t, 9, gateway)

	// The input order does not change the output.
	reversed := slices.Clone(records)
	slices.Reverse(reversed)
	again, err := UpgradeWindowUsages(reversed)
	require.NoError(t, err)
	require.Equal(t, values, again)
}

func TestUpgradeWindowUsagesReadsTeamAndGatewayCounters(t *testing.T) {
	week := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	team := aggregateKey(TeamScope("cbb37fe3-8d74-41e3-8846-d3b342c263b1"), "month", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), counterSpend)
	gateway := aggregateKey(GatewayScope(), "week", week, counterRequests)
	values, err := UpgradeWindowUsages([]storage.TransferRecord{{Key: team, Value: []byte("17")}, {Key: gateway, Value: []byte("0")}})
	require.NoError(t, err)
	require.Equal(t, []UpgradeWindowUsage{
		{Kind: scopeKindGateway, Interval: "week", Start: week, Counter: counterRequests, Amount: 0},
		{Kind: scopeKindTeam, Holder: "cbb37fe3-8d74-41e3-8846-d3b342c263b1", Interval: "month", Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Counter: counterSpend, Amount: 17},
	}, values)
	values, err = UpgradeWindowUsages(nil)
	require.NoError(t, err)
	require.Empty(t, values)
}

func TestUpgradeWindowUsagesRefusesWithKey(t *testing.T) {
	valid := "usage:v1:agg:account:YWNjdC1hbHBoYQ:day:1796256000:spend"
	for name, record := range map[string]storage.TransferRecord{
		"other prefix":          {Key: "usage:v1:record:x", Value: []byte("1")},
		"unknown kind":          {Key: "usage:v1:agg:user:YWNjdC1hbHBoYQ:day:1796256000:spend", Value: []byte("1")},
		"gateway with holder":   {Key: "usage:v1:agg:all:YWNjdC1hbHBoYQ:day:1796256000:spend", Value: []byte("1")},
		"holder without kind":   {Key: "usage:v1:agg:account:day:1796256000:spend", Value: []byte("1")},
		"padded holder":         {Key: "usage:v1:agg:account:YWNjdC1hbHBoYQ==:day:1796256000:spend", Value: []byte("1")},
		"empty holder":          {Key: "usage:v1:agg:account::day:1796256000:spend", Value: []byte("1")},
		"unknown interval":      {Key: "usage:v1:agg:account:YWNjdC1hbHBoYQ:hour:1796256000:spend", Value: []byte("1")},
		"unknown counter":       {Key: "usage:v1:agg:account:YWNjdC1hbHBoYQ:day:1796256000:cost", Value: []byte("1")},
		"unaligned start":       {Key: "usage:v1:agg:account:YWNjdC1hbHBoYQ:day:1796256001:spend", Value: []byte("1")},
		"week start on a day":   {Key: "usage:v1:agg:account:YWNjdC1hbHBoYQ:week:1796256000:spend", Value: []byte("1")},
		"padded start":          {Key: "usage:v1:agg:account:YWNjdC1hbHBoYQ:day:01796256000:spend", Value: []byte("1")},
		"negative value":        {Key: valid, Value: []byte("-1")},
		"signed value":          {Key: valid, Value: []byte("+1")},
		"decimal fraction":      {Key: valid, Value: []byte("1.0")},
		"empty value":           {Key: valid, Value: nil},
		"value above int64 max": {Key: valid, Value: []byte("9223372036854775808")},
	} {
		t.Run(name, func(t *testing.T) {
			values, err := UpgradeWindowUsages([]storage.TransferRecord{record})
			require.ErrorIs(t, err, ErrCorruptRecord)
			require.ErrorContains(t, err, `"`+record.Key+`"`)
			require.Nil(t, values)
		})
	}
	values, err := UpgradeWindowUsages([]storage.TransferRecord{{Key: valid, Value: []byte("1")}, {Key: valid, Value: []byte("1")}})
	require.ErrorIs(t, err, ErrCorruptRecord)
	require.ErrorContains(t, err, `"`+valid+`"`)
	require.Nil(t, values)
}
