package controllers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/usage"
)

// fakeAuditChain pages canned records by seq and remembers each query.
type fakeAuditChain struct {
	fakeAuditReader
	verdict audit.Verification
	records []audit.Record
	queries []audit.ExportQuery
}

func (f *fakeAuditChain) Verify(context.Context) (audit.Verification, error) {
	return f.verdict, nil
}

func (f *fakeAuditChain) Export(_ context.Context, query audit.ExportQuery) ([]audit.Record, error) {
	f.queries = append(f.queries, query)
	page := []audit.Record{}
	for _, record := range f.records {
		if record.Seq > query.AfterSeq && len(page) < query.Limit {
			page = append(page, record)
		}
	}
	return page, nil
}

// decodeAuditExport reads an NDJSON export body back into records.
func decodeAuditExport(t *testing.T, body []byte) []audit.Record {
	t.Helper()
	records := []audit.Record{}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		var record audit.Record
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &record))
		records = append(records, record)
	}
	require.NoError(t, scanner.Err())
	return records
}

// TestAuditChainRoutesDegradeWithoutChain answers 503 when the reader
// cannot check the chain, never an empty verdict or an empty export.
func TestAuditChainRoutesDegradeWithoutChain(t *testing.T) {
	for _, controller := range []*AuditController{NewAuditController(nil), NewAuditController(&fakeAuditReader{})} {
		response := httptest.NewRecorder()
		controller.Verify(response, httptest.NewRequest(http.MethodGet, "/audit/verify", nil))
		require.Equal(t, http.StatusServiceUnavailable, response.Code)

		response = httptest.NewRecorder()
		controller.Export(response, httptest.NewRequest(http.MethodGet, "/audit/export", nil))
		require.Equal(t, http.StatusServiceUnavailable, response.Code)
	}
}

// TestAuditVerifyReportsTheBrokenSeq keeps a broken chain a 200 answer that
// names the first broken seq and the reason.
func TestAuditVerifyReportsTheBrokenSeq(t *testing.T) {
	chain := &fakeAuditChain{verdict: audit.Verification{
		Checked: 3, FirstSeq: 1, LastSeq: 3, BrokenSeq: 2,
		Reason: "hash does not match the record content",
	}}
	response := httptest.NewRecorder()
	NewAuditController(chain).Verify(response, httptest.NewRequest(http.MethodGet, "/audit/verify", nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `{"ok":false,"checked":3,"first_seq":1,"last_seq":3,"broken_seq":2,"reason":"hash does not match the record content"}`,
		response.Body.String())
}

// TestAuditExportPagesBySeqAndPassesTheWindow proves the export walks every
// page by seq and carries the from and to bounds to each page.
func TestAuditExportPagesBySeqAndPassesTheWindow(t *testing.T) {
	chain := &fakeAuditChain{}
	for seq := int64(1); seq <= audit.MaxListLimit+5; seq++ {
		chain.records = append(chain.records, audit.Record{Seq: seq, Hash: "h", Action: "key.create"})
	}
	request := httptest.NewRequest(http.MethodGet,
		"/audit/export?from=2026-01-01T00:00:00Z&to=2026-02-01T00:00:00Z", nil)
	response := httptest.NewRecorder()
	NewAuditController(chain).Export(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, usage.NDJSONContentType, response.Header().Get("Content-Type"))

	records := decodeAuditExport(t, response.Body.Bytes())
	require.Len(t, records, audit.MaxListLimit+5)
	assert.Equal(t, int64(audit.MaxListLimit+5), records[len(records)-1].Seq)
	require.Len(t, chain.queries, 2)
	assert.Equal(t, int64(audit.MaxListLimit), chain.queries[1].AfterSeq)
	for _, query := range chain.queries {
		assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), query.From.UTC())
		assert.Equal(t, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), query.To.UTC())
	}
}

// TestAuditExportRejectsABadWindow refuses a bound that is not RFC 3339.
func TestAuditExportRejectsABadWindow(t *testing.T) {
	for _, target := range []string{"/audit/export?from=yesterday", "/audit/export?to=1700000000"} {
		response := httptest.NewRecorder()
		NewAuditController(&fakeAuditChain{}).Export(response, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusBadRequest, response.Code, target)
	}
}

// TestAuditExportRoundTripReverifies writes a real trail, exports it over
// HTTP, and checks the exported records alone against the chain. An edit
// in the store then shows on the verify route.
func TestAuditExportRoundTripReverifies(t *testing.T) {
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(t.Context()))
	trail, err := audit.Open(db, 0)
	require.NoError(t, err)
	for _, subject := range []string{"key_1", "key_2", "key_3"} {
		require.NoError(t, trail.Record(t.Context(), audit.Record{
			Actor: "console:local-token", Action: "key.create", Subject: subject, Outcome: audit.OutcomeOK,
		}))
	}
	controller := NewAuditController(trail)

	response := httptest.NewRecorder()
	controller.Export(response, httptest.NewRequest(http.MethodGet, "/audit/export", nil))
	require.Equal(t, http.StatusOK, response.Code)
	records := decodeAuditExport(t, response.Body.Bytes())
	require.Len(t, records, 3)
	assert.True(t, audit.VerifyRecords(nil, records).OK)
	assert.NotEmpty(t, records[2].PrevHash)
	assert.Equal(t, records[1].Hash, records[2].PrevHash)

	_, err = db.ExecContext(t.Context(), `UPDATE audit_log SET subject = 'key_x' WHERE seq = 2`)
	require.NoError(t, err)
	response = httptest.NewRecorder()
	controller.Verify(response, httptest.NewRequest(http.MethodGet, "/audit/verify", nil))
	require.Equal(t, http.StatusOK, response.Code)
	var verdict audit.Verification
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &verdict))
	assert.False(t, verdict.OK)
	assert.Equal(t, int64(2), verdict.BrokenSeq)
}
