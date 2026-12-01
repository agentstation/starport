// Package scim owns the SCIM 2.0 wire protocol (RFC 7643 and RFC 7644) for
// directory provisioning: the resource and message documents, the error
// format, the filter subset, paging, versions, and PATCH. It knows nothing
// about how Starport stores people; internal/identity owns that, and the
// server maps one onto the other.
package scim

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ContentType is the SCIM media type. A request may also send
// application/json.
const ContentType = "application/scim+json"

// The schema URNs this server reads and writes.
const (
	SchemaUser                  = "urn:ietf:params:scim:schemas:core:2.0:User"
	SchemaGroup                 = "urn:ietf:params:scim:schemas:core:2.0:Group"
	SchemaListResponse          = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	SchemaError                 = "urn:ietf:params:scim:api:messages:2.0:Error"
	SchemaPatchOp               = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	SchemaServiceProviderConfig = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	SchemaResourceType          = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
	SchemaSchema                = "urn:ietf:params:scim:schemas:core:2.0:Schema"
)

// Bool is a SCIM boolean. Microsoft Entra ID sends "True" and "False" as
// strings, so both forms decode.
type Bool bool

// UnmarshalJSON reads a JSON boolean or a case-insensitive "true" or "false"
// string.
func (b *Bool) UnmarshalJSON(data []byte) error {
	var value bool
	if err := json.Unmarshal(data, &value); err == nil {
		*b = Bool(value)
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return fmt.Errorf("a SCIM boolean must be true or false")
	}
	parsed, err := strconv.ParseBool(strings.ToLower(text))
	if err != nil {
		return fmt.Errorf("a SCIM boolean must be true or false, not %q", text)
	}
	*b = Bool(parsed)
	return nil
}

// Meta is the resource metadata every returned resource carries.
type Meta struct {
	ResourceType string    `json:"resourceType"`
	Created      time.Time `json:"created"`
	LastModified time.Time `json:"lastModified"`
	Location     string    `json:"location"`
	Version      string    `json:"version"`
}

// Name is the structured name of a User.
type Name struct {
	Formatted  string `json:"formatted,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
}

// Email is one email address of a User.
type Email struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary Bool   `json:"primary,omitempty"`
}

// GroupRef is one group a User belongs to. It is read-only.
type GroupRef struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
}

// User is the SCIM User resource subset this server stores.
type User struct {
	Schemas     []string   `json:"schemas"`
	ID          string     `json:"id,omitempty"`
	ExternalID  string     `json:"externalId,omitempty"`
	UserName    string     `json:"userName"`
	Name        *Name      `json:"name,omitempty"`
	DisplayName string     `json:"displayName,omitempty"`
	Emails      []Email    `json:"emails,omitempty"`
	Active      *Bool      `json:"active,omitempty"`
	Groups      []GroupRef `json:"groups,omitempty"`
	Meta        *Meta      `json:"meta,omitempty"`
}

// PrimaryEmail returns the primary email, else the work email, else the
// first one.
func (u User) PrimaryEmail() string {
	for _, email := range u.Emails {
		if email.Primary {
			return email.Value
		}
	}
	for _, email := range u.Emails {
		if strings.EqualFold(email.Type, "work") {
			return email.Value
		}
	}
	if len(u.Emails) > 0 {
		return u.Emails[0].Value
	}
	return ""
}

// IsActive reads an absent active attribute as true, as RFC 7643 allows.
func (u User) IsActive() bool { return u.Active == nil || bool(*u.Active) }

// Member is one member of a Group.
type Member struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
}

// Group is the SCIM Group resource.
type Group struct {
	Schemas     []string `json:"schemas"`
	ID          string   `json:"id,omitempty"`
	ExternalID  string   `json:"externalId,omitempty"`
	DisplayName string   `json:"displayName"`
	Members     []Member `json:"members,omitempty"`
	Meta        *Meta    `json:"meta,omitempty"`
}

// MemberIDs returns the member values in order.
func (g Group) MemberIDs() []string {
	ids := make([]string, 0, len(g.Members))
	for _, member := range g.Members {
		ids = append(ids, member.Value)
	}
	return ids
}

// ListResponse is the query result message.
type ListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"`
}

// NewListResponse returns one page of resources out of total.
func NewListResponse(page Page, total int, resources []any) ListResponse {
	if resources == nil {
		resources = []any{}
	}
	return ListResponse{
		Schemas:      []string{SchemaListResponse},
		TotalResults: total,
		StartIndex:   page.StartIndex,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}
}

// ETag returns the weak entity tag of a stored revision.
func ETag(revision uint64) string { return `W/"` + strconv.FormatUint(revision, 10) + `"` }

// ParseIfMatch reads an If-Match header. An absent header or "*" returns
// zero, which matches any revision.
func ParseIfMatch(header string) (uint64, error) {
	header = strings.TrimSpace(header)
	if header == "" || header == "*" {
		return 0, nil
	}
	tag := strings.Trim(strings.TrimPrefix(header, "W/"), `"`)
	revision, err := strconv.ParseUint(tag, 10, 64)
	if err != nil || revision == 0 {
		return 0, &Problem{Status: http.StatusPreconditionFailed, Detail: "If-Match must name a version this server issued"}
	}
	return revision, nil
}

// Problem is a SCIM error. Type is the scimType, empty when the status
// alone explains the failure.
type Problem struct {
	Status int
	Type   string
	Detail string
}

// The scimType values RFC 7644 section 3.12 defines that this server uses.
const (
	TypeInvalidFilter = "invalidFilter"
	TypeInvalidSyntax = "invalidSyntax"
	TypeInvalidPath   = "invalidPath"
	TypeInvalidValue  = "invalidValue"
	TypeUniqueness    = "uniqueness"
	TypeMutability    = "mutability"
	TypeNoTarget      = "noTarget"
)

func (p *Problem) Error() string {
	if p.Type == "" {
		return fmt.Sprintf("scim %d: %s", p.Status, p.Detail)
	}
	return fmt.Sprintf("scim %d %s: %s", p.Status, p.Type, p.Detail)
}

// BadRequest returns a 400 problem of one scimType.
func BadRequest(scimType, detail string) *Problem {
	return &Problem{Status: http.StatusBadRequest, Type: scimType, Detail: detail}
}

// ErrorResponse is the SCIM error message. The status is a string on the
// wire.
type ErrorResponse struct {
	Schemas  []string `json:"schemas"`
	Status   string   `json:"status"`
	ScimType string   `json:"scimType,omitempty"`
	Detail   string   `json:"detail,omitempty"`
}

// Response returns the wire form of the problem.
func (p *Problem) Response() ErrorResponse {
	return ErrorResponse{
		Schemas:  []string{SchemaError},
		Status:   strconv.Itoa(p.Status),
		ScimType: p.Type,
		Detail:   p.Detail,
	}
}

// WriteJSON writes one SCIM message with the SCIM media type.
func WriteJSON(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(body)
}

// WriteProblem writes the SCIM error message of a problem.
func WriteProblem(w http.ResponseWriter, problem *Problem) error {
	if problem.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
	}
	return WriteJSON(w, problem.Status, problem.Response())
}
