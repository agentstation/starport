package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/localauth"
	"github.com/agentstation/starport/internal/server/dto"
	"github.com/agentstation/starport/internal/server/requestctx"
	"github.com/agentstation/starport/internal/usage"
)

// AuditRecorder records one admin mutation on the durable trail. Every
// mutating controller holds one; a nil recorder records nothing, which is
// what a deployment without the relational store gets.
type AuditRecorder interface {
	Record(ctx context.Context, record audit.Record) error
}

// AuditReader serves the recorded trail to the admin surface.
type AuditReader interface {
	List(ctx context.Context, query audit.Query) (audit.Page, error)
}

// AuditChain checks the trail's hash chain and pages it out for export.
type AuditChain interface {
	Verify(ctx context.Context) (audit.Verification, error)
	Export(ctx context.Context, query audit.ExportQuery) ([]audit.Record, error)
}

// AuditTrail is the whole trail: the mutating controllers write it and the
// admin routes read, verify, and export it. The audit repository satisfies
// every part.
type AuditTrail interface {
	AuditRecorder
	AuditReader
	AuditChain
}

// auditActor names the request's actor for the trail. A console session
// beats the synthetic operator key it runs as, because the grant kind or the
// identity subject is who actually asked.
func auditActor(ctx context.Context) string {
	if grant, subject, ok := requestctx.GetConsoleSession(ctx); ok {
		if grant == string(localauth.GrantIdentity) && subject != "" {
			return audit.ActorUserPrefix + subject
		}
		return audit.ActorConsolePrefix + grant
	}
	if key, ok := requestctx.GetAPIKeyModel(ctx); ok && key != nil && key.Name != "" {
		return audit.ActorKeyPrefix + key.Name
	}
	if keyID, ok := requestctx.GetAPIKeyID(ctx); ok && keyID != "" {
		return audit.ActorKeyPrefix + keyID
	}
	return audit.ActorAnonymous
}

// writeAudit records one mutation attempt that reached its store. The
// failure argument is the store's answer: nil records OutcomeOK, anything
// else OutcomeError. A trail write failure is logged and does not change
// the caller's response, because the mutation already happened.
func writeAudit(ctx context.Context, recorder AuditRecorder, action, subject string, failure error) {
	if recorder == nil {
		return
	}
	recordAudit(ctx, recorder, auditActor(ctx), action, subject, failure)
}

// recordAudit records one mutation for an actor the caller names. A route
// that runs before a session exists, such as the identity callback, names
// its actor here because the request carries none yet.
func recordAudit(ctx context.Context, recorder AuditRecorder, actor, action, subject string, failure error) {
	if recorder == nil {
		return
	}
	outcome := audit.OutcomeOK
	if failure != nil {
		outcome = audit.OutcomeError
	}
	record := audit.Record{
		Actor:     actor,
		Action:    action,
		Subject:   subject,
		Outcome:   outcome,
		RequestID: middleware.GetReqID(ctx),
	}
	if err := recorder.Record(ctx, record); err != nil {
		log.Error().Err(err).Str("action", action).Msg("Failed to write the audit record")
	}
}

// AuditController serves the admin audit listing, the chain check, and the
// export.
type AuditController struct {
	trail AuditReader
	chain AuditChain
}

// NewAuditController creates the audit controller. A reader that also
// checks the chain serves the verify and export routes; any other reader
// degrades them to 503.
func NewAuditController(trail AuditReader) *AuditController {
	chain, _ := trail.(AuditChain)
	return &AuditController{trail: trail, chain: chain}
}

// auditExportMaxPages bounds one export walk: one million records, past
// what the default retention keeps for a busy admin surface.
const auditExportMaxPages = 1000

// Verify handles GET /api/v1/admin/audit/verify. It answers 200 with the
// verdict, whether the chain holds or breaks, and names the first broken seq.
func (h *AuditController) Verify(w http.ResponseWriter, r *http.Request) {
	if h.chain == nil {
		dto.WriteError(w, http.StatusServiceUnavailable, dto.ErrorTypeServerError,
			"The audit trail is not configured")
		return
	}
	result, err := h.chain.Verify(r.Context())
	if err != nil {
		log.Error().Err(err).Msg("Failed to verify the audit chain")
		dto.WriteError(w, http.StatusInternalServerError, dto.ErrorTypeServerError,
			"Failed to verify the audit chain")
		return
	}
	if err := dto.WriteJSON(w, http.StatusOK, result); err != nil {
		log.Error().Err(err).Msg("Failed to write response")
	}
}

