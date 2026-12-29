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
	"path"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Pull names the files that a pull applies.
type Pull struct {
	// Project is the project to pull. With neither a Project nor a Path, the pull is of
	// the Global tier.
	Project *project.Key
	// Path is the folder to pull in the tree, such as "projects/stand 3". Empty finds
	// the folder of Project. With a Path alone, the pull finds the project that the
	// folder belongs to.
	Path string
	// Commit is the commit to pull, which the followed branch must hold. Empty fetches
	// the branch and takes its head.
	Commit git.Hash
	// NoBase pulls as if the unit never applied a commit.
	NoBase bool
}

// Pulled is the unit that a pull applies. It has a Path and no Project when the files
// belong to no project of the Core.
type Pulled struct {
	session.Unit
	// Candidates are the projects that the files may belong to, when there is no
	// Project.
	Candidates []project.Key
	// Last is the commit that the unit last applied or pushed, or nil for none.
	Last *commit.Commit
}

// ReadPull returns the unit that p applies: its files on the branch that the Core
// follows, and those of its last commit as the base. It can wait for the Git host, so
// call it with no open transaction or snapshot. With a commit in p, it waits only for a
// last commit that the Core lacks.
//
// ReadPull returns an error wrapping query.ErrNotFound when the Core has no remote, no
// project of p, or no last commit of the unit and cannot fetch it, and when the branch
// has no tree or no folder of the project. It returns a validation error for a commit
// that is not on the branch, for a folder that holds no project, and for two folders
// that name one project. It returns impact.PlanChangedError when the branch holds the
// last commit of the unit after the one of p, since a pull never goes back. It returns
// an error wrapping access.ErrDenied when p has the Path of a project that readable
// refuses, unless the unit itself last applied from there.
func (s *Service) ReadPull(
	ctx context.Context,
	p Pull,
	readable func(project.Key) bool,
) (Pulled, error) {
	followed, err := s.followPull(ctx, p)
	if err != nil {
		return Pulled{}, err
	}
	at := cmp.Or(p.Commit, followed.Theirs)
	// The objects of a commit never change, so this reads them with no snapshot.
	r := s.cfg.Git.NewReader(s.cfg.DB)
	files, err := readTree(ctx, r, at, followed.Remote.Folder, "")
	if err != nil {
		return Pulled{}, err
	}
	if _, ok := files[imex.FormatFilename]; !ok {
		return Pulled{}, errors.Wrapf(
			query.ErrNotFound,
			"the branch %q has no %s, which each configuration tree has. Check the "+
				"folder of the Git remote",
			followed.Remote.Branch,
			path.Join(followed.Remote.Folder, imex.FormatFilename),
		)
	}
	out, err := s.findPull(ctx, p, files, readable)
	if err != nil {
		return Pulled{}, err
	}
	out.Commit, out.Files = at, files.withFormat(out.Path)
	if out.Last == nil {
		return out, nil
	}
	if at != followed.Theirs {
		back, err := isBetween(ctx, r, at, out.Last.Hash, followed.Theirs)
		if err != nil {
			return Pulled{}, err
		}
		if back {
			return Pulled{}, impact.PlanChangedError{}
		}
	}
	if p.NoBase {
		return out, nil
	}
	out.Base = &out.Last.Hash
	out.BaseFiles, err = s.readBase(
		ctx, *out.Last, followed.Remote.Folder,
		"To pull without that commit, pull with no base",
	)
	if err != nil {
		return Pulled{}, err
	}
	return out, nil
}

// followPull returns the branch that p pulls from. It fetches the branch when p names
// no commit.
func (s *Service) followPull(ctx context.Context, p Pull) (remote.Followed, error) {
	if p.Commit == "" {
		f, err := s.cfg.Remote.Fetch(ctx)
		if err == nil && f.Theirs == "" {
			err = errors.Wrapf(
				query.ErrNotFound, "the branch %q has no commit", f.Remote.Branch,
			)
		}
		return f, err
	}
	f, err := s.cfg.Remote.Followed(ctx)
	if err != nil || f.Theirs == p.Commit {
		return f, err
	}
	ok, err := holds(ctx, s.cfg.Git.NewReader(s.cfg.DB), f.Theirs, p.Commit)
	if err != nil {
		return remote.Followed{}, err
	}
	if !ok {
		return remote.Followed{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"%s is not on the branch %q",
			p.Commit,
			f.Remote.Branch,
		), "commit")
	}
	return f, nil
}

// holds reports whether the history of the commit head has c. An empty head has none.
func holds(ctx context.Context, r git.Reader, head, c git.Hash) (bool, error) {
	if head == "" {
		return false, nil
	}
	base, err := r.MergeBase(ctx, c, head)
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	return base == c, err
}

// isBetween reports whether c comes after the commit from and is in the history of to.
func isBetween(
	ctx context.Context,
	r git.Reader,
	from, c, to git.Hash,
) (bool, error) {
	if c == from {
		return false, nil
	}
	after, err := holds(ctx, r, c, from)
	if err != nil || !after {
		return false, err
	}
	return holds(ctx, r, to, c)
}

