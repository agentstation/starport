package scim

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func requireProblem(t *testing.T, err error, status int, scimType string) {
	t.Helper()
	var problem *Problem
	require.True(t, errors.As(err, &problem), "error %v is not a SCIM problem", err)
	require.Equal(t, status, problem.Status)
	require.Equal(t, scimType, problem.Type)
}

func TestParseFilter(t *testing.T) {
	for _, tc := range []struct {
		expression string
		want       Filter
	}{
		{``, Filter{}},
		{`userName eq "ada@example.com"`, Filter{Attribute: "userName", Value: "ada@example.com"}},
		{`USERNAME EQ "Ada@Example.com"`, Filter{Attribute: "userName", Value: "Ada@Example.com"}},
		{`  externalId  eq   "00u1"  `, Filter{Attribute: "externalId", Value: "00u1"}},
		{`userName eq "quote \" inside"`, Filter{Attribute: "userName", Value: `quote " inside`}},
	} {
		got, err := ParseFilter(tc.expression, "userName", "externalId")
		require.NoError(t, err, tc.expression)
		require.Equal(t, tc.want, got, tc.expression)
	}
	for _, expression := range []string{
		`userName`,
		`userName ne "x"`,
		`userName co "x"`,
		`userName sw "x"`,
		`userName pr`,
		`userName eq "x" and active eq true`,
		`userName eq x`,
		`userName eq "x" or userName eq "y"`,
		`displayName eq "x"`,
		`emails[type eq "work"].value eq "x"`,
		`active eq true`,
	} {
		_, err := ParseFilter(expression, "userName", "externalId")
		requireProblem(t, err, http.StatusBadRequest, TypeInvalidFilter)
	}
}

func TestParsePage(t *testing.T) {
	page, err := ParsePage("", "", 100)
	require.NoError(t, err)
	require.Equal(t, Page{StartIndex: 1, Count: 100}, page)
	page, err = ParsePage("0", "-3", 100)
	require.NoError(t, err)
	require.Equal(t, Page{StartIndex: 1, Count: 0}, page)
	page, err = ParsePage("3", "500", 100)
	require.NoError(t, err)
	require.Equal(t, Page{StartIndex: 3, Count: 100}, page)
	from, to := Page{StartIndex: 2, Count: 2}.Slice(5)
	require.Equal(t, []int{1, 3}, []int{from, to})
	from, to = Page{StartIndex: 9, Count: 2}.Slice(5)
	require.Equal(t, []int{5, 5}, []int{from, to})
	_, err = ParsePage("one", "", 100)
	requireProblem(t, err, http.StatusBadRequest, TypeInvalidValue)
}

func TestETag(t *testing.T) {
	require.Equal(t, `W/"7"`, ETag(7))
	for header, want := range map[string]uint64{``: 0, `*`: 0, `W/"7"`: 7, `"7"`: 7} {
		got, err := ParseIfMatch(header)
		require.NoError(t, err, header)
		require.Equal(t, want, got, header)
	}
	_, err := ParseIfMatch(`W/"abc"`)
	requireProblem(t, err, http.StatusPreconditionFailed, "")
}

