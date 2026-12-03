package storage

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dgraph-io/badger/v4"
	"github.com/dgraph-io/badger/v4/options"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// badgerEngineOptions supplies the same engine settings at open and restore.
func badgerEngineOptions(config BadgerConfig, readOnly bool) (badger.Options, error) {
	opts := badger.DefaultOptions(config.Path)
	if config.InMemory {
		opts = badger.DefaultOptions("").WithInMemory(true)
	}
	switch config.Compression {
	case "", "snappy":
		opts.Compression = options.Snappy
	case "none":
		opts.Compression = options.None
	case "zstd":
		opts.Compression = options.ZSTD
	default:
		return badger.Options{}, errors.New("unsupported Badger compression")
	}
	if config.GCInterval < 0 || !(config.GCDiscardRatio > 0 && config.GCDiscardRatio < 1) {
		return badger.Options{}, errors.New("invalid Badger garbage collection settings")
	}
	opts.SyncWrites = config.SyncWrites && !config.InMemory
	opts.NumVersionsToKeep = config.NumVersions
	opts.NumLevelZeroTables = config.NumLevelZero
	opts.MemTableSize = config.MemTableSize
	opts.NumMemtables = 5
	opts.NumLevelZeroTablesStall = 10
	opts.NumCompactors = 4
	opts.BlockCacheSize = 256 << 20
	opts.ReadOnly = readOnly
	opts.Logger = badgerLog{}
	return opts, nil
}

// badgerLog forwards Badger warnings and errors to the process logger. It
// drops Badger INFO and DEBUG lines: they report table and level counts at
// each open and close and interleave with the command output an operator reads.
type badgerLog struct {
	// logger is nil in production, which selects the process logger at call time.
	logger *zerolog.Logger
}

var _ badger.Logger = badgerLog{}

func (l badgerLog) Errorf(format string, args ...any) {
	l.target().Error().Str("component", "badger").Msg(badgerMessage(format, args))
}

func (l badgerLog) Warningf(format string, args ...any) {
	l.target().Warn().Str("component", "badger").Msg(badgerMessage(format, args))
}

func (badgerLog) Infof(string, ...any) {}

func (badgerLog) Debugf(string, ...any) {}

func (l badgerLog) target() *zerolog.Logger {
	if l.logger != nil {
		return l.logger
	}
	return &log.Logger
}

func badgerMessage(format string, args []any) string {
	return strings.TrimSpace(fmt.Sprintf(format, args...))
}
