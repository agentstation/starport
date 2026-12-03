package config

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/markdowntest"
)

var recipeTargets = []string{
	"T1 standalone Starmap",
	"T2 persistent local Starport",
	"T3 one production server",
	"T4 replicated Starport",
	"T5 internal Starmap server",
	"T6 restricted or air-gapped installation",
	"T7 ephemeral development",
}

// recipeParts are the bold labels that open the parts of a gateway recipe,
// in order. T1 has no Starport store and sends no inference request, so it has
// only its checks and its recovery.
var recipeParts = []string{
	"Durable owners",
	"Memory state",
	"Budget admission",
	"Checks",
	"Recovery",
}

var starmapRecipeParts = []string{"Checks", "Recovery"}

var recipePartLabel = regexp.MustCompile(`^\*\*([A-Z][^*]*):\*\*`)

// recipePartTexts returns the bold labels of a recipe after its status line,
// in order, and the text of each part up to the next label.
func recipePartTexts(section markdowntest.Section) ([]string, map[string]string) {
	var labels []string
	texts := map[string]string{}
	current := ""
	for _, line := range section.Body {
		if match := recipePartLabel.FindStringSubmatch(line); match != nil && match[1] != "Status" {
			current = match[1]
			labels = append(labels, current)
			texts[current] = strings.TrimSpace(strings.TrimPrefix(line, match[0]))
			continue
		}
		if current != "" {
			texts[current] += "\n" + line
		}
	}
	return labels, texts
}

// recipeStatus returns the status line that opens a recipe, or false when the
// first body line is not a status line.
func recipeStatus(section markdowntest.Section) (string, bool) {
	for _, line := range section.Body {
		if strings.TrimSpace(line) != "" {
			return strings.CutPrefix(line, "**Status:** ")
		}
	}
	return "", false
}

// TestDeclaredRecipePages proves that each declared target T1 to T7 has one
// recipe with its required parts, and that each recipe status matches the
// target table.
func TestDeclaredRecipePages(t *testing.T) {
	t.Parallel()

	_, sections := markdowntest.Parse(markdowntest.ReadFile(t, "docs/site/architecture/recipes.md"))
	var targets []markdowntest.Section
	for _, section := range sections {
		if section.Heading != "Latency profiles" {
			targets = append(targets, section)
		}
	}
	headings := make([]string, 0, len(targets))
	for _, target := range targets {
		headings = append(headings, target.Heading)
	}
	require.Equal(t, recipeTargets, headings)

	tableStatus := map[string]string{}
	for _, line := range strings.Split(markdowntest.ReadFile(t, "docs/site/architecture/targets.md"), "\n") {
		if cells := markdowntest.TableCells(line); strings.HasPrefix(line, "| T") && len(cells) == 4 {
			tableStatus[cells[0]] = cells[3]
		}
	}
	require.Len(t, tableStatus, len(recipeTargets))

	for _, target := range targets {
		id := strings.Fields(target.Heading)[0]
		status, found := recipeStatus(target)
		require.True(t, found, "%s has no status line", id)
		require.Equal(t, tableStatus[id], status, "%s status differs from the target table", id)
		require.Equal(t, id == "T2" || id == "T7", status == "Supported", "%s status %q", id, status)

		labels, texts := recipePartTexts(target)
		want := recipeParts
		if id == "T1" {
			want = starmapRecipeParts
		}
		require.Equal(t, want, labels, "%s parts", id)
		for _, label := range labels {
			require.NotEmpty(t, strings.TrimSpace(texts[label]), "%s %s is empty", id, label)
		}
	}

	require.Contains(t, tableStatus["T3"], "Single-process recovery tested")
	require.Contains(t, tableStatus["T4"], "Valkey 7.2.14")
	require.Contains(t, tableStatus["T4"], "PostgreSQL 16.15")
	_, t4 := recipePartTexts(targets[3])
	require.Contains(t, t4["Recovery"], "`master_replid`")
	require.Contains(t, t4["Recovery"], "A replica promotion can lose each write that only the old primary acknowledged.")
	require.Contains(t, targets[0].Text(), "(../operate-starmap/central-server.md)")

	updates := markdowntest.ReadFile(t, "docs/site/operate-starport/catalog-updates.md")
	require.Contains(t, updates, "## Update policy selector")
	for _, heading := range recipeTargets {
		id := strings.Fields(heading)[0]
		require.Contains(t, updates, "| ["+id+"](../architecture/recipes.md#"+markdowntest.HeadingSlug(heading)+") |")
	}
}

// TestRecipeSingleRegionBoundary proves that the T4 target and the T4 recipe
// each state the single-region fleet boundary and the multi-region exclusion.
func TestRecipeSingleRegionBoundary(t *testing.T) {
	t.Parallel()

	const (
		boundary   = "Each fleet runs in one region with one PostgreSQL primary, one Valkey authority, and one object-store bucket."
		outOfScope = "Cross-region replication and multi-region failover are out of scope."
	)
	for _, page := range []string{"docs/site/architecture/targets.md", "docs/site/architecture/recipes.md"} {
		_, sections := markdowntest.Parse(markdowntest.ReadFile(t, page))
		index := slices.IndexFunc(sections, func(section markdowntest.Section) bool {
			return section.Heading == "T4 replicated Starport"
		})
		require.NotEqual(t, -1, index, "%s has no T4 section", page)
		text := sections[index].Text()
		require.Contains(t, text, boundary, page)
		require.Contains(t, text, outOfScope, page)
	}
}

