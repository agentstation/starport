package storage

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestBadgerEngineOptionsUseWarningLevelLogger(t *testing.T) {
	opts, err := badgerEngineOptions(BadgerConfig{InMemory: true, Compression: "none", NumVersions: 1, NumLevelZero: 5, MemTableSize: 64 << 20, GCDiscardRatio: 0.5}, false)
	require.NoError(t, err)
	require.IsType(t, badgerLog{}, opts.Logger)
}

func TestBadgerLogDropsInfoAndForwardsWarnings(t *testing.T) {
	var out bytes.Buffer
	logger := zerolog.New(&out)
	adapter := badgerLog{logger: &logger}

	adapter.Debugf("debug %d", 1)
	adapter.Infof("All %d tables opened in %s\n", 0, "0s")
	require.Empty(t, out.String())

	adapter.Warningf("value log %s\n", "truncated")
	adapter.Errorf("compaction %s", "failed")
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 2)
	for index, want := range []struct{ level, message string }{
		{"warn", "value log truncated"},
		{"error", "compaction failed"},
	} {
		var entry map[string]string
		require.NoError(t, json.Unmarshal([]byte(lines[index]), &entry))
		require.Equal(t, want.level, entry["level"])
		require.Equal(t, want.message, entry["message"])
		require.Equal(t, "badger", entry["component"])
	}
}

func TestOpenBadgerWritesNoInfoLines(t *testing.T) {
	var out bytes.Buffer
	logger := zerolog.New(&out)
	opts, err := badgerEngineOptions(BadgerConfig{Path: t.TempDir(), Compression: "none", NumVersions: 1, NumLevelZero: 5, MemTableSize: 64 << 20, GCDiscardRatio: 0.5}, false)
	require.NoError(t, err)
	opts.Logger = badgerLog{logger: &logger}
	db, err := badger.Open(opts)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	require.Empty(t, out.String())
}
