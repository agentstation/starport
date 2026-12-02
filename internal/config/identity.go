package config

// This file holds the identity settings: the acquisition paths an operator
// turns on — per-provider OAuth applications, enterprise SSO through WorkOS,
// and a generic OpenID Connect issuer, in any combination. A deployment that sets none of this has no identity
// surface at all — the grant stays inert and the gateway behaves exactly as
// it does today.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/identity"
)

// IdentityConfig defines how people authenticate to the console through an
// external identity provider. CallbackBaseURL is the address every provider
// sends the browser back to — scheme and host, no path — and is shared by
// every acquisition path.
type IdentityConfig struct {
	CallbackBaseURL string               `env:"CALLBACK_BASE_URL" redact:"url"`
	OAuth           OAuthIdentityConfig  `env:",prefix=OAUTH_"`
	WorkOS          WorkOSIdentityConfig `env:",prefix=WORKOS_"`
	OIDC            OIDCIdentityConfig   `env:",prefix=OIDC_"`
	Roles           RoleMappingConfig    `env:",prefix=ROLES_"`
	SCIM            SCIMConfig           `env:",prefix=SCIM_"`
}

// DefaultSCIMRequestsPerMinute is the SCIM request limit for each token
// when the operator sets none.
const DefaultSCIMRequestsPerMinute = 600

// SCIMConfig bounds SCIM directory provisioning. RequestsPerMinute is the
// number of SCIM requests one SCIM token can make in a minute. Zero selects
// DefaultSCIMRequestsPerMinute. The limit applies whether or not
// ENABLE_RATE_LIMITING is on. A request limit set on the token itself
// replaces it.
type SCIMConfig struct {
	RequestsPerMinute int `env:"REQUESTS_PER_MINUTE,default=600"`
}

// ErrSCIMRequestLimit reports a negative SCIM request limit.
var ErrSCIMRequestLimit = errors.New("STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE must not be negative")

// Validate refuses a negative SCIM request limit.
func (c SCIMConfig) Validate() error {
	if c.RequestsPerMinute < 0 {
		return ErrSCIMRequestLimit
	}
	return nil
}

// RequestLimit returns the SCIM requests one token can make in a minute.
// Zero selects the default, so no configuration leaves SCIM unmetered.
func (c SCIMConfig) RequestLimit() int64 {
	if c.RequestsPerMinute == 0 {
		return DefaultSCIMRequestsPerMinute
	}
	return int64(c.RequestsPerMinute)
}

// OIDCIdentityConfig is a generic OpenID Connect issuer. Set the client
// secret directly or as a secret reference, not both.
type OIDCIdentityConfig struct {
	IssuerURL    string `env:"ISSUER_URL" redact:"url"`
	ClientID     string `env:"CLIENT_ID"`
	ClientSecret string `env:"CLIENT_SECRET" secret:"true"`
	// ClientSecretReference uses the backend:resource grammar of the
	// provider credential references.
	ClientSecretReference string `env:"CLIENT_SECRET_REFERENCE"`
	// ExtraScopes are requested after openid, email, and profile.
	ExtraScopes []string `env:"EXTRA_SCOPES"`
	GroupsClaim string   `env:"GROUPS_CLAIM,default=groups"`
	DisplayName string   `env:"DISPLAY_NAME"`
}

// on reports whether the operator supplied any OpenID Connect setting. The
// groups claim has a default, so it alone does not turn the path on.
func (c OIDCIdentityConfig) on() bool {
	return c.IssuerURL != "" || c.ClientID != "" || c.ClientSecret != "" ||
		c.ClientSecretReference != "" || len(c.ExtraScopes) > 0 || c.DisplayName != ""
}

// RoleMappingConfig maps identity-provider facts to the admin and auditor
// roles. Each setting is a comma-separated list. A group matches exactly as
// the provider spells it. An email matches without case, and only when the
// provider verified it. A person who matches nothing is a member.
type RoleMappingConfig struct {
	AdminGroups   []string `env:"ADMIN_GROUPS"`
	AdminEmails   []string `env:"ADMIN_EMAILS"`
	AuditorGroups []string `env:"AUDITOR_GROUPS"`
	AuditorEmails []string `env:"AUDITOR_EMAILS"`
}

// OAuthIdentityConfig names the OAuth applications an operator registered.
// Each provider is on when both halves of its application credential are
// set.
type OAuthIdentityConfig struct {
	Google OAuthApplicationConfig `env:",prefix=GOOGLE_"`
	GitHub OAuthApplicationConfig `env:",prefix=GITHUB_"`
}

// OAuthApplicationConfig is one registered OAuth application's credential
// pair.
type OAuthApplicationConfig struct {
	ClientID     string `env:"CLIENT_ID"`
	ClientSecret string `env:"CLIENT_SECRET" secret:"true"`
}

