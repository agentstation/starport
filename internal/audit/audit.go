// Package audit owns the durable trail of admin mutations: the record, the
// actor vocabulary, and the retention window. Key creation, credential
// changes, and policy edits each leave one actor-attributed record here, so
// "who changed this and when" outlives the request that did it.
//
// A record never holds a credential value. It names the subject a mutation
// touched — a key ID, a provider, a preset name — and how the attempt ended,
// and nothing the store would have to protect.
//
// The trail is a hash chain. Each record stores its position, the hash of
// the record before it, and its own hash, so an edit, a deletion, or a
// reordering outside a recorded prune fails verification. It is
// tamper-evident, not tamper-proof: whoever owns the database can rewrite
// the whole chain, which only a copy of the hashes held elsewhere reveals.
package audit

import (
	"context"
	"strconv"
	"time"
)

// Actor prefixes. An actor is one string with a kind prefix, so the trail
// reads without a join: "key:ci-deployer", "console:local-token",
// "user:auth0|5f7c…".
const (
	// ActorKeyPrefix marks an actor authenticated by a gateway API key. The
	// suffix is the key's name, or its ID when the key has no name.
	ActorKeyPrefix = "key:"
	// ActorConsolePrefix marks a machine-local console session. The suffix is
	// the grant kind that minted it.
	ActorConsolePrefix = "console:"
	// ActorUserPrefix marks an identity-provider user. The suffix is the
	// subject the provider asserted.
	ActorUserPrefix = "user:"
	// ActorOperatorPrefix marks a command that an operator ran on a host.
	// The suffix is the operating system user that ran it.
	ActorOperatorPrefix = "operator:"
	// ActorAnonymous names a request that carried no identity at all, which
	// only a deployment with authentication disabled produces.
	ActorAnonymous = "anonymous"
)

// Outcomes. A record lands only when a mutation reached its store, so the
// outcome separates the write that took from the write the store refused.
const (
	// OutcomeOK reports the mutation succeeded.
	OutcomeOK = "ok"
	// OutcomeError reports the store refused or failed the mutation.
	OutcomeError = "error"
)

// Record is one admin mutation: when, who, what they did, what it touched,
// and how it ended.
type Record struct {
	// ID orders records and carries the paging cursor. The store assigns it;
	// a caller-provided value is ignored.
	ID int64 `json:"id"`
	// Time is when the mutation happened, in UTC.
	Time time.Time `json:"time"`
	// Actor is who asked, with its kind prefix.
	Actor string `json:"actor"`
	// Action names the mutation, as concept.verb: "key.create",
	// "auth_mode.update".
	Action string `json:"action"`
	// Subject is the identifier the mutation touched. Never a credential
	// value.
	Subject string `json:"subject"`
	// Outcome is OutcomeOK or OutcomeError.
	Outcome string `json:"outcome"`
	// RequestID is the gateway request that carried the mutation, so the
	// trail joins the usage listing and the request log. It is empty for a
	// write that reached the store without a request context.
	RequestID string `json:"request_id"`
	// SourceIP is the client address of the HTTP request that carried the
	// mutation, as the server's client-IP middleware resolved it.
	SourceIP string `json:"source_ip"`
	// UserAgent is the User-Agent header of that request, bounded to
	// MaxUserAgentBytes.
	UserAgent string `json:"user_agent"`
	// Seq is the record's position in the chain. The store assigns it.
	Seq int64 `json:"seq"`
	// PrevHash is the hash of the record at Seq-1, or of the anchor the
	// chain starts after. The store assigns it.
	PrevHash string `json:"prev_hash"`
	// Hash is the hex SHA-256 of the record's canonical encoding. The store
	// assigns it.
	Hash string `json:"hash"`
	// ChainVersion names the canonical encoding that Hash covers.
	ChainVersion int `json:"chain_version"`
}

// Source names where an HTTP mutation came from.
type Source struct {
	// IP is the client address the server trusts for the request.
	IP string
	// UserAgent is the request's User-Agent header.
	UserAgent string
}

type sourceKey struct{}

// WithSource attaches the request source to a context, so a record written
// under that context carries it.
func WithSource(ctx context.Context, source Source) context.Context {
	return context.WithValue(ctx, sourceKey{}, source)
}

// SourceFrom returns the request source a context carries, or the zero
// Source.
func SourceFrom(ctx context.Context) Source {
	source, _ := ctx.Value(sourceKey{}).(Source)
	return source
}

// EventData is the webhook payload of a committed record: every field, with
// the chain fields, as strings. The time keeps the stored RFC 3339 form.
func (r Record) EventData() map[string]string {
	return map[string]string{
		"id": strconv.FormatInt(r.ID, 10), "time": r.Time.UTC().Format(time.RFC3339Nano),
		"actor": r.Actor, "action": r.Action, "subject": r.Subject, "outcome": r.Outcome,
		"request_id": r.RequestID, "source_ip": r.SourceIP, "user_agent": r.UserAgent,
		"seq": strconv.FormatInt(r.Seq, 10), "prev_hash": r.PrevHash, "hash": r.Hash,
		"chain_version": strconv.Itoa(r.ChainVersion),
	}
}
