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
	add := func(owner resource.ID, types []resource.Type) error {
		t := &Tree{export: tree.export, recs: tree.recs.in(owner)}
		header, err := t.Header()
		if err != nil {
			return err
		}
		written, err := t.Files(types...)
		if err != nil {
			return err
		}
		written = append(written, header)
		for _, f := range written {
			for _, id := range f.Records {
				rec, _, err := t.recs.get(id)
				if err != nil {
					return err
				}
				shown.Add(id)
				for _, folder := range rec.folders {
					shown.Add(folder.ID)
				}
			}
		}
		files = append(files, written...)
		return nil
	}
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
	var global []resource.Type
	if units.Global {
		global = applyTypes
	}
	if err := add(resource.ID{}, global); err != nil {
		return nil, nil, err
	}
	for _, key := range set.New(units.Projects...) {
		if err := add(project.ResourceID(key), copyTypes); err != nil {
			return nil, nil, err
		}
	}
	sortFiles(files)
	return files, slices.SortedFunc(maps.Keys(shown), func(a, b resource.ID) int {
		return cmp.Compare(a.String(), b.String())
	}), nil
}
