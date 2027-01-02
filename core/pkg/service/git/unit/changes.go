// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit

import (
	"cmp"
	"context"
	"maps"
	"path"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Changes returns what the Core has and Git does not, by unit: the files whose records
// differ from the followed branch, when the Core changed them after the last commit of
// the unit. A change that only Git has is not one of them, because the next pull brings
// it. The Global tier comes first, then the projects by name. The result leaves out a
// unit with no change, a project that allowed refuses, and each file with a record, a
// folder, or a link to a record that allowed refuses.
//
// Changes asks the host for the branch when no fetch brought it yet. It returns an
// error wrapping query.ErrNotFound when the Core has no remote, and one wrapping
// git.ErrMoved when the remote changed meanwhile.
func (s *Service) Changes(
	ctx context.Context,
	allowed func(resource.ID) bool,
) ([]Changes, error) {
	followed, err := s.cfg.Remote.Followed(ctx)
	if err != nil {
		return nil, err
	}
	r, projects, err := s.readUnits(ctx, followed)
	if err != nil {
		return nil, err
	}
	units := []*project.Project{nil}
	for i, p := range projects {
		if allowed(p.ResourceID()) {
			units = append(units, &projects[i])
		}
	}
	var out []Changes
	for _, p := range units {
		// No write commits while a snapshot is open, so each unit has its own.
		if err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			c, err := s.changesOf(ctx, snap, r, p, allowed)
			if err == nil && len(c.Files) > 0 {
				out = append(out, c)
			}
			return err
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readUnits returns what the repository holds of the branch, and every project of the
// Core by its name.
func (s *Service) readUnits(
	ctx context.Context,
	followed remote.Followed,
) (r *repository, projects []project.Project, err error) {
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if followed, err = s.cfg.Remote.Reread(ctx, snap, followed); err != nil {
			return err
		}
		if r, err = s.readRepository(ctx, snap, followed); err != nil {
			return err
		}
		return s.cfg.Project.NewRetrieve().Entries(&projects).Exec(ctx, snap)
	})
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(projects, func(a, b project.Project) int {
		return cmp.Or(
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key.String(), b.Key.String()),
		)
	})
	return r, projects, nil
}

// changesOf returns the changed files that allowed lets a person see of the project p,
// or of the Global tier when p is nil.
func (s *Service) changesOf(
	ctx context.Context,
	snap gorp.Snapshot,
	r *repository,
	p *project.Project,
	allowed func(resource.ID) bool,
) (Changes, error) {
	unit, err := s.compareUnit(ctx, snap, r, p, allowed)
	if err != nil {
		return Changes{}, err
	}
	var c Changes
	if p != nil {
		c.Project = &p.Key
	}
	for _, l := range unit.lines {
		if l.hiddenLink() {
			continue
		}
		err = s.refuse(ctx, snap, allowed, l)
		if _, ok := errors.AsType[resource.DeniedError](err); ok {
			continue
		}
		if err != nil {
			return Changes{}, err
		}
		c.Files = append(c.Files, l.change)
	}
	return c, nil
}

// line is a file with records that the Core changed.
type line struct {
	session.Compared
	change FileChange
}

// hiddenLink reports whether the file links to a record that the person cannot
// retrieve.
func (l line) hiddenLink() bool { return l.File != nil && l.File.HiddenLink }

// refuse returns the resource.DeniedError of a record or a folder that l shows and that
// allowed refuses.
func (s *Service) refuse(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	l line,
) error {
	if l.File == nil {
		return nil
	}
	return s.cfg.Resource.Refuse(
		ctx, snap, allowed, slices.Concat(l.File.Records, l.File.Folders),
	)
}

// comparison is one unit of the Core beside the branch.
type comparison struct {
	// files are the files of the Core, with every link.
	files []session.TreeFile
	// folder is the folder that the unit has in the branch or that it gets there, or
	// "" for the Global tier.
	folder string
	lines  []line
}

// compareUnit returns what the Core changed in the project p, or in the Global tier
// when p is nil. It marks each file with a link that allowed refuses, and returns no
// denial.
func (s *Service) compareUnit(
	ctx context.Context,
	snap gorp.Snapshot,
	r *repository,
	p *project.Project,
	allowed func(resource.ID) bool,
) (comparison, error) {
	files, err := s.cfg.Applier.Export(ctx, snap, unitsOf(p), allowed)
	if err != nil {
		return comparison{}, err
	}
	c := comparison{files: files}
	if p != nil {
		if c.folder = r.folderOf(*p, r.head); c.folder == "" {
			if c.folder, err = r.newFolder(rootOf(files)); err != nil {
				return comparison{}, err
			}
		}
	}
	in, err := r.versionsOf(ctx, p)
	if err != nil {
		return comparison{}, err
	}
	now, err := s.cfg.Applier.Compare(
		ctx, snap, files, c.folder, in.head.in(c.folder),
	)
	if err != nil {
		return comparison{}, err
	}
	before := now
	if !maps.Equal(in.stored, in.head) {
		if before, err = s.cfg.Applier.Compare(
			ctx, snap, files, c.folder, in.stored.in(c.folder),
		); err != nil {
			return comparison{}, err
		}
	}
	// since are the files that the Core changed after the last commit of the unit.
	since := make(set.Set[string], len(before))
	for _, f := range before {
		if !f.Equal {
			since.Add(identify(f))
		}
	}
	for _, f := range now {
		paths := pathsOf(f, c.folder)
		if f.Equal || !since.Contains(identify(f)) && !in.awaitsPush(paths) {
			continue
		}
		l := line{Compared: f, change: FileChange{
			Path: f.Path, Kind: kindOf(f), Conflict: in.isConflict(paths),
		}}
		if f.File != nil {
			l.change.Records = f.File.Records
		}
		c.lines = append(c.lines, l)
	}
	return c, nil
}

// unitsOf names the project p, or the Global tier when p is nil.
func unitsOf(p *project.Project) session.Units {
	if p == nil {
		return session.Units{Global: true}
	}
	return session.Units{Projects: []project.Key{p.Key}}
}

// identify returns text that is equal for one file of the Core, or for one file that
// only a tree has, in two results of Compare.
func identify(f session.Compared) string {
	if f.File != nil {
		return "core:" + f.File.Path
	}
	return "tree:" + f.Path
}

// pathsOf returns each path that a commit of f changes, from folder.
func pathsOf(f session.Compared, folder string) []string {
	paths := append(slices.Collect(maps.Keys(f.Write)), f.Remove...)
	for i, p := range paths {
		paths[i] = below(p, folder)
	}
	return paths
}

// rootOf returns the folder of the project in files, which Export wrote.
func rootOf(files []session.TreeFile) string {
	f, _ := lo.Find(files, func(f session.TreeFile) bool {
		return len(f.Records) > 0 && f.Records[0].Type == resource.TypeProject
	})
	return path.Dir(f.Path)
}

func kindOf(f session.Compared) ChangeKind {
	switch {
	case f.File == nil && len(f.Write) == 0:
		return ChangeKindRemoved
	case f.Exists:
		return ChangeKindChanged
	default:
		return ChangeKindAdded
	}
}
