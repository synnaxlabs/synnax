// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
)

// Changes returns what the Core has and Git does not, by unit: the files whose records
// differ from the followed branch, when the Core changed them after the last commit of
// the unit. A change that only Git has is not one of them, because the next pull brings
// it. The Global tier comes first, then the projects by name. The result leaves out a
// unit with no change, a project that allowed refuses, and each file with a record, a
// folder, or a link to a record that allowed refuses.
//
// Changes asks the host for the branch when no fetch brought it yet. It returns an error
// wrapping query.ErrNotFound when the Core has no remote, and one wrapping git.ErrMoved
// when the remote changed meanwhile.
func (s *Service) Changes(
	ctx context.Context,
	allowed func(resource.ID) bool,
) ([]Changes, error) {
	followed, err := s.cfg.Remote.Followed(ctx)
	if err != nil {
		return nil, err
	}
	var (
		r        *repository
		projects []project.Project
	)
	if err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if followed, err = s.cfg.Remote.Reread(ctx, snap, followed); err != nil {
			return err
		}
		if r, err = s.readRepository(ctx, snap, followed); err != nil {
			return err
		}
		return s.cfg.Project.NewRetrieve().Entries(&projects).Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(projects, func(a, b project.Project) int {
		return cmp.Or(
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key.String(), b.Key.String()),
		)
	})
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
			c, err := s.compareUnit(ctx, snap, r, p, allowed)
			if err != nil {
				return err
			}
			var changes Changes
			if p != nil {
				changes.Project = &p.Key
			}
			for _, l := range c.lines {
				err = s.refuse(ctx, snap, allowed, l)
				if _, ok := errors.AsType[resource.DeniedError](err); ok {
					continue
				}
				if err != nil {
					return err
				}
				changes.Files = append(changes.Files, l.change)
			}
			if len(changes.Files) > 0 {
				out = append(out, changes)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// line is a file with records that the Core changed.
type line struct {
	session.Compared
	change FileChange
	// hidden is a record that the file links to and that the person cannot retrieve,
	// or the zero ID.
	hidden resource.ID
}

// refuse returns the resource.DeniedError of a record that l shows and that allowed
// refuses.
func (s *Service) refuse(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	l line,
) error {
	if l.File == nil {
		return nil
	}
	shown := slices.Concat(l.File.Records, l.File.Folders)
	if err := s.cfg.Resource.Refuse(ctx, snap, allowed, shown); err != nil {
		return err
	}
	if !l.hidden.IsZero() {
		return resource.DeniedError{ID: l.File.Records[0], Refused: l.hidden}
	}
	return nil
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

// compareUnit returns what the Core changed in the project p, or in the Global tier when p
// is nil. It finds the links that allowed refuses, and refuses none itself.
func (s *Service) compareUnit(
	ctx context.Context,
	snap gorp.Snapshot,
	r *repository,
	p *project.Project,
	allowed func(resource.ID) bool,
) (comparison, error) {
	files, hidden, err := s.export(ctx, snap, p, allowed)
	if err != nil {
		return comparison{}, err
	}
	var (
		c = comparison{files: files}
		// of returns the files of the unit in t, by their paths from its folder.
		of   = func(t tree) tree { return t.unit("") }
		last = r.commits[project.Key{}]
	)
	if p != nil {
		last = r.commits[p.Key]
		of = func(t tree) tree {
			if folder := r.folderOf(*p, t); folder != "" {
				return t.unit(folder)
			}
			return nil
		}
		if c.folder = r.folderOf(*p, r.head); c.folder == "" {
			c.folder = r.newFolder(rootOf(files))
		}
	}
	stored, err := r.read(ctx, last.Hash, last.Path)
	if err != nil {
		return comparison{}, err
	}
	if p == nil {
		stored = stored.unit("")
	}
	base, own, theirs, head := of(r.base), of(r.own), of(r.theirs), of(r.head)
	now, err := s.cfg.Applier.Compare(ctx, files, c.folder, head.in(c.folder))
	if err != nil {
		return comparison{}, err
	}
	before := now
	if !maps.Equal(stored, head) {
		if before, err = s.cfg.Applier.Compare(
			ctx, files, c.folder, stored.in(c.folder),
		); err != nil {
			return comparison{}, err
		}
	}
	// since are the files that the Core changed after the last commit of the unit.
	since := make(map[string]bool, len(before))
	for _, f := range before {
		since[identify(f)] = !f.Equal
	}
	for _, f := range now {
		paths := pathsOf(f, c.folder)
		isPending := slices.ContainsFunc(paths, func(p string) bool {
			return own.differs(base, p)
		})
		if f.Equal || !since[identify(f)] && !isPending {
			continue
		}
		l := line{Compared: f, change: FileChange{
			Path: f.Path,
			Kind: kindOf(f),
			Conflict: slices.ContainsFunc(paths, func(p string) bool {
				return theirs.differs(stored, p)
			}),
		}}
		if f.File != nil {
			l.change.Records, l.hidden = f.File.Records, hidden[f.File.Path]
		}
		c.lines = append(c.lines, l)
	}
	return c, nil
}

// export returns the files of the project p, or of the Global tier when p is nil, with
// every link. hidden holds a record that allowed refuses for each file that links to
// one, by the path of the file.
func (s *Service) export(
	ctx context.Context,
	snap gorp.Snapshot,
	p *project.Project,
	allowed func(resource.ID) bool,
) (files []session.TreeFile, hidden map[string]resource.ID, err error) {
	units := session.Units{Global: true}
	if p != nil {
		units = session.Units{Projects: []project.Key{p.Key}}
	}
	if files, _, err = s.cfg.Applier.Export(ctx, snap, units, allowed); err != nil {
		return nil, nil, err
	}
	hidden = make(map[string]resource.ID)
	for _, f := range files {
		for _, u := range f.Unnamed {
			if !allowed(u.Target) {
				hidden[f.Path] = u.Target
			}
		}
	}
	if len(hidden) == 0 {
		return files, nil, nil
	}
	// A file without a link would differ from the branch when the Core changed nothing.
	files, _, err = s.cfg.Applier.Export(
		ctx, snap, units, func(resource.ID) bool { return true },
	)
	return files, hidden, err
}

// in returns t, the files of one unit, by their paths when the unit is in folder.
func (t tree) in(folder string) tree {
	return lo.MapKeys(t, func(_, p string) string { return path.Join(folder, p) })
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
	case f.File == nil:
		return ChangeKindRemoved
	case f.Exists:
		return ChangeKindChanged
	default:
		return ChangeKindAdded
	}
}
