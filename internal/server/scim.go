package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/apikey"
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
		secret := extractAPIKey(r)
		if secret == "" {
			_ = scim.WriteProblem(w, &scim.Problem{Status: http.StatusUnauthorized, Detail: "Missing SCIM token"})
			return
		}
		hash := sha256.Sum256([]byte(secret))
		record, err := m.apiKeys.GetByHash(r.Context(), hex.EncodeToString(hash[:]))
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

// mountSCIM registers the SCIM routes behind the SCIM token. Every answer,
// an unknown path included, is a SCIM message.
func mountSCIM(r chi.Router, auth *AuthMiddleware, handler *controllers.SCIMController) {
	r.Use(auth.RequireSCIMToken)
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
