package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/identity"
)

// TestIdentityEnabled pins when the identity seam exists at all: any half of
// any acquisition path turns it on, so a misconfiguration is refused loudly
// downstream instead of silently ignored here.
func TestIdentityEnabled(t *testing.T) {
	require.False(t, IdentityConfig{}.Enabled())
	require.True(t, IdentityConfig{OAuth: OAuthIdentityConfig{
		Google: OAuthApplicationConfig{ClientID: "id"},
	}}.Enabled())
	require.True(t, IdentityConfig{OAuth: OAuthIdentityConfig{
		GitHub: OAuthApplicationConfig{ClientSecret: "secret"},
	}}.Enabled())
	require.True(t, IdentityConfig{WorkOS: WorkOSIdentityConfig{
		APIKey: "sk_test",
	}}.Enabled())
	require.True(t, IdentityConfig{WorkOS: WorkOSIdentityConfig{
		Organization: "org_01H",
	}}.Enabled())
	require.True(t, IdentityConfig{OIDC: OIDCIdentityConfig{
		IssuerURL: "https://issuer.example.com",
	}}.Enabled())
	require.True(t, IdentityConfig{OIDC: OIDCIdentityConfig{
		ClientSecretReference: "env:OIDC_SECRET",
	}}.Enabled())
	require.False(t, IdentityConfig{OIDC: OIDCIdentityConfig{
		GroupsClaim: "groups",
	}}.Enabled(), "the default groups claim alone turns on no path")
}

// TestRuntimeAcquisitionProjectsProviders holds the projection: every
// configured acquisition path crosses into the identity contract,
// half-configured ones included.
func TestRuntimeAcquisitionProjectsProviders(t *testing.T) {
	cfg := IdentityConfig{
		CallbackBaseURL: "https://gateway.example.com",
		OAuth: OAuthIdentityConfig{
			Google: OAuthApplicationConfig{ClientID: "gid", ClientSecret: "gsecret"},
			GitHub: OAuthApplicationConfig{ClientID: "hid"},
		},
		WorkOS: WorkOSIdentityConfig{
			APIKey: "sk_test", ClientID: "client_01", Organization: "org_01H",
		},
	}

	got := cfg.runtimeAcquisition()
	require.Equal(t, "https://gateway.example.com", got.CallbackBaseURL)
	require.ElementsMatch(t, []identity.OAuthProvider{
		{Name: "google", ClientID: "gid", ClientSecret: "gsecret"},
		{Name: "github", ClientID: "hid"},
	}, got.OAuthProviders)
	require.Equal(t, identity.WorkOSConfig{
		APIKey: "sk_test", ClientID: "client_01", Organization: "org_01H",
	}, got.WorkOS)
}

// TestRuntimeAcquisitionProjectsRoles holds the role mapping projection: the
// spaces around each list entry are removed, and an empty entry stays so
// the identity contract refuses it at startup.
func TestRuntimeAcquisitionProjectsRoles(t *testing.T) {
	cfg := IdentityConfig{Roles: RoleMappingConfig{
		AdminGroups:   []string{"platform-admins", " sre "},
		AuditorEmails: []string{" audit@example.com"},
	}}
	got := cfg.runtimeAcquisition().Roles
	require.Equal(t, identity.RoleMapping{
		AdminGroups:   []string{"platform-admins", "sre"},
		AuditorEmails: []string{"audit@example.com"},
	}, got)
	require.False(t, cfg.Enabled(), "a role mapping alone turns on no acquisition path")

	empty := IdentityConfig{Roles: RoleMappingConfig{AdminEmails: []string{"a@example.com", " "}}}
	require.ErrorIs(t, empty.runtimeAcquisition().Roles.Validate(), identity.ErrInvalidRoleMapping)
}