// findPull returns the project and the folder of p in files, the tree to pull, and the
// last commit of the unit.
func (s *Service) findPull(
	ctx context.Context,
	p Pull,
	files tree,
	readable func(project.Key) bool,
) (out Pulled, err error) {
	q := session.UnitQuery{Path: p.Path, Projects: files.names(p.Path), Pick: p.Project}
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if p.Project != nil && q.Path == "" {
			if q.Path, err = s.findFolder(ctx, snap, *p.Project, files); err != nil {
				return err
			}
		}
		found, err := s.cfg.Applier.Find(ctx, snap, q, readable)
		if err != nil {
			return err
		}
		// The files of the folder that the unit last applied from are its own.
		isOwn := found.Commit != nil && found.Commit.Path == p.Path
		if p.Path != "" && !isOwn {
			if err = s.checkFolder(ctx, snap, q, readable); err != nil {
				return err
			}
		}
		out = Pulled{
			Path:       q.Path,
			Project:    found.Project,
			Candidates: found.Candidates,
			Last:       found.Commit,
		}
		return nil
	})
	return out, err
}

// checkFolder returns a denial when the folder of q belongs to a project that readable
// refuses: one that last applied from it, or that has the name in its file. The Core
// supplies the files, so a pull that passed over the project would show them.
func (s *Service) checkFolder(
	ctx context.Context,
	snap gorp.Snapshot,
	q session.UnitQuery,
	readable func(project.Key) bool,
) error {
	denied := errors.Wrapf(
		access.ErrDenied,
		"%s belongs to a project that the caller cannot retrieve", q.Path,
	)
	last, err := s.readLastCommits(ctx, snap)
	if err != nil {
		return err
	}
	for _, c := range last.commits {
		if c.Project != nil && c.Path == q.Path && !readable(*c.Project) {
			return denied
		}
	}
	q.Pick = nil
	hidden, err := s.cfg.Applier.Find(
		ctx, snap, q, func(k project.Key) bool { return !readable(k) },
	)
	if err != nil || hidden.Project == nil {
		return err
	}
	return denied
}

// findFolder returns the folder of the project key in files.
func (s *Service) findFolder(
	ctx context.Context,
	snap gorp.Snapshot,
	key project.Key,
	files tree,
) (string, error) {
	p, err := s.projectOf(ctx, snap, &key)
	if err != nil {
		return "", err
	}
	last, err := s.readLastCommits(ctx, snap)
	if err != nil {
		return "", err
	}
	folder := last.folderOf(*p, files)
	if folder == "" {
		return "", errors.Wrapf(
			query.ErrNotFound,
			"the branch has no folder of the project %q. If its folder and its name "+
				"both changed in Git, pull it from the new folder",
			p.Name,
		)
	}
	return folder, nil
}

// fetchCommit fetches the commit hash when the Core lacks it. When it cannot, it
// returns why, and what a person can do now.
func (s *Service) fetchCommit(
	ctx context.Context,
	hash git.Hash,
) (why string, err error) {
	missing, err := s.cfg.Git.NewReader(s.cfg.DB).Missing(ctx, hash)
	if err != nil || len(missing) == 0 {
		return "", err
	}
	failures, err := s.cfg.Remote.FetchCommits(ctx, hash)
	return failures[hash], err
}

// readBase returns the files of the unit at its last commit by their paths from root,
// the folder of the configuration. It fetches the commit when the Core lacks it. The
// error for a commit that it cannot read ends with instead, what a person can do
// without the commit.
func (s *Service) readBase(
	ctx context.Context,
	last commit.Commit,
	root, instead string,
) (tree, error) {
	why, err := s.fetchCommit(ctx, last.Hash)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return nil, errors.Wrapf(
			query.ErrNotFound,
			"the Core lacks %s, the last commit of the unit, and could not fetch it. "+
				"%s. %s",
			last.Hash, why, instead,
		)
	}
	files, err := readTree(ctx, s.cfg.Git.NewReader(s.cfg.DB), last.Hash, root, "")
	if err != nil {
		return nil, err
	}
	if len(files.unit(last.Path)) == 0 {
		return nil, errors.Wrapf(ErrNoFolder, "%s. %s", last.Hash, instead)
	}
	return files.withFormat(last.Path), nil
}

// names returns the folder of each project of t by its name. A file with no name counts
// only for the folder at, whose files the pull reads and reports.
func (t tree) names(at string) map[string]string {
	names := make(map[string]string)
	for p, text := range t {
		folder := path.Dir(p)
		if path.Base(p) != projectFile || path.Dir(folder) != projectsFolder {
			continue
		}
		if name := nameOf(text); name != "" || folder == at {
			names[folder] = name
		}
	}
	return names
}

// withFormat returns the files of the project in folder, or the Global files when
// folder is empty, by their paths in t, and the file with the format of t.
func (t tree) withFormat(folder string) tree {
	out := t.unit(folder).in(folder)
	if text, ok := t[imex.FormatFilename]; ok {
		out[imex.FormatFilename] = text
	}
	return out
}
