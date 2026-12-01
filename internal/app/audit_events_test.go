package app

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/events"
	"github.com/agentstation/starport/internal/sqlstore"
)

// TestAuditRecordsReachTheWebhookStream pins the off-box copy of the chain:
// each committed record reaches a receiver as one audit.recorded event that
// carries its seq and hashes.
func TestAuditRecordsReachTheWebhookStream(t *testing.T) {
	received := make(chan events.Event, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err == nil {
			var event events.Event
			if json.Unmarshal(body, &event) == nil {
				received <- event
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	dispatcher := events.NewDispatcher([]string{receiver.URL}, "secret", events.Options{})
	t.Cleanup(func() { _ = dispatcher.Close(t.Context()) })

	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "starport.db")}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(t.Context()))
	trail, err := audit.Open(db, 0)
	require.NoError(t, err)
	publishAuditRecords(trail, dispatcher)

	for _, subject := range []string{"first", "second"} {
		require.NoError(t, trail.Record(t.Context(), audit.Record{Actor: "key:ci", Action: "key.create", Subject: subject, Outcome: audit.OutcomeOK}))
	}
	var stream []events.Event
	for len(stream) < 2 {
		select {
		case event := <-received:
			stream = append(stream, event)
		case <-time.After(10 * time.Second):
			t.Fatalf("received %d of 2 audit events", len(stream))
		}
	}
	require.Equal(t, events.TypeAuditRecorded, stream[0].Type)
	require.Equal(t, "first", stream[0].Data["subject"])
	require.Equal(t, "1", stream[0].Data["seq"])
	require.Equal(t, "2", stream[1].Data["seq"])
	require.Equal(t, stream[0].Data["hash"], stream[1].Data["prev_hash"])
	require.Len(t, stream[1].Data["hash"], 64)
}