// TestRuntimeAcquisitionProjectsOIDC holds the OpenID Connect projection:
// the spaces around each value are removed, and the groups claim passes
// through as set.
func TestRuntimeAcquisitionProjectsOIDC(t *testing.T) {
	cfg := IdentityConfig{OIDC: OIDCIdentityConfig{
		IssuerURL:    " https://issuer.example.com/realms/staff ",
		ClientID:     " starport ",
		ClientSecret: "secret",
		ExtraScopes:  []string{" groups ", "offline_access"},
		GroupsClaim:  "roles",
		DisplayName:  " Staff SSO ",
	}}
	got := cfg.runtimeAcquisition().OIDC
	require.Equal(t, "https://issuer.example.com/realms/staff", got.IssuerURL)
	require.Equal(t, "starport", got.ClientID)
	require.Equal(t, "secret", got.ClientSecret)
	require.Equal(t, []string{"groups", "offline_access"}, got.ExtraScopes)
	require.Equal(t, "roles", got.GroupsClaim)
	require.Equal(t, "Staff SSO", got.DisplayName)
	require.Nil(t, got.ClientSecretSource)
}

// TestIdentityAcquisitionBindsTheSecretReference holds the reference path:
// the reference becomes a source the identity path reads later, and a
// conflict or a bad reference is refused with the variable name.
func TestIdentityAcquisitionBindsTheSecretReference(t *testing.T) {
	secretFile := filepath.Join(t.TempDir(), "oidc-secret")
	require.NoError(t, os.WriteFile(secretFile, []byte("from-file"), 0o600))

	cfg := &Config{Identity: IdentityConfig{
		CallbackBaseURL: "https://gateway.example.com",
		OIDC: OIDCIdentityConfig{
			IssuerURL: "https://issuer.example.com", ClientID: "starport",
			ClientSecretReference: "file:" + secretFile,
		},
	}}
	got, err := cfg.IdentityAcquisition()
	require.NoError(t, err)
	require.NoError(t, got.Validate())
	require.Empty(t, got.OIDC.ClientSecret)
	require.NotNil(t, got.OIDC.ClientSecretSource)
	secret, err := got.OIDC.ClientSecretSource(context.Background())
	require.NoError(t, err)
	require.Equal(t, "from-file", secret)

	cfg.Identity.OIDC.ClientSecret = "direct"
	_, err = cfg.IdentityAcquisition()
	require.ErrorIs(t, err, ErrOIDCSecretTwice)

	cfg.Identity.OIDC.ClientSecret = ""
	cfg.Identity.OIDC.ClientSecretReference = "no-colon"
	_, err = cfg.IdentityAcquisition()
	require.ErrorContains(t, err, "STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE")

	direct := &Config{Identity: IdentityConfig{OIDC: OIDCIdentityConfig{ClientSecret: "direct"}}}
	got, err = direct.IdentityAcquisition()
	require.NoError(t, err)
	require.Equal(t, "direct", got.OIDC.ClientSecret)
	require.Nil(t, got.OIDC.ClientSecretSource)
}

// TestSCIMRequestLimit pins the SCIM request limit: a safe default when the
// operator sets nothing or zero, the operator's value when set, and a
// refusal of a negative value. No configuration leaves SCIM unmetered.
func TestSCIMRequestLimit(t *testing.T) {
	load := func(values map[string]string) (*Config, error) {
		return NewLoader().WithPaths(PathsForConfigDir(t.TempDir())).WithEnvFiles().WithEnvironment(values).Load(t.Context())
	}
	cfg, err := load(map[string]string{})
	require.NoError(t, err)
	require.Equal(t, DefaultSCIMRequestsPerMinute, cfg.Identity.SCIM.RequestsPerMinute)
	require.EqualValues(t, DefaultSCIMRequestsPerMinute, cfg.Identity.SCIM.RequestLimit())

	cfg, err = load(map[string]string{"STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE": "30"})
	require.NoError(t, err)
	require.EqualValues(t, 30, cfg.Identity.SCIM.RequestLimit())

	cfg, err = load(map[string]string{"STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE": "0"})
	require.NoError(t, err)
	require.EqualValues(t, DefaultSCIMRequestsPerMinute, cfg.Identity.SCIM.RequestLimit())
	require.EqualValues(t, DefaultSCIMRequestsPerMinute, SCIMConfig{}.RequestLimit(), "a hand-built configuration is metered")

	_, err = load(map[string]string{"STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE": "-1"})
	require.ErrorIs(t, err, ErrSCIMRequestLimit)
}