// WorkOSIdentityConfig is the enterprise SSO broker's settings. APIKey and
// ClientID come from the WorkOS dashboard; Organization or Connection names
// which enterprise directory people arrive from.
type WorkOSIdentityConfig struct {
	APIKey       string `env:"API_KEY" secret:"true"`
	ClientID     string `env:"CLIENT_ID"`
	Organization string `env:"ORGANIZATION"`
	Connection   string `env:"CONNECTION"`
}

// on reports whether the operator supplied this application at all.
func (c OAuthApplicationConfig) on() bool {
	return c.ClientID != "" || c.ClientSecret != ""
}

// on reports whether the operator supplied any WorkOS setting at all.
func (c WorkOSIdentityConfig) on() bool {
	return c.APIKey != "" || c.ClientID != "" || c.Organization != "" || c.Connection != ""
}

// Enabled reports whether any OAuth provider is configured.
func (c OAuthIdentityConfig) Enabled() bool {
	return c.Google.on() || c.GitHub.on()
}

// Enabled reports whether any acquisition path is configured.
func (c IdentityConfig) Enabled() bool {
	return c.OAuth.Enabled() || c.WorkOS.on() || c.OIDC.on()
}

// ErrOIDCSecretTwice reports an OpenID Connect client secret set both
// directly and as a reference.
var ErrOIDCSecretTwice = errors.New(
	"set STARPORT_IDENTITY_OIDC_CLIENT_SECRET or STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE, not both")

// IdentityAcquisition projects the identity settings and binds the OpenID
// Connect secret reference to the credential resolver. It reaches no secret
// store; the identity path reads the reference when it first becomes ready.
func (c *Config) IdentityAcquisition() (identity.AcquisitionConfig, error) {
	acquisition := c.Identity.runtimeAcquisition()
	reference := strings.TrimSpace(c.Identity.OIDC.ClientSecretReference)
	if reference == "" {
		return acquisition, nil
	}
	if c.Identity.OIDC.ClientSecret != "" {
		return identity.AcquisitionConfig{}, ErrOIDCSecretTwice
	}
	parsed, err := credentials.ParseReference(reference)
	if err != nil {
		return identity.AcquisitionConfig{}, fmt.Errorf("STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE: %w", err)
	}
	resolver := c.providerCredentialResolver()
	acquisition.OIDC.ClientSecretSource = func(ctx context.Context) (string, error) {
		return resolver.ResolveReference(ctx, parsed)
	}
	return acquisition, nil
}

// runtimeAcquisition projects the operator's settings into the identity
// contract. A half-configured path is passed through rather than dropped, so
// the acquisition path can refuse it with a named error instead of this
// projection silently turning it off.
func (c IdentityConfig) runtimeAcquisition() identity.AcquisitionConfig {
	cfg := identity.AcquisitionConfig{
		CallbackBaseURL: c.CallbackBaseURL,
		WorkOS: identity.WorkOSConfig{
			APIKey:       c.WorkOS.APIKey,
			ClientID:     c.WorkOS.ClientID,
			Organization: c.WorkOS.Organization,
			Connection:   c.WorkOS.Connection,
		},
		OIDC: identity.OIDCConfig{
			IssuerURL:    strings.TrimSpace(c.OIDC.IssuerURL),
			ClientID:     strings.TrimSpace(c.OIDC.ClientID),
			ClientSecret: c.OIDC.ClientSecret,
			ExtraScopes:  trimmedEntries(c.OIDC.ExtraScopes),
			GroupsClaim:  c.OIDC.GroupsClaim,
			DisplayName:  strings.TrimSpace(c.OIDC.DisplayName),
		},
		Roles: identity.RoleMapping{
			AdminGroups:   trimmedEntries(c.Roles.AdminGroups),
			AdminEmails:   trimmedEntries(c.Roles.AdminEmails),
			AuditorGroups: trimmedEntries(c.Roles.AuditorGroups),
			AuditorEmails: trimmedEntries(c.Roles.AuditorEmails),
		},
	}
	for name, application := range map[string]OAuthApplicationConfig{
		"google": c.OAuth.Google,
		"github": c.OAuth.GitHub,
	} {
		if application.on() {
			cfg.OAuthProviders = append(cfg.OAuthProviders, identity.OAuthProvider{
				Name:         name,
				ClientID:     application.ClientID,
				ClientSecret: application.ClientSecret,
			})
		}
	}
	return cfg
}

// trimmedEntries removes the spaces around each entry of a comma-separated
// list. An entry left empty stays in the list, so the mapping refuses it at
// startup instead of this projection dropping a mistyped rule.
func trimmedEntries(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	trimmed := make([]string, len(values))
	for i, value := range values {
		trimmed[i] = strings.TrimSpace(value)
	}
	return trimmed
}
