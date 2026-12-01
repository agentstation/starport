package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/authmode"
	"github.com/agentstation/starport/internal/authorization"
	"github.com/agentstation/starport/internal/console"
	"github.com/agentstation/starport/internal/endpoint"
	"github.com/agentstation/starport/internal/files"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/localauth"
	"github.com/agentstation/starport/internal/presets"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/providers/keyring"
	"github.com/agentstation/starport/internal/proxy"
	"github.com/agentstation/starport/internal/ratelimit"
	"github.com/agentstation/starport/internal/server/controllers"
	"github.com/agentstation/starport/internal/telemetry"
	"github.com/agentstation/starport/internal/usage"
)

var (
	// ErrConfigRequired reports an absent HTTP server configuration.
	ErrConfigRequired = errors.New("server config is required")
	// ErrServiceRequired reports an absent gateway use-case service.
	ErrServiceRequired = errors.New("gateway service is required")
	// ErrAPIKeysRequired reports an absent API key repository.
	ErrAPIKeysRequired = errors.New("API key repository is required")
	// ErrAccountsRequired reports an absent account repository.
	ErrAccountsRequired = errors.New("account repository is required")
	// ErrProviderKeysRequired reports an absent provider-key service.
	ErrProviderKeysRequired = errors.New("provider key service is required")
	// ErrRateLimitsRequired reports an absent rate-limit repository.
	ErrRateLimitsRequired = errors.New("rate-limit repository is required")
	// ErrProviderOperationsRequired reports an absent provider operations port.
	ErrProviderOperationsRequired = errors.New("provider operations are required")

	errServerClosed = errors.New("HTTP server is closed")
)

// Server represents the HTTP server with new handler organization
type Server struct {
	router     *chi.Mux
	cfg        *Config
	httpServer *http.Server

	// mu guards the listener state. Bind holds the listener, Serve hands it
	// to httpServer, and Close releases a listener that never served.
	mu       sync.Mutex
	listener net.Listener
	served   bool
	closed   bool

	// Ready application dependencies
	service            proxy.Proxy
	apiKeys            apikey.Repository
	accounts           account.Repository
	providerKeys       keyring.ProviderKeys
	rateLimits         ratelimit.Repository
	usage              usage.Repository
	providerOperations controllers.ProviderOperations
	telemetry          *telemetry.Metrics
	tracing            *telemetry.Tracing
	events             controllers.EventEmitter

	// teamBudgets reads the stored spend budget of one team, or is nil when
	// the deployment configured no identity plane: a key may then carry a
	// team attribution, but nothing meters it.
	teamBudgets func(ctx context.Context, teamID string) (*limits.TeamBudget, error)

	// Handler collection
	controllers *controllers.Controllers

	// Middleware
	auth              *AuthMiddleware
	discoveryRegistry connectors.LeasingRegistry

	// authPolicy is the running authentication mode. It is the server's copy
	// of one shared value: the middleware reads it per request and the console
	// switch writes it, so a change reaches traffic without a restart.
	authPolicy *authmode.Policy
}

