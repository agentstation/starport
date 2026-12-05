package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/authorization"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/ratelimit"
	"github.com/agentstation/starport/internal/server/requestctx"
)

// headerRateLimitScope names which holder set the limit the other rate-limit
// headers report, so an operator can tell an account cap from a key cap
// without reading the configuration back.
const headerRateLimitScope = "X-RateLimit-Scope"

// Console session meter. One console page load reads several admin
// resources, and an operator who moves through the console makes many page
// loads in a minute, so the deployment default for an API key (60 requests a
// minute) refuses an ordinary console session. A session therefore counts on
// its own meter, with ten times the deployment default and at least 600
// requests a minute. The meter applies only where the deployment default
// would: a request limit stored on the key or the account still binds.
const (
	consoleSessionDefaultMultiple   = 10
	consoleSessionRequestsPerMinute = 600
)

// Holder names for the refusal message. Each one names the meter that refused,
// so a caller can tell which limit to raise or which caller to slow down.
const (
	holderAccount           = "account"
	holderKey               = "key"
	holderDeploymentDefault = "deployment default key"
	holderConsoleSession    = "console session"
)

// requestMeter is one counter a request draws from: the rule it enforces, the
// counter it consumes, and the holder name the refusal message uses.
type requestMeter struct {
	rule    limits.RequestRule
	subject string
	holder  string
}

// scopedRateDecision is one meter's verdict and the holder that set it.
type scopedRateDecision struct {
	scope    limits.Scope
	holder   string
	decision ratelimit.Decision
}

// refusal is the 429 message. It names the meter that refused.
func (d scopedRateDecision) refusal() string {
	return "Rate limit exceeded: " + d.holder + " request limit"
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.rateLimits == nil {
			next.ServeHTTP(w, r)
			return
		}
		keyID, keyOK := requestctx.GetAPIKeyID(r.Context())
		accountID := requestctx.AccountIDOrDefault(r.Context())
		meters := s.requestMeters(r, accountID, keyID)
		if len(meters) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		if !keyOK || keyID == "" {
			writeProtocolError(w, r, http.StatusInternalServerError, "server_error", "Rate limit caller missing")
			return
		}
		binding, err := s.consumeMeters(r.Context(), meters, keyID)
		if err != nil {
			// A recovery fence that refused the counter write also withdrew
			// admission. Answer as the admission policy answers every later request.
			if s.admissionWithdrawn() {
				writeAuthorizationRefusal(w, r, authorization.ErrUnavailable)
				return
			}
			writeProtocolError(w, r, http.StatusInternalServerError, "server_error", "Rate limit error")
			return
		}

		binding.writeHeaders(w)
		if !binding.decision.Allowed {
			writeProtocolError(w, r, http.StatusTooManyRequests, "rate_limit_error", binding.refusal())
			return
		}

		next.ServeHTTP(w, r)
	})
}

// admissionWithdrawn reports whether recovery withdrew admission. A rate-limit
// store error after a withdrawal is the recovery fence, not a store fault.
func (s *Server) admissionWithdrawn() bool {
	return s.auth != nil && s.auth.recoveryAdmission != nil && s.auth.recoveryAdmission() != nil
}

// consumeRequestRules spends one request from each rule's meter and returns
// the verdict the caller reports. The SCIM surface meters through it.
func (s *Server) consumeRequestRules(ctx context.Context, rules []limits.RequestRule, accountID, keyID string) (scopedRateDecision, error) {
	meters := make([]requestMeter, 0, len(rules))
	for _, rule := range rules {
		meters = append(meters, requestMeter{
			rule:    rule,
			subject: rateLimitSubject(rule.Scope, accountID, keyID),
			holder:  string(rule.Scope),
		})
	}
	return s.consumeMeters(ctx, meters, keyID)
}

// consumeMeters spends one request from each meter and returns the verdict the
// caller reports. The /v1 and /api/v1 surfaces meter through it directly.
func (s *Server) consumeMeters(ctx context.Context, meters []requestMeter, keyID string) (scopedRateDecision, error) {
	// Rules arrive account-first and the loop stops at the first refusal,
	// so a request the account cap refuses never draws on the key's
	// allowance. The reverse order does spend an account token on a
	// request the key cap then refuses: the account meter is shared, and
	// holding its token back would need a two-phase reservation across
	// every meter for a case that costs one request of headroom.
	var binding scopedRateDecision
	var bound bool
	for _, meter := range meters {
		rule := meter.rule
		window := time.Duration(rule.Limit.WindowSeconds) * time.Second
		decision, err := s.rateLimits.Consume(ctx, meter.subject, rule.Limit.Limit, window)
		if err != nil {
			log.Error().Err(err).
				Str("api_key_id", keyID).
				Str("rate_limit_scope", string(rule.Scope)).
				Msg("failed to check rate limit")
			return scopedRateDecision{}, err
		}

		// The tightest meter is the one a client has to pace against, so
		// it owns the reported numbers. A refusal always reports itself.
		if !bound || !decision.Allowed || decision.Remaining < binding.decision.Remaining {
			binding = scopedRateDecision{scope: rule.Scope, holder: meter.holder, decision: decision}
			bound = true
		}
		if !decision.Allowed {
			break
		}
	}
	return binding, nil
}