func TestErrorResponse(t *testing.T) {
	data, err := json.Marshal(BadRequest(TypeInvalidFilter, "bad").Response())
	require.NoError(t, err)
	require.JSONEq(t, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:Error"],"status":"400","scimType":"invalidFilter","detail":"bad"}`, string(data))
}

func TestUserDecodesBothBooleanForms(t *testing.T) {
	var user User
	require.NoError(t, json.Unmarshal([]byte(`{"userName":"a","active":"False","emails":[{"value":"a@x","primary":"true"}]}`), &user))
	require.False(t, user.IsActive())
	require.Equal(t, "a@x", user.PrimaryEmail())
	require.NoError(t, json.Unmarshal([]byte(`{"userName":"a","active":true}`), &user))
	require.True(t, user.IsActive())
	require.Error(t, json.Unmarshal([]byte(`{"active":"maybe"}`), &user))
}

func patch(t *testing.T, body string) PatchRequest {
	t.Helper()
	var request PatchRequest
	require.NoError(t, json.Unmarshal([]byte(body), &request))
	return request
}

func TestPatchUser(t *testing.T) {
	active := Bool(true)
	user := User{UserName: "ada@example.com", Active: &active}

	// Okta deactivates with a path-less replace.
	require.NoError(t, patch(t, `{"Operations":[{"op":"replace","value":{"active":false}}]}`).ApplyToUser(&user))
	require.False(t, user.IsActive())

	// Microsoft Entra ID sends capitalized ops, string booleans, and filter paths.
	require.NoError(t, patch(t, `{"Operations":[
		{"op":"Replace","path":"active","value":"True"},
		{"op":"Add","path":"emails[type eq \"work\"].value","value":"ada@work.example.com"},
		{"op":"Replace","path":"name.givenName","value":"Ada"},
		{"op":"Replace","path":"displayName","value":"Ada L"},
		{"op":"Add","path":"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department","value":"R&D"}
	]}`).ApplyToUser(&user))
	require.True(t, user.IsActive())
	require.Equal(t, "ada@work.example.com", user.PrimaryEmail())
	require.Equal(t, "Ada", user.Name.GivenName)
	require.Equal(t, "Ada L", user.DisplayName)

	require.NoError(t, patch(t, `{"Operations":[{"op":"replace","path":"emails[type eq \"work\"].value","value":"new@work.example.com"},{"op":"remove","path":"displayName"}]}`).ApplyToUser(&user))
	require.Equal(t, []Email{{Value: "new@work.example.com", Type: "work", Primary: true}}, user.Emails)
	require.Empty(t, user.DisplayName)

	requireProblem(t, patch(t, `{"Operations":[{"op":"move","path":"active","value":true}]}`).ApplyToUser(&user), http.StatusBadRequest, TypeInvalidSyntax)
	requireProblem(t, patch(t, `{"Operations":[{"op":"remove","path":"active"}]}`).ApplyToUser(&user), http.StatusBadRequest, TypeMutability)
	requireProblem(t, patch(t, `{"Operations":[{"op":"replace","path":"active","value":"maybe"}]}`).ApplyToUser(&user), http.StatusBadRequest, TypeInvalidValue)
	requireProblem(t, patch(t, `{"Operations":[{"op":"remove"}]}`).ApplyToUser(&user), http.StatusBadRequest, TypeNoTarget)
}

func TestPatchGroup(t *testing.T) {
	group := Group{DisplayName: "Engineering", Members: []Member{{Value: "a"}}}
	require.NoError(t, patch(t, `{"Operations":[{"op":"add","path":"members","value":[{"value":"b"},{"value":"a"}]}]}`).ApplyToGroup(&group))
	require.Equal(t, []string{"a", "b"}, group.MemberIDs())

	// Okta removes one member by a filter path.
	require.NoError(t, patch(t, `{"Operations":[{"op":"remove","path":"members[value eq \"a\"]"}]}`).ApplyToGroup(&group))
	require.Equal(t, []string{"b"}, group.MemberIDs())

	// Microsoft Entra ID removes by value list.
	require.NoError(t, patch(t, `{"Operations":[{"op":"Add","path":"members","value":[{"value":"c"}]},{"op":"Remove","path":"members","value":[{"value":"b"}]}]}`).ApplyToGroup(&group))
	require.Equal(t, []string{"c"}, group.MemberIDs())

	// Okta renames with a path-less replace that also names the id.
	require.NoError(t, patch(t, `{"Operations":[{"op":"replace","value":{"id":"g1","displayName":"Platform"}}]}`).ApplyToGroup(&group))
	require.Equal(t, "Platform", group.DisplayName)

	require.NoError(t, patch(t, `{"Operations":[{"op":"replace","path":"members","value":[{"value":"d"},{"value":"e"}]}]}`).ApplyToGroup(&group))
	require.Equal(t, []string{"d", "e"}, group.MemberIDs())
	require.NoError(t, patch(t, `{"Operations":[{"op":"remove","path":"members"}]}`).ApplyToGroup(&group))
	require.Empty(t, group.MemberIDs())

	requireProblem(t, patch(t, `{"Operations":[{"op":"add","path":"members[value eq \"a\"]","value":[]}]}`).ApplyToGroup(&group), http.StatusBadRequest, TypeInvalidPath)
	requireProblem(t, patch(t, `{"Operations":[{"op":"remove","path":"displayName"}]}`).ApplyToGroup(&group), http.StatusBadRequest, TypeMutability)
}

func TestDiscoveryDocuments(t *testing.T) {
	config := ServiceProviderConfig("https://gw.example.com/scim/v2", 200)
	require.True(t, config.Patch.Supported)
	require.True(t, config.Filter.Supported)
	require.False(t, config.Bulk.Supported)
	require.Equal(t, "oauthbearertoken", config.AuthenticationSchemes[0].Type)
	types := ResourceTypes("https://gw.example.com/scim/v2")
	require.Len(t, types, 2)
	require.Equal(t, "/Users", types[0].Endpoint)
	schemas := Schemas("https://gw.example.com/scim/v2")
	require.Equal(t, SchemaUser, schemas[0].ID)
	require.Equal(t, SchemaGroup, schemas[1].ID)
}

func TestWriteProblem(t *testing.T) {
	recorder := httptest.NewRecorder()
	require.NoError(t, WriteProblem(recorder, &Problem{Status: http.StatusUnauthorized, Detail: "no token"}))
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
	require.Equal(t, ContentType, recorder.Header().Get("Content-Type"))
	require.Equal(t, `Bearer realm="scim"`, recorder.Header().Get("WWW-Authenticate"))
	require.JSONEq(t, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:Error"],"status":"401","detail":"no token"}`, recorder.Body.String())
}