// Dependencies contains ready application ports for the HTTP adapter.
type Dependencies struct {
	// Readiness checks common admission prerequisites without external I/O.
	Readiness func() bool
	// RecoveryAdmission checks known ownership withdrawals from memory.
	RecoveryAdmission   func() error
	AuthorizationStatus func() authorization.Status
	Authorization       *authorization.Cache
	PermissionClock     authorization.Clock
	Service             proxy.Proxy
	APIKeys             apikey.Repository
	Accounts            account.Repository
	ProviderKeys        keyring.ProviderKeys
	RateLimits          ratelimit.Repository
	ProviderOperations  controllers.ProviderOperations
	Console             console.PageServer
	// Usage serves recorded request activity. A nil repository degrades
	// the activity and metrics endpoints to 503, loudly.
	Usage usage.Repository
	// Catalog serves snapshot freshness, diffs, and forced acquisition. A
	// nil port degrades the catalog endpoints to 503, loudly.
	Catalog controllers.CatalogOperations
	// Configuration serves the configuration admin surface. A nil port
	// degrades the configuration endpoints to 503, loudly.
	Configuration controllers.ConfigurationOperations
	// DiscoveryRegistry retains the accepted generation for catalog discovery.
	DiscoveryRegistry connectors.LeasingRegistry
	// Presets serves stored preset management. A nil repository degrades
	// the preset endpoints to 503, loudly.
	Presets presets.Repository
	// Templates serves account templates: the named creation defaults an
	// account can be stamped from. A nil repository degrades the template
	// endpoints to 503, loudly.
	Templates account.TemplateRepository
	// Files serves the stored file surface. A nil service degrades the file
	// endpoints to 503, loudly: the routes stay registered so a caller reads
	// that this deployment configured no file storage rather than that the
	// gateway has no files API.
	Files *files.Service
	// Jobs serves work that outlives its request. A nil service degrades the
	// video endpoints to 503, loudly, for the same reason a nil file service
	// does: the routes stay registered so a caller reads that this deployment
	// configured no job store rather than that the gateway has no video API.
	Jobs *jobs.Service
	// Batches serves the batch surface. A nil service degrades the batch
	// endpoints to 503, loudly, for the same reason a nil job service does.
	Batches *jobs.BatchService

	// FileBackend names the blob backend behind that service, for the admin
	// surface to report. An empty name reads as no file storage at all.
	FileBackend string
	// LocalGate redeems console launch tickets and verifies console sessions
	// against this machine's local admin token. A nil gate refuses every
	// launch and every session cookie, which is the right answer for a
	// gateway assembled without one: the bearer key path is unaffected.
	LocalGate *localauth.Gate
	// IdentityAuth is the OAuth acquisition path, or nil when this
	// deployment configured no identity provider. The identity routes stay
	// mounted either way and refuse with the operator's answer when nil.
	IdentityAuth controllers.IdentityAuthenticator
	// Identity holds the durable people plane: users, teams, memberships,
	// and account grants. Zero repositories — no identity provider configured —
	// degrade the members and teams endpoints to 503, loudly, so the
	// console reads "not configured" rather than "nobody is here".
	Identity identity.Repositories
	// Directory applies SCIM provisioning to the people plane, or nil when
	// no identity provider is configured. The SCIM routes then answer 503.
	Directory *identity.Directory
	// SCIMBaseURL is the absolute SCIM base, such as
	// https://gw.example.com/scim/v2. Discovery documents and locations name it.
	SCIMBaseURL string
	// Telemetry serves the Prometheus scrape and counts budget refusals. A
	// nil surface removes the /metrics route and observes nothing, which is
	// what a deployment that turned metrics off gets.
	Telemetry *telemetry.Metrics

	// Tracing starts the request span and hands the tracer to the routing and
	// execution seams. A nil tracer disables tracing without a guard anywhere
	// else.
	Tracing *telemetry.Tracing

	// Audit records admin mutations and serves the trail back. A nil trail
	// records nothing and degrades the audit listing to 503, loudly.
	Audit controllers.AuditTrail

	// Events pushes budget and key lifecycle events to the configured
	// webhook endpoints. A nil emitter pushes nothing, which is the
	// deployment with no endpoint configured.
	Events controllers.EventEmitter

	// Webhooks reports the delivery state of that surface for the admin
	// summary. A nil reporter reads as webhooks off.
	Webhooks controllers.WebhookReporter

	// Deployment is what the admin surface states about the configured
	// storage, telemetry, guardrail, and retention settings.
	Deployment controllers.Deployment
}

