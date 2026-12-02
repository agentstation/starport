package server

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/protocol/scim"
	"github.com/agentstation/starport/internal/server/controllers"
	"github.com/agentstation/starport/internal/server/requestctx"
)

// SCIMBasePath is where the SCIM 2.0 directory routes live.
const SCIMBasePath = "/scim/v2"

// RequireSCIMToken admits only an active SCIM token. It ignores the
// authentication mode and console sessions, so every request presents the token.
func (m *AuthMiddleware) RequireSCIMToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractAPIKey(r)
		if token == "" {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusUnauthorized, Detail: "Missing SCIM token"})
			return
		}
		record, err := m.apiKeys.GetByHash(r.Context(), apikey.LookupHash(token))
		if errors.Is(err, apikey.ErrNotFound) {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusUnauthorized, Detail: "Invalid SCIM token"})
			return
		}
		if err != nil {
			log.Error().Err(err).Msg("Failed to look up the SCIM token")
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusInternalServerError, Detail: "Authentication error"})
			return
		}
		key := record.APIKey
		if !key.IsSCIM() {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusForbidden, Detail: "This key is not a SCIM token"})
			return
		}
		if !key.Active || key.IsExpired() {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusUnauthorized, Detail: "The SCIM token is disabled or expired"})
			return
		}
		ctx := requestctx.WithAPIKeyID(r.Context(), key.ID)
		ctx = requestctx.WithAPIKeyModel(ctx, &key)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// scimRequestWindowSeconds is the window of the SCIM request limit.
const scimRequestWindowSeconds = 60

// scimRateLimit meters SCIM requests for each token. It runs after
// RequireSCIMToken, so the token is known. The limit applies whether or not
// the operator turned on the /v1 rate limit, because an identity provider
// that loops must not use up the identity store. A request limit set on the
// token itself replaces the deployment's SCIM limit. Every answer is a SCIM
// message.
func (s *Server) scimRateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var deployment *limits.RequestLimit
		if s.cfg != nil && s.cfg.SCIMRequestsPerMinute > 0 {
			deployment = &limits.RequestLimit{Limit: s.cfg.SCIMRequestsPerMinute, WindowSeconds: scimRequestWindowSeconds}
		}
		var keyLimits *limits.Limits
		if key, ok := requestctx.GetAPIKeyModel(r.Context()); ok && key != nil {
			keyLimits = key.Limits
		}
		rules := limits.RequestRules(nil, keyLimits, deployment)
		if len(rules) == 0 || s.rateLimits == nil {
			next.ServeHTTP(w, r)
			return
		}
		keyID, ok := requestctx.GetAPIKeyID(r.Context())
		if !ok || keyID == "" {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusInternalServerError, Detail: "Rate limit caller missing"})
			return
		}
		binding, err := s.consumeRequestRules(r.Context(), rules, "", keyID)
		if err != nil && s.admissionWithdrawn() {
			w.Header().Set("Retry-After", "1")
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusServiceUnavailable, Detail: "Directory provisioning is temporarily unavailable"})
			return
		}
		if err != nil {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusInternalServerError, Detail: "Rate limit error"})
			return
		}
		binding.writeHeaders(w)
		if !binding.decision.Allowed {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusTooManyRequests, Detail: "Too many SCIM requests for this token. Retry after the Retry-After interval."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// mountSCIM registers the SCIM routes behind the SCIM token and its request
// limit. Every answer, an unknown path included, is a SCIM message.
func mountSCIM(r chi.Router, auth *AuthMiddleware, limit func(http.Handler) http.Handler, handler *controllers.SCIMController) {
	r.Use(auth.RequireSCIMToken, limit)
	r.Get("/ServiceProviderConfig", handler.ServiceProviderConfig)
	r.Get("/ResourceTypes", handler.ResourceTypes)
	r.Get("/ResourceTypes/{id}", handler.ResourceType)
	r.Get("/Schemas", handler.Schemas)
	r.Get("/Schemas/{id}", handler.Schema)
	r.Route("/Users", func(r chi.Router) {
		r.Get("/", handler.ListUsers)
		r.Post("/", handler.CreateUser)
		r.Get("/{id}", handler.GetUser)
		r.Put("/{id}", handler.ReplaceUser)
		r.Patch("/{id}", handler.PatchUser)
		r.Delete("/{id}", handler.DeleteUser)
	})
	r.Route("/Groups", func(r chi.Router) {
		r.Get("/", handler.ListGroups)
		r.Post("/", handler.CreateGroup)
		r.Get("/{id}", handler.GetGroup)
		r.Put("/{id}", handler.ReplaceGroup)
		r.Patch("/{id}", handler.PatchGroup)
		r.Delete("/{id}", handler.DeleteGroup)
	})
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusNotFound, Detail: "No SCIM endpoint has this path"})
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusMethodNotAllowed, Detail: "This SCIM endpoint does not support the method"})
	})
}