// TestRecipeLatencyProfiles proves that the recipe latency profiles state the
// engineering targets exactly, say that no run has measured them, and map
// each target to its profile.
func TestRecipeLatencyProfiles(t *testing.T) {
	t.Parallel()

	var targets struct {
		Qualification string `json:"qualification"`
		Runner        struct {
			QualificationOwner string `json:"qualification_owner"`
		} `json:"runner"`
		Recipes map[string]struct {
			Stores          []string           `json:"stores"`
			Replicas        float64            `json:"replicas"`
			MaxStoreRTTP99  *float64           `json:"max_store_rtt_p99_ms"`
			LatencyMillisec map[string]float64 `json:"latency_ms"`
		} `json:"recipes"`
	}
	require.NoError(t, json.Unmarshal([]byte(markdowntest.ReadFile(t, "docs/performance-targets-v1.json")), &targets))
	require.Equal(t, "UNVERIFIED", targets.Qualification)
	require.Equal(t, "CSP22", targets.Runner.QualificationOwner)
	profiles := []string{"local", "fleet"}
	require.ElementsMatch(t, profiles, slices.Collect(maps.Keys(targets.Recipes)))

	_, sections := markdowntest.Parse(markdowntest.ReadFile(t, "docs/site/architecture/recipes.md"))
	require.NotEmpty(t, sections)
	profileSection := sections[0]
	require.Equal(t, "Latency profiles", profileSection.Heading)
	require.Contains(t, profileSection.Text(), "The values are not yet measured.")
	require.Contains(t, profileSection.Text(), "No run in this release satisfies or qualifies them.")

	rows := map[string][]string{}
	for _, line := range profileSection.Body {
		if cells := markdowntest.TableCells(line); strings.HasPrefix(line, "| ") && len(cells) == 3 {
			rows[cells[0]] = cells[1:]
		}
	}
	require.Equal(t, []string{"`local` profile", "`fleet` profile"}, rows["Measure"])

	latencyRows := map[string]string{
		"p50":                   "Paired added latency p50",
		"p95":                   "Paired added latency p95",
		"p99":                   "Paired added latency p99",
		"p999":                  "Paired added latency p99.9",
		"first_byte_added_p99":  "First-byte added latency p99",
		"first_token_added_p99": "First-token added latency p99",
		"stream_forwarding_p99": "Per-event forwarding p99",
	}
	storeNames := map[string]string{
		"badger":      "Badger",
		"sqlite":      "SQLite",
		"filesystem":  "file system",
		"valkey":      "Valkey",
		"postgresql":  "PostgreSQL",
		"objectstore": "object storage",
	}
	number := func(t *testing.T, cell string) float64 {
		t.Helper()
		value, err := strconv.ParseFloat(cell, 64)
		require.NoError(t, err, "table cell %q", cell)
		return value
	}
	for column, name := range profiles {
		recipe := targets.Recipes[name]
		require.Equal(t, recipe.Replicas, number(t, rows["Replicas"][column]), "%s replicas", name)
		if recipe.MaxStoreRTTP99 == nil {
			require.Equal(t, "Not applicable", rows["Maximum store round trip p99"][column], "%s store round trip", name)
		} else {
			require.Equal(t, *recipe.MaxStoreRTTP99, number(t, rows["Maximum store round trip p99"][column]), "%s store round trip", name)
		}
		for _, store := range recipe.Stores {
			require.Contains(t, storeNames, store, "%s store has no documented name", name)
			require.Contains(t, rows["Stores"][column], storeNames[store], "%s stores", name)
		}
		for key, want := range recipe.LatencyMillisec {
			label, documented := latencyRows[key]
			require.True(t, documented, "%s latency key %s has no table row", name, key)
			require.Equal(t, want, number(t, rows[label][column]), "%s %s", name, label)
		}
		require.Len(t, recipe.LatencyMillisec, len(latencyRows), "%s latency keys", name)
	}

	expected := map[string]string{
		"T1":        "None. T1 sends no inference request.",
		"T2 and T3": "`local`",
		"T4":        "`fleet`",
		"T5 and T6": "`local` for one gateway process, `fleet` for a fleet",
		"T7":        "None. The profiles do not cover development mode.",
	}
	mapping := map[string]string{}
	for _, line := range profileSection.Body {
		if cells := markdowntest.TableCells(line); strings.HasPrefix(line, "| T") && len(cells) == 2 && cells[0] != "Target" {
			mapping[cells[0]] = cells[1]
		}
	}
	require.Equal(t, expected, mapping)
	for _, target := range sections[1:] {
		require.NotRegexp(t, "uses the `(local|fleet)` profile", target.Text(), target.Heading)
	}
}