// New creates an HTTP adapter from ready application dependencies.
func New(config *Config, dependencies Dependencies) (*Server, error) {
	if config == nil {
		return nil, ErrConfigRequired
	}
	if config.TLSCertificate != nil && (len(config.TLSCertificate.Certificate) == 0 || config.TLSCertificate.PrivateKey == nil) {
		return nil, errors.New("server TLS requires a complete certificate and private key")
	}
	if dependencies.Service == nil {
		return nil, ErrServiceRequired
	}
	if dependencies.APIKeys == nil {
		return nil, ErrAPIKeysRequired
	}
	if dependencies.Accounts == nil {
		return nil, ErrAccountsRequired
	}
	if dependencies.ProviderKeys == nil {
		return nil, ErrProviderKeysRequired
	}
	if dependencies.RateLimits == nil {
		return nil, ErrRateLimitsRequired
	}
	if dependencies.ProviderOperations == nil {
		return nil, ErrProviderOperationsRequired
	}

	s := &Server{
		discoveryRegistry:  dependencies.DiscoveryRegistry,
		router:             chi.NewRouter(),
		cfg:                config,
		service:            dependencies.Service,
		apiKeys:            dependencies.APIKeys,
		accounts:           dependencies.Accounts,
		providerKeys:       dependencies.ProviderKeys,
		rateLimits:         dependencies.RateLimits,
		usage:              dependencies.Usage,
		providerOperations: dependencies.ProviderOperations,
		telemetry:          dependencies.Telemetry,
		tracing:            dependencies.Tracing,
		events:             dependencies.Events,
	}
	if teams := dependencies.Identity.Teams; teams != nil {
		s.teamBudgets = func(ctx context.Context, teamID string) (*limits.TeamBudget, error) {
			record, err := teams.GetByID(ctx, teamID)
			if err != nil {
				return nil, err
			}
			return record.Team.Budget, nil
		}
	}
	s.authPolicy = authmode.NewPolicy(authmode.Setting{
		Mode:   config.AuthMode,
		Source: config.AuthModeSource,
	})
	s.auth = NewAuthMiddleware(s.apiKeys, s.accounts)
	if dependencies.Authorization != nil {
		if dependencies.PermissionClock == nil {
			return nil, authorization.ErrUnavailable
		}
		s.auth.UseAuthorization(dependencies.Authorization, dependencies.PermissionClock)
	}
	s.auth.recoveryAdmission = dependencies.RecoveryAdmission
	s.auth.Govern(s.authPolicy, config.UnauthenticatedScopes)
	s.auth.AcceptSessions(dependencies.LocalGate)

	handlerConfig := controllers.Config{
		Readiness:           dependencies.Readiness,
		AuthorizationStatus: dependencies.AuthorizationStatus,
		Service:             s.service,
		ProviderKeys:        s.providerKeys,
		APIKeys:             s.apiKeys,
		Accounts:            s.accounts,
		Usage:               dependencies.Usage,
		ProviderOperations:  s.providerOperations,
		Catalog:             dependencies.Catalog,
		Configuration:       dependencies.Configuration,
		DiscoveryRegistry:   dependencies.DiscoveryRegistry,
		DiscoveryViewer:     s.auth.discoveryViewer,
		Presets:             dependencies.Presets,
		Templates:           dependencies.Templates,
		Files:               dependencies.Files,
		Jobs:                dependencies.Jobs,
		Batches:             dependencies.Batches,
		BatchGovernor:       s.batchGovernor(),
		FileUploadBound:     config.MaxFileUploadSize,
		FileBackend:         dependencies.FileBackend,
		ServiceName:         "starport",
		Build:               config.Build,
		Deployment:          dependencies.Deployment,
		Webhooks:            dependencies.Webhooks,
		AuthPolicy:          s.authPolicy,
		AuthModeStore:       config.AuthModeStore,
		AuthModeBindHost:    config.Host,
		AllowRemoteNoAuth:   config.AllowRemoteNoAuth,
		Console:             dependencies.Console,
		LocalGate:           dependencies.LocalGate,
		IdentityAuth:        dependencies.IdentityAuth,
		Identity:            dependencies.Identity,
		Directory:           dependencies.Directory,
		SCIMBaseURL:         dependencies.SCIMBaseURL,
		Audit:               dependencies.Audit,
		Events:              dependencies.Events,
	}
	s.controllers = controllers.NewControllers(handlerConfig)

	// Register routes
	s.registerRoutes(s.router)

	// Create HTTP server
	s.httpServer = &http.Server{
		Addr:           net.JoinHostPort(config.Host, strconv.Itoa(config.Port)),
		Handler:        s.router,
		ReadTimeout:    config.ReadTimeout,
		WriteTimeout:   config.WriteTimeout,
		IdleTimeout:    config.IdleTimeout,
		MaxHeaderBytes: config.MaxHeaderBytes,
	}
	if config.TLSCertificate != nil {
		s.httpServer.TLSConfig = &tls.Config{Certificates: []tls.Certificate{*config.TLSCertificate}, MinVersion: tls.VersionTLS12}
	}

	return s, nil
}

// Middleware methods that routes.go expects

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return s.auth.RequireAPIKey(next)
}

func (s *Server) requireAccountAccess(next http.Handler) http.Handler {
	return s.auth.RequireAccountAccess(next)
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return s.auth.RequireAdmin(next)
}

