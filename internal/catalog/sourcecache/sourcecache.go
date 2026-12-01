// Package sourcecache places the Starmap source caches that catalog acquisition may write.
// It is the only Starport owner of the source selection defaults and the cache leaf names.
package sourcecache

import (
	"path/filepath"
	"slices"

	"github.com/agentstation/starmap/acquisition"
	catalogconfig "github.com/agentstation/starmap/pkg/catalogs/config"
	"github.com/agentstation/starmap/pkg/productpaths"
	"github.com/agentstation/starmap/pkg/sources"
)

// These leaf names copy unexported Starmap client paths. Drift tests compare them with Starmap.
const (
	modelsDevHTTPLeaf = "models.dev"
	modelsDevGitLeaf  = "models.dev-git"
)

// Tree is one source cache tree and whether the source selection writes it.
type Tree struct {
	Path     string
	Selected bool
}

// Layout holds the models.dev HTTP cache and the models.dev Git checkout.
type Layout struct {
	HTTP     Tree
	Checkout Tree
}

// Plan places the source cache trees beneath cacheRoot for one canonical source selection value.
// An absent value keeps the Starmap acquirer defaults. An empty cacheRoot places no tree.
func Plan(cacheRoot, selection string, present bool) (Layout, error) {
	values := make(map[string]string, 1)
	if present {
		values[catalogconfig.AcquisitionSources] = selection
	}
	parsed, err := catalogconfig.Parse(values)
	if err != nil {
		return Layout{}, err
	}
	ids, explicit := parsed.AcquisitionSourceSelection()
	if !explicit {
		if ids, err = defaultSources(); err != nil {
			return Layout{}, err
		}
	}
	if cacheRoot == "" {
		return Layout{}, nil
	}
	directories, err := productpaths.SourceDirectoriesAt(cacheRoot)
	if err != nil {
		return Layout{}, err
	}
	return Layout{
		HTTP:     Tree{Path: filepath.Join(directories.Cache, modelsDevHTTPLeaf), Selected: slices.Contains(ids, sources.ModelsDevHTTPID)},
		Checkout: Tree{Path: filepath.Join(directories.Checkouts, modelsDevGitLeaf), Selected: slices.Contains(ids, sources.ModelsDevGitID)},
	}, nil
}

// defaultSources reads the sources that a Starmap acquirer selects without an explicit selection.
func defaultSources() ([]sources.ID, error) {
	acquirer, err := acquisition.NewSourceAcquirer()
	if err != nil {
		return nil, err
	}
	var ids []sources.ID
	for _, activity := range acquirer.SourceConfiguration() {
		if activity.Enabled {
			ids = append(ids, activity.Source)
		}
	}
	return ids, nil
}