// Export handles GET /api/v1/admin/audit/export. It streams chained records
// as NDJSON in seq order, oldest first, with their chain fields. from is
// inclusive and to exclusive, both RFC 3339.
func (h *AuditController) Export(w http.ResponseWriter, r *http.Request) {
	if h.chain == nil {
		dto.WriteError(w, http.StatusServiceUnavailable, dto.ErrorTypeServerError,
			"The audit trail is not configured")
		return
	}
	values := r.URL.Query()
	from, err := activityTimeParameter(values.Get("from"), "from")
	if err != nil {
		dto.WriteError(w, http.StatusBadRequest, dto.ErrorTypeInvalidRequest, err.Error())
		return
	}
	to, err := activityTimeParameter(values.Get("to"), "to")
	if err != nil {
		dto.WriteError(w, http.StatusBadRequest, dto.ErrorTypeInvalidRequest, err.Error())
		return
	}
	query := audit.ExportQuery{From: from, To: to, Limit: audit.MaxListLimit}
	w.Header().Set("Content-Type", usage.NDJSONContentType)
	w.Header().Set("Content-Disposition", `attachment; filename="starport-audit.ndjson"`)
	encoder := json.NewEncoder(w)
	for page := 0; page < auditExportMaxPages; page++ {
		records, err := h.chain.Export(r.Context(), query)
		if err != nil {
			// Headers are already written; ending the stream is the only
			// honest failure signal left.
			log.Error().Err(err).Msg("Failed to export the audit trail")
			return
		}
		for _, record := range records {
			if err := encoder.Encode(record); err != nil {
				log.Error().Err(err).Msg("Failed to write audit export records")
				return
			}
		}
		if len(records) < query.Limit {
			return
		}
		query.AfterSeq = records[len(records)-1].Seq
	}
}

// List handles GET /api/v1/admin/audit. It serves one page of the trail,
// newest first, under the listing's filters.
func (h *AuditController) List(w http.ResponseWriter, r *http.Request) {
	if h.trail == nil {
		dto.WriteError(w, http.StatusServiceUnavailable, dto.ErrorTypeServerError,
			"The audit trail is not configured")
		return
	}

	query, err := auditQueryFromRequest(r)
	if err != nil {
		dto.WriteError(w, http.StatusBadRequest, dto.ErrorTypeInvalidRequest, err.Error())
		return
	}

	page, err := h.trail.List(r.Context(), query)
	if err != nil {
		if errors.Is(err, audit.ErrInvalidQuery) {
			dto.WriteError(w, http.StatusBadRequest, dto.ErrorTypeInvalidRequest, err.Error())
			return
		}
		log.Error().Err(err).Msg("Failed to list the audit trail")
		dto.WriteError(w, http.StatusInternalServerError, dto.ErrorTypeServerError,
			"Failed to list the audit trail")
		return
	}

	records := page.Records
	if records == nil {
		records = []audit.Record{}
	}
	if err := dto.WriteList(w, http.StatusOK, records, page.NextCursor); err != nil {
		log.Error().Err(err).Msg("Failed to write response")
	}
}

func auditQueryFromRequest(r *http.Request) (audit.Query, error) {
	values := r.URL.Query()
	query := audit.Query{
		Action: values.Get("action"),
		Actor:  values.Get("actor"),
		Cursor: values.Get("cursor"),
	}

	since, err := activityTimeParameter(values.Get("since"), "since")
	if err != nil {
		return audit.Query{}, err
	}
	query.Since = since

	until, err := activityTimeParameter(values.Get("until"), "until")
	if err != nil {
		return audit.Query{}, err
	}
	query.Until = until

	if raw := values.Get(fieldLimit); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			return audit.Query{}, errors.New("limit must be a positive integer")
		}
		query.Limit = limit
	}

	return query, nil
}