func (s *Server) requireAdminRead(next http.Handler) http.Handler {
	return s.auth.RequireAdminRead(next)
}

// requireSwitchAccess guards the authentication switch.
//
// It is the admin scope whenever there is a key to hold. When authentication
// is disabled there is none: the gateway resolves every request to the
// anonymous key, which holds no admin scope on purpose, so requiring one
// would make the switch a one-way door — an operator could open the gateway
// and never close it again without editing configuration and restarting.
//
// What remains in that state is the controller's own guard, which is stricter
// than the admin scope in the direction that matters: the request has to come
// from this machine. So an open gateway can be locked from the machine that
// runs it, and cannot be opened further from anywhere else.
func (s *Server) requireSwitchAccess(next http.Handler) http.Handler {
	guarded := s.requireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authPolicy.Disabled() {
			next.ServeHTTP(w, r)
			return
		}
		guarded.ServeHTTP(w, r)
	})
}

func (s *Server) requireAnyScope(scopes ...string) func(http.Handler) http.Handler {
	return s.auth.RequireAnyScope(scopes...)
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeProtocolError(w, r, http.StatusNotFound, "not_found_error", "The requested endpoint does not exist")
}

func (s *Server) handleMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	writeProtocolError(w, r, http.StatusMethodNotAllowed, "invalid_request_error", "Method not allowed")
}

// Scheme returns https when the server terminates TLS, and http otherwise.
func (s *Server) Scheme() string {
	if s.httpServer.TLSConfig != nil {
		return "https"
	}
	return "http"
}

// Bind holds the listen address before anything serves and returns the bound
// address. It serves Config.Listener when the caller bound one. A second call
// returns the same address. A port that another process holds fails with an
// *endpoint.BusyError.
func (s *Server) Bind() (net.Addr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindLocked()
}

func (s *Server) bindLocked() (net.Addr, error) {
	if s.closed {
		return nil, errServerClosed
	}
	if s.listener == nil {
		if s.cfg.Listener != nil {
			s.listener = s.cfg.Listener
		} else {
			// Binding does not block, so no caller context bounds it.
			listener, err := endpoint.Listen(context.Background(), s.cfg.Host, s.cfg.Port)
			if err != nil {
				return nil, err
			}
			s.listener = listener
		}
	}
	return s.listener.Addr(), nil
}

// Serve serves the bound listener until Shutdown. It binds first when no Bind
// call came before it. Shutdown returns nil from Serve.
func (s *Server) Serve() error {
	s.mu.Lock()
	address, err := s.bindLocked()
	if err == nil && s.served {
		err = errors.New("HTTP server is already serving")
	}
	listener := s.listener
	if err == nil {
		s.served = true
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}

	scheme := s.Scheme()
	port := endpoint.Port(address)
	log.Info().
		Str("scheme", scheme).
		Int("port", port).
		Str("host", s.cfg.Host).
		Str("auth_mode", string(s.authPolicy.Current().Mode)).
		Str("auth_mode_source", string(s.authPolicy.Current().Source)).
		Msg("starting HTTP server")

	if s.controllers.Console != nil {
		host := s.cfg.Host
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "localhost"
		}
		log.Info().
			Str("url", scheme+"://"+net.JoinHostPort(host, strconv.Itoa(port))).
			Msg("console ready")
	}

	if s.httpServer.TLSConfig != nil {
		err = s.httpServer.ServeTLS(listener, "", "")
	} else {
		err = s.httpServer.Serve(listener)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("failed to serve: %w", err)
	}

	return nil
}

// Close releases a listener that Bind holds and Serve never received. After
// Serve starts, the HTTP server owns the listener and Shutdown releases it.
// Close is idempotent, and a closed server does not bind again.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.listener == nil || s.served {
		return nil
	}
	if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("release the HTTP listener: %w", err)
	}
	return nil
}

// Shutdown gracefully shuts down the server
func (s *Server) Shutdown(ctx context.Context) error {
	log.Info().Msg("shutting down HTTP server")

	shutdownCtx, cancel := context.WithTimeout(ctx, s.cfg.ShutdownTimeout)
	defer cancel()

	if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("failed to shutdown server: %w", err)
	}

	return nil
}

// Router returns the chi router (useful for testing)
func (s *Server) Router() http.Handler {
	return s.router
}
