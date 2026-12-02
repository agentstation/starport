package authorization

import (
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/identity"
)

// RoleScopes is the one place a role becomes scopes: a console session
// minted for an identity user carries RoleScopes of the user's effective
// role and nothing else. Member holds the account scopes. Auditor adds
// admin:read. Admin adds admin, the superset. A value that is not a defined
// role gets the member scopes, so an unknown role never reaches the admin
// plane.
func RoleScopes(role identity.Role) []string {
	scopes := apikey.DefaultAnonymousScopes()
	switch role {
	case identity.RoleAdmin:
		return append(scopes, apikey.ScopeAdmin)
	case identity.RoleAuditor:
		return append(scopes, apikey.ScopeAdminRead)
	default:
		return scopes
	}
}