// writeHeaders reports the binding meter, and the wait before a retry when
// the meter refused the request.
func (d scopedRateDecision) writeHeaders(w http.ResponseWriter) {
	writeRateLimitHeaders(w, d.decision.Limit, d.decision.Remaining, d.decision.ResetAt)
	w.Header().Set(headerRateLimitScope, string(d.scope))
	if !d.decision.Allowed {
		w.Header().Set("Retry-After", strconv.FormatInt(retryAfterSeconds(d.decision.ResetAt), 10))
	}
}

// requestMeters resolves the request-rate meters this request must satisfy.
// Both the account and the key travel in the request context from
// authentication, so neither read reaches storage on the hot path.
//
// A key with no request limit of its own takes the deployment default. A
// console session takes its own meter in that place instead (see
// consoleSessionRequestsPerMinute), so the console's reads do not draw on the
// allowance of the key the session runs as, and the key's API traffic does not
// draw on the console's.
func (s *Server) requestMeters(r *http.Request, accountID, keyID string) []requestMeter {
	var accountLimits, keyLimits *limits.Limits
	if record, ok := requestctx.GetAccountRecord(r.Context()); ok && record != nil {
		accountLimits = record.Limits
	}
	if apiKey, ok := requestctx.GetAPIKeyModel(r.Context()); ok && apiKey != nil {
		keyLimits = apiKey.Limits
	}
	_, _, console := requestctx.GetConsoleSession(r.Context())
	ownKeyLimit := keyLimits != nil && keyLimits.Requests != nil
	deployment := s.deploymentRequestLimit()
	if console && !ownKeyLimit && deployment != nil {
		deployment = consoleSessionRequestLimit(*deployment)
	}

	rules := limits.RequestRules(accountLimits, keyLimits, deployment)
	meters := make([]requestMeter, 0, len(rules))
	for _, rule := range rules {
		meter := requestMeter{
			rule:    rule,
			subject: rateLimitSubject(rule.Scope, accountID, keyID),
			holder:  holderAccount,
		}
		if rule.Scope != limits.ScopeAccount {
			switch {
			case ownKeyLimit:
				meter.holder = holderKey
			case console:
				meter.subject = "console_session:" + keyID
				meter.holder = holderConsoleSession
			default:
				meter.holder = holderDeploymentDefault
			}
		}
		meters = append(meters, meter)
	}
	return meters
}

// consoleSessionRequestLimit is the console session meter for a deployment
// default: ten times the default in the same window, and never less than
// consoleSessionRequestsPerMinute scaled to that window.
func consoleSessionRequestLimit(deployment limits.RequestLimit) *limits.RequestLimit {
	floor := (consoleSessionRequestsPerMinute*deployment.WindowSeconds + 59) / 60
	return &limits.RequestLimit{
		Limit:         max(deployment.Limit*consoleSessionDefaultMultiple, floor),
		WindowSeconds: deployment.WindowSeconds,
	}
}

// deploymentRequestLimit expresses the configured global window as a stored
// request limit, reporting nil when no global window applies. A window shorter
// than a second is not expressible as a stored limit, so it rounds up rather
// than truncating to an unlimited zero.
func (s *Server) deploymentRequestLimit() *limits.RequestLimit {
	if !s.rateLimitingEnabled() {
		return nil
	}
	seconds := int64(s.cfg.RateLimitWindow / time.Second)
	if s.cfg.RateLimitWindow%time.Second != 0 {
		seconds++
	}
	return &limits.RequestLimit{Limit: s.cfg.RateLimitRequestsPerWindow, WindowSeconds: seconds}
}

// rateLimitSubject names the counter one meter consumes from. The account
// subject is shared by every key the account holds; that sharing is what makes
// the account cap an account cap.
func rateLimitSubject(scope limits.Scope, accountID, keyID string) string {
	if scope == limits.ScopeAccount {
		return "account:" + accountID
	}
	return "api_key:" + keyID
}

func (s *Server) rateLimitingEnabled() bool {
	return s != nil &&
		s.cfg != nil &&
		s.cfg.EnableRateLimiting &&
		s.cfg.RateLimitRequestsPerWindow > 0 &&
		s.cfg.RateLimitWindow > 0 &&
		s.rateLimits != nil
}

func writeRateLimitHeaders(w http.ResponseWriter, limit, remaining int64, reset time.Time) {
	w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(limit, 10))
	w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
}

func retryAfterSeconds(reset time.Time) int64 {
	remaining := time.Until(reset)
	if remaining <= 0 {
		return 1
	}

	seconds := int64(remaining / time.Second)
	if remaining%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		return 1
	}
	return seconds
}
