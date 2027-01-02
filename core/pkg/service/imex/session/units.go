// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"cmp"
	"context"
	"maps"
	"slices"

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

// Export returns the files of a tree with units as snap holds them, sorted by path, and
// the records and folders that they show. The tree always holds the file with its
// format. No link of a file names a record that readable refuses, but Export also
// writes the records of units that readable refuses, so the caller checks each record
// that Export returns. It returns query.ErrNotFound when a project does not exist.
func (a *Applier) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	units Units,
	readable func(resource.ID) bool,
) ([]TreeFile, []resource.ID, error) {
	var (
		files []TreeFile
		shown = make(set.Set[resource.ID])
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
			return nil, nil, err
		}
		for _, p := range all {
			key, err := project.KeyFromResourceID(p.ID)
			if err != nil {
				return nil, nil, err
			}
			units.Projects = append(units.Projects, key)
		}
	}
	types := map[resource.ID][]resource.Type{{}: nil}
	if units.Global {
		types[resource.ID{}] = treeTypes
	}
	for _, key := range units.Projects {
		types[project.ResourceID(key)] = projectTypes
	}
	for owner := range types {
		written, err := tree.unit(owner, types[owner], shown)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, written...)
	}
	sortFiles(files)
	return files, slices.SortedFunc(maps.Keys(shown), func(a, b resource.ID) int {
		return cmp.Compare(a.String(), b.String())
	}), nil
}

// unit returns the files of the records of types in owner, a project or the zero ID for
// the global records, and the file with the header of the unit. It adds each record and
// folder that they show to shown.
func (t *Tree) unit(
	owner resource.ID,
	types []resource.Type,
	shown set.Set[resource.ID],
) ([]TreeFile, error) {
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
	if owner.IsZero() && len(types) > 0 {
		rule, err := of.coreRule()
		if err != nil {
			return nil, err
		}
		files = append(files, rule...)
	}
	for _, f := range files {
		for _, id := range f.Records {
			rec, _, err := of.recs.get(id)
			if err != nil {
				return nil, err
			}
			shown.Add(id)
			for _, folder := range rec.folders {
				shown.Add(folder.ID)
			}
		}
	}
	return files, nil
}
