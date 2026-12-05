package app

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/upgrade"
)

func TestUpgradeCompositionNamesThePostgresClient(t *testing.T) {
	// The URLs are built from parts, so no source line holds a credential-shaped URL.
	const password = "secret"
	user := url.UserPassword("user", password)
	for _, address := range []url.URL{
		{Scheme: "postgres", User: user, Host: "db.example:5432", Path: "/starport", RawQuery: "sslmode=disable"},
		{Scheme: "postgresql", User: user, Host: "db.example", Path: "/starport", RawQuery: "application_name=starport&sslmode=require"},
	} {
		named, err := upgradePostgresURL(address.String())
		require.NoError(t, err)
		parsed, err := url.Parse(named)
		require.NoError(t, err)
		require.Equal(t, []string{upgrade.ClientName}, parsed.Query()["application_name"], named)
		require.NotEmpty(t, parsed.Query().Get("sslmode"), named)
		got, _ := parsed.User.Password()
		require.Equal(t, password, got)
	}

	keyword, err := upgradePostgresURL("host=db.example user=starport application_name=starport")
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(keyword, " application_name="+upgrade.ClientName), keyword)

	_, err = upgradePostgresURL(" ")
	require.ErrorContains(t, err, "PostgreSQL connection URL")

	_, err = upgradePostgresURL("postgres://" + user.String() + "@db.example:bad/starport")
	require.EqualError(t, err, "upgrade requires a valid PostgreSQL connection URL")
	require.NotContains(t, err.Error(), password)
}

func TestUpgradeCompositionRefusesUnsupportedSources(t *testing.T) {
	supported := func() *config.Config {
		cfg := &config.Config{}
		cfg.Storage.SQL.Mode = sqlstore.TypePostgres
		cfg.Storage.SQL.Postgres.URL = "postgres://starport@db.example/starport"
		cfg.Storage.Mode = storage.StorageTypeValkey
		cfg.Files.Backend = config.BlobBackendObjectStore
		cfg.Security.MasterKey = "configured-master-key-of-the-test-fixture"
		return cfg
	}
	require.NoError(t, checkUpgradeConfiguration(supported()))

	for _, tc := range []struct {
		name   string
		change func(*config.Config)
		want   string
	}{
		{"sqlite", func(c *config.Config) { c.Storage.SQL.Mode = sqlstore.TypeSQLite }, "PostgreSQL relational storage"},
		{"mysql", func(c *config.Config) { c.Storage.SQL.Mode = sqlstore.TypeMySQL }, "PostgreSQL relational storage"},
		{"badger", func(c *config.Config) { c.Storage.Mode = storage.StorageTypeBadger }, "Valkey runtime storage"},
		{"filesystem", func(c *config.Config) { c.Files.Backend = config.BlobBackendFilesystem }, "object store file backend"},
		{"no master key", func(c *config.Config) { c.Security.MasterKey = " " }, "configured encryption key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := supported()
			tc.change(cfg)
			require.ErrorContains(t, checkUpgradeConfiguration(cfg), tc.want)
			// The refusal comes before any store opens.
			_, err := InspectUpgrade(context.Background(), cfg, UpgradeRequest{Operation: upgrade.Request{OperationID: "op", JournalRoot: t.TempDir()}})
			require.ErrorContains(t, err, tc.want)
		})
	}
	require.ErrorContains(t, checkUpgradeConfiguration(nil), "deployment configuration")
}
