package config

import (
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

	got := cfg.RuntimeAcquisition()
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
	got := cfg.RuntimeAcquisition().Roles
	require.Equal(t, identity.RoleMapping{
		AdminGroups:   []string{"platform-admins", "sre"},
		AuditorEmails: []string{"audit@example.com"},
	}, got)
	require.False(t, cfg.Enabled(), "a role mapping alone turns on no acquisition path")

	empty := IdentityConfig{Roles: RoleMappingConfig{AdminEmails: []string{"a@example.com", " "}}}
	require.ErrorIs(t, empty.RuntimeAcquisition().Roles.Validate(), identity.ErrInvalidRoleMapping)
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
