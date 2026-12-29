// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// Units names the units that Applier.Export writes. The zero value names every unit.
type Units struct {
	// Projects are the projects to write, each as one unit.
	Projects []project.Key
	// Global writes the global records.
	Global bool
}

// Export returns the files of a tree with units as snap holds them, sorted by path. The
// tree always holds the file with its format. It writes each record and each link, also
// the ones that readable refuses, so the caller checks two things: the records and the
// folders of each file, and hidden. hidden are the paths of the files with a link to a
// record that readable refuses, or to one in a folder that it refuses. Export returns
// query.ErrNotFound when a project does not exist.
func (a *Applier) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	units Units,
	readable func(resource.ID) bool,
) (files []TreeFile, hidden set.Set[string], err error) {
	refused := false
	limited, err := a.export(ctx, snap, units, func(id resource.ID) bool {
		ok := readable == nil || readable(id)
		refused = refused || !ok
		return ok
	})
	if err != nil || !refused {
		return limited, nil, err
	}
	linked, err := a.export(ctx, snap, units, nil)
	if err != nil {
		return nil, nil, err
	}
	hidden = make(set.Set[string])
	// Both exports have the same files, because only the links depend on readable. A
	// file with no hidden link stays the limited one, whose Unnamed names no record
	// that readable refuses.
	for i, f := range linked {
		all, err := f.Content()
		if err != nil {
			return nil, nil, err
		}
		content, err := limited[i].Content()
		if err != nil {
			return nil, nil, err
		}
		if content != all {
			hidden.Add(f.Path)
			limited[i] = f
		}
	}
	return limited, hidden, nil
}

// export returns the files of units, sorted by path. No link of a file names a record
// that readable refuses.
func (a *Applier) export(
	ctx context.Context,
	snap gorp.Snapshot,
	units Units,
	readable func(resource.ID) bool,
) ([]TreeFile, error) {
	var (
		files []TreeFile
		tree  = NewTree(
			ctx,
			a.cfg.ImEx,
			a.cfg.Channel,
			a.cfg.Resource,
			snap,
			readable,
			resource.ID{},
		)
	)
	if len(units.Projects) == 0 && !units.Global {
		units.Global = true
		all, err := tree.recs.of(resource.TypeProject)
		if err != nil {
			return nil, err
		}
		for _, p := range all {
			key, err := project.KeyFromResourceID(p.ID)
			if err != nil {
				return nil, err
			}
			units.Projects = append(units.Projects, key)
		}
	}
	types := map[resource.ID][]resource.Type{{}: nil}
	if units.Global {
		types[resource.ID{}] = treeTypes
	}
	for _, key := range units.Projects {
		types[project.ResourceID(key)] = copyTypes
	}
	for owner := range types {
		written, err := tree.unit(owner, types[owner])
		if err != nil {
			return nil, err
		}
		files = append(files, written...)
	}
	sortFiles(files)
	return files, nil
}

// unit returns the files of the records of types in owner, a project or the zero ID for
// the global records, and the file with the header of the unit.
func (t *Tree) unit(owner resource.ID, types []resource.Type) ([]TreeFile, error) {
	of := &Tree{export: t.export, recs: t.recs.in(owner)}
	header, err := of.Header()
	if err != nil {
		return nil, err
	}
	files, err := of.Files(types...)
	if err != nil {
		return nil, err
	}
	files = append(files, header)
	for i, f := range files {
		for _, id := range f.Records {
			rec, _, err := of.recs.get(id)
			if err != nil {
				return nil, err
			}
			files[i].Folders = lo.Map(
				rec.folders,
				func(r resource.Resource, _ int) resource.ID { return r.ID },
			)
		}
	}
	return files, nil
}
