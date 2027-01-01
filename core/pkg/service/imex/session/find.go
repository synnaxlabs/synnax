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
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// UnitQuery asks for the project of the files of a unit.
type UnitQuery struct {
	// Path is the folder of the unit in the tree, or "" for the global records.
	Path string
	// Projects maps the folder of each project in the tree to the name that its file
	// holds.
	Projects map[string]string
	// Pick is the project that a person picked for the files. Nil lets Find find it.
	Pick *project.Key
}

// FoundUnit is the project of the files of a unit.
type FoundUnit struct {
	// Project is the project that the files belong to. It is nil for the global
	// records, and when a person must pick a project or make a new one.
	Project *project.Key
	// Candidates are the projects that the files most likely belong to, when a person
	// must pick one.
	Candidates []project.Key
	// Commit is the commit that the unit last applied, or nil for none.
	Commit *commit.Commit
}

// Find returns the project that the files of q belong to, as snap holds it.
//
// A project belongs to the folder that it last applied from while the tree has that
// folder, and else to the folder with its name. When several projects last applied from
// the folder at, the one with the name in its file is the project. When none of them
// has it, or another project has it, a person must pick one of them. When no project
// belongs to the folder, the candidates are the projects whose folder is no longer in
// the tree. Find passes over each project that readable refuses. It returns a
// validation error when q.Path is no folder of q.Projects, or when two folders hold one
// name, and query.ErrNotFound when q.Pick does not exist.
func (a *Applier) Find(
	ctx context.Context,
	snap gorp.Snapshot,
	q UnitQuery,
	readable func(project.Key) bool,
) (FoundUnit, error) {
	at, projects := q.Path, q.Projects
	if at == "" {
		last, err := lastCommit(ctx, snap, a.cfg.Commit, nil)
		return FoundUnit{Commit: last}, err
	}
	name, err := projectName(projects, at)
	if err != nil {
		return FoundUnit{}, err
	}
	var stored []project.Project
	if err := a.cfg.Project.NewRetrieve().
		Entries(&stored).
		Exec(ctx, snap); err != nil {
		return FoundUnit{}, err
	}
	var (
		// applied are the projects that last applied from the folder at.
		applied, candidates []project.Key
		named               *project.Key
		commits             = make(map[project.Key]*commit.Commit, len(stored))
	)
	slices.SortFunc(stored, func(a, b project.Project) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), a.Key.Compare(b.Key))
	})
	for _, p := range stored {
		if !readable(p.Key) {
			continue
		}
		last, err := lastCommit(ctx, snap, a.cfg.Commit, &p.Key)
		if err != nil {
			return FoundUnit{}, err
		}
		commits[p.Key] = last
		if last != nil && last.Path != at {
			if _, ok := projects[last.Path]; ok {
				// The files of the project are in another folder.
				continue
			}
			candidates = append(candidates, p.Key)
		}
		if last != nil && last.Path == at {
			applied = append(applied, p.Key)
		}
		if p.Name == name {
			named = &p.Key
		}
	}
	if q.Pick != nil {
		return picked(*q.Pick, commits)
	}
	if named == nil && len(applied) == 1 {
		named = &applied[0]
	}
	if named != nil && (len(applied) == 0 || slices.Contains(applied, *named)) {
		return FoundUnit{Project: named, Commit: commits[*named]}, nil
	}
	return FoundUnit{Candidates: candidatesOf(named, applied, candidates)}, nil
}

// candidatesOf returns the projects that a person picks from. named is the project with
// the name in the files, applied are those that last applied from their folder, and
// moved are those whose folder is no longer in the tree.
func candidatesOf(named *project.Key, applied, moved []project.Key) []project.Key {
	switch {
	case named != nil:
		return append(applied, *named)
	case len(applied) > 1:
		return applied
	default:
		return moved
	}
}

// picked returns the unit of the project that a person picked. commits holds the last
// commit of each project that the person can read. It returns query.ErrNotFound when
// commits does not have pick.
func picked(
	pick project.Key,
	commits map[project.Key]*commit.Commit,
) (FoundUnit, error) {
	last, ok := commits[pick]
	if !ok {
		return FoundUnit{}, errors.Wrapf(
			query.ErrNotFound, "%s", project.ResourceID(pick),
		)
	}
	return FoundUnit{Project: &pick, Commit: last}, nil
}

// projectName returns the name of the project in the folder at. It returns a validation
// error when projects has no such folder, or when another folder holds the same name.
func projectName(projects map[string]string, at string) (string, error) {
	name, ok := projects[at]
	if !ok {
		return "", errors.Wrapf(
			validate.ErrValidation, "folder %s has no %s", at, projectFilename,
		)
	}
	for _, other := range slices.Sorted(maps.Keys(projects)) {
		if other != at && projects[other] == name {
			return "", errors.Wrapf(
				validate.ErrValidation,
				"%s and %s both hold a project with the name %q: change one of them",
				at,
				other,
				name,
			)
		}
	}
	return name, nil
}

// lastCommit returns the commit that the unit of p last applied, or nil for none.
func lastCommit(
	ctx context.Context,
	snap gorp.Snapshot,
	commits *commit.Service,
	p *project.Key,
) (*commit.Commit, error) {
	var last commit.Commit
	err := commits.NewRetrieve().
		Where(commit.MatchUnit(p)).
		Entry(&last).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &last, nil
}
