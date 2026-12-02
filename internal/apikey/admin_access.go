package apikey

// The deployment-admin scopes. ScopeAdmin is the superset: it reads and
// changes the whole admin plane. ScopeAdminRead reads the admin plane and
// changes nothing, which is what an auditor holds. Neither is in
// DefaultAnonymousScopes, so a gateway with authentication disabled gives
// neither to an unauthenticated caller unless the operator names it.
const (
	ScopeAdmin     = "admin"
	ScopeAdminRead = "admin:read"
)

// AdminAccess states how much of the admin plane a key reaches.
type AdminAccess string

const (
	// AdminAccessNone reaches no admin route.
	AdminAccessNone AdminAccess = "none"
	// AdminAccessRead reads the admin plane and changes nothing.
	AdminAccessRead AdminAccess = "read"
	// AdminAccessWrite reads and changes the admin plane.
	AdminAccessWrite AdminAccess = "write"
)

// AdminAccess reports the admin plane this key reaches. The admin scope
// wins over admin:read, so a key that holds both writes.
func (k APIKey) AdminAccess() AdminAccess {
	switch {
	case k.HasScope(ScopeAdmin):
		return AdminAccessWrite
	case k.HasScope(ScopeAdminRead):
		return AdminAccessRead
	default:
		return AdminAccessNone
	}
}
