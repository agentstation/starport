package apikey

import "slices"

// AnonymousKeyID names the API key of a request that carried no gateway API
// key. It is not a key: nothing issues it, nothing stores it, and no hash
// matches it. It exists because every path behind authentication still needs
// one name to meter, to attribute usage to, and to log, and a gateway running
// with authentication disabled has no issued key to supply one.
const AnonymousKeyID = "anonymous"

// DefaultAnonymousScopes are the scopes an unauthenticated request holds when
// the operator disabled authentication.
//
// The set is every account scope and never "admin". Disabling authentication
// says the port is trusted, not that every caller is the operator: the admin
// plane creates keys, applies deployment-wide provider credentials, and
// deletes accounts, and none of that should follow from opening inference.
//
// The set is a policy and not a mirror of the route table. A scope added to a
// route and not added here refuses an unauthenticated caller, which is the
// direction a default should fail in.
func DefaultAnonymousScopes() []string {
	return []string{
		"chat:write",
		"embeddings:write",
		"rerank:write",
		"moderations:write",
		"images:write",
		"audio:write",
		"videos:write",
		"batches:write",
		"files:read",
		"files:write",
		"models:read",
		"activity:read",
		"presets:write",
		"provider_keys:read",
		"provider_keys:write",
	}
}

// Anonymous returns the API key an unauthenticated request runs as. It names
// no account, so it resolves to the canonical account through the same rule
// every issued key uses, and it is active and unexpiring because there is
// nothing to revoke: an operator revokes it by requiring authentication again.
//
// An empty scope list yields DefaultAnonymousScopes. A caller that wants an
// unauthenticated request to hold nothing has to say so with a scope that
// grants nothing, not with silence. The scim scope is dropped: only an
// issued SCIM token holds it.
func Anonymous(scopes []string) APIKey {
	granted := scopes
	if len(granted) == 0 {
		granted = DefaultAnonymousScopes()
	}
	granted = slices.DeleteFunc(slices.Clone(granted), func(scope string) bool { return scope == ScopeSCIM })
	return APIKey{
		ID:     AnonymousKeyID,
		Name:   AnonymousKeyID,
		Scopes: granted,
		Active: true,
	}
}
