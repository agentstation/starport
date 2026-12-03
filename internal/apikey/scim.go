package apikey

import (
	"context"
	"errors"
	"slices"
)

// ScopeSCIM is the directory provisioning scope. A key that holds it holds
// no other scope, and no other scope grants it, the "*" wildcard included.
const ScopeSCIM = "scim"

var (
	// ErrSCIMScopeAlone reports a key that holds the scim scope beside
	// another scope.
	ErrSCIMScopeAlone = errors.New("the scim scope must be the only scope on a key")
	// ErrSCIMScopeReserved reports a generic key write that adds or removes
	// the scim scope. Only the SCIM token endpoint issues it.
	ErrSCIMScopeReserved = errors.New("the scim scope is issued only through the SCIM token endpoint")
)

// IsSCIM reports whether this key is a directory provisioning token.
func (k APIKey) IsSCIM() bool { return slices.Contains(k.Scopes, ScopeSCIM) }

func (k APIKey) validateSCIM() error {
	if k.IsSCIM() && len(k.Scopes) != 1 {
		return ErrSCIMScopeAlone
	}
	return nil
}

// IssueSCIM creates a directory provisioning token for the canonical
// account and returns its plaintext credential once.
func (i *Issuer) IssueSCIM(ctx context.Context, name string) (IssueResult, error) {
	if i == nil || i.repository == nil {
		return IssueResult{}, ErrIssuerRequired
	}
	return i.issue(ctx, IssueRequest{Name: name, Scopes: []string{ScopeSCIM}}, i.repository.Create)
}

func refuseSCIM(request IssueRequest) error {
	if slices.Contains(request.Scopes, ScopeSCIM) {
		return ErrSCIMScopeReserved
	}
	return nil
}
