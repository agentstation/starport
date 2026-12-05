package view

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/catalog/logos"
)

func TestAuthorsNilSnapshot(t *testing.T) {
	require.Nil(t, Authors(nil))
	_, ok := AuthorByID(nil, "anthropic")
	require.False(t, ok)
}

func TestAuthorsProjectionContract(t *testing.T) {
	snapshot := fixtureSnapshot(t, "anthropic")
	authors := Authors(snapshot)
	require.NotEmpty(t, authors)

	ids := make([]string, 0, len(authors))
	var anthropic *AuthorInfo
	for index := range authors {
		require.NotEmpty(t, authors[index].ID)
		require.NotEmpty(t, authors[index].Name)
		ids = append(ids, authors[index].ID)
		if authors[index].ID == "anthropic" {
			anthropic = &authors[index]
		}
	}
	require.IsIncreasing(t, ids, "authors must sort by id")
	require.NotNil(t, anthropic, "catalog must list the anthropic author")
	require.Equal(t, "Anthropic", anthropic.Name)
	require.NotEmpty(t, anthropic.Models, "author models must be listed")
	require.IsIncreasing(t, anthropic.Models, "author models must sort")
}

func TestAuthorByIDUnknown(t *testing.T) {
	snapshot := fixtureSnapshot(t, "anthropic")
	_, ok := AuthorByID(snapshot, "no-such-author")
	require.False(t, ok)

	author, ok := AuthorByID(snapshot, "anthropic")
	require.True(t, ok)
	require.Equal(t, "anthropic", author.ID)
	require.Equal(t, "Anthropic", author.Name)
}

// TestAuthorsStateWhetherTheLogoRouteServesAMark pins has_logo to what the
// logo route answers: the bundled mark, else the catalog's bytes. A reader
// that trusts the field requests no mark the route answers with 404.
func TestAuthorsStateWhetherTheLogoRouteServesAMark(t *testing.T) {
	snapshot := fixtureSnapshot(t, "anthropic")
	authors := Authors(snapshot)
	require.NotEmpty(t, authors)

	var served, missing int
	for _, author := range authors {
		_, _, bundled := logos.Bytes(logos.KindAuthors, author.ID)
		_, carried := Logo(snapshot, LogoKindAuthors, author.ID)
		require.Equal(t, bundled || carried, author.HasLogo, author.ID)
		if author.HasLogo {
			served++
		} else {
			missing++
		}
	}
	require.Positive(t, served, "the fixture catalog must hold an author with a mark")
	require.Positive(t, missing, "the fixture catalog must hold an author without a mark")

	anthropic, ok := AuthorByID(snapshot, "anthropic")
	require.True(t, ok)
	require.True(t, anthropic.HasLogo, "the bundle holds the anthropic mark")
}
