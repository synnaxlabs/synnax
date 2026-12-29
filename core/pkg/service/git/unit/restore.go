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
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Restore names the files that a restore applies.
type Restore struct {
	// Project is the project to restore. Nil restores the Global tier, or with the
	// Folder of a project, makes a new project.
	Project *project.Key
	// Folder is the folder of the unit at Commit, from the root of the repository. Nil
	// finds the unit below the folder that the Core follows.
	Folder *string
	// Commit is the commit to restore, which the branch does not need to hold.
	Commit git.Hash
}

// Restorable is the unit that a restore applies. It has a Path and no Project when the
// restore makes a new project.
type Restorable struct {
	session.Unit
	// Folder is the folder of the unit at the commit, from the root of the repository.
	Folder string
	// Last is the commit that the unit last applied or pushed, or nil for none.
	Last *commit.Commit
	// followed is the branch that takes the commit of the restore.
	followed remote.Followed
}

// ReadRestore returns the unit that r applies: its files at the commit of r, and those
// of its last commit as the base. It can wait for the Git host, so call it with no open
// transaction or snapshot.
//
// ReadRestore returns an error wrapping query.ErrNotFound when the Core has no remote
// or no project of r, when it lacks a commit and cannot fetch it, and when the commit
// has no tree or no folder of the project. It returns a validation error for no commit
// and for a folder that is not the one of a unit. It returns an error wrapping
// access.ErrDenied when no project that readable allows last applied from the folder of
// the project, as for each folder outside the tree that the Core follows. Only a caller
// who can retrieve every project, for whom readable allows the zero key, can restore
// such a folder.
func (s *Service) ReadRestore(
	ctx context.Context,
	r Restore,
	readable func(project.Key) bool,
) (Restorable, error) {
	if r.Commit == "" {
		return Restorable{}, validate.PathedError(errors.Wrap(
			validate.ErrValidation, "a restore needs a commit",
		), "commit")
	}
	followed, err := s.cfg.Remote.Followed(ctx)
	if err != nil {
		return Restorable{}, err
	}
	why, err := s.fetchCommit(ctx, r.Commit)
	if err != nil {
		return Restorable{}, err
	}
	if why != "" {
		return Restorable{}, errors.Wrapf(
			query.ErrNotFound, "the Core lacks %s and could not fetch it. %s",
			r.Commit, why,
		)
	}
	root, at, err := s.locate(ctx, r, followed.Remote.Folder)
	if err != nil {
		return Restorable{}, err
	}
	files, err := readTree(ctx, s.cfg.Git.NewReader(s.cfg.DB), r.Commit, root, "")
	if err != nil {
		return Restorable{}, err
	}
	if _, ok := files[imex.FormatFilename]; !ok {
		return Restorable{}, errors.Wrapf(
			query.ErrNotFound,
			"%s has no %s, which each configuration tree has. If the tree was in "+
				"another folder, name the folder of the unit",
			r.Commit, path.Join(root, imex.FormatFilename),
		)
	}
	out := Restorable{
		Path: at, Project: r.Project, Commit: r.Commit, followed: followed,
	}
	if err = s.findRestore(ctx, r, files, readable, &out); err != nil {
		return Restorable{}, err
	}
	out.Files, out.Folder = files.withFormat(out.Path), path.Join(root, out.Path)
	if out.Last == nil {
		return out, nil
	}
	out.Base = &out.Last.Hash
	out.BaseFiles, err = s.readBase(
		ctx, *out.Last, followed.Remote.Folder, "Pull the unit with no base first",
	)
	if err != nil {
		return Restorable{}, err
	}
	return out, nil
}

// locate returns the folder of the configuration at the commit of r, and the folder of
// the unit from there. With no folder in r, the first is configured, the one that the
// Core follows, and the second is empty.
func (s *Service) locate(
	ctx context.Context,
	r Restore,
	configured string,
) (root, at string, err error) {
	if r.Folder == nil {
		return configured, "", nil
	}
	folder := *r.Folder
	fail := func(format string, args ...any) (string, string, error) {
		return "", "", validate.PathedError(
			errors.Wrapf(validate.ErrValidation, format, args...), "folder",
		)
	}
	if folder != "" && (folder == "." || !fs.ValidPath(folder)) {
		return fail("%q is not a path from the root of the repository", folder)
	}
	files, err := readTree(ctx, s.cfg.Git.NewReader(s.cfg.DB), r.Commit, folder, "")
	if err != nil {
		return "", "", err
	}
	parent, name := path.Split(folder)
	if _, ok := files[projectFile]; ok && path.Base(parent) == projectsFolder {
		root = strings.TrimSuffix(strings.TrimSuffix(parent, "/"), projectsFolder)
		return strings.TrimSuffix(root, "/"), path.Join(projectsFolder, name), nil
	}
	if _, ok := files[imex.FormatFilename]; !ok {
		return fail(
			"%q holds neither a project nor the Global tier at %s", folder, r.Commit,
		)
	}
	if r.Project != nil {
		return fail("%q holds the Global tier, and not a project", folder)
	}
	return folder, "", nil
}

// findRestore sets the last commit of out, the unit of r. When r names a project and no
// folder, it also finds the folder of the project in files. It returns a denial for a
// folder that readable does not let the caller read.
func (s *Service) findRestore(
	ctx context.Context,
	r Restore,
	files tree,
	readable func(project.Key) bool,
	out *Restorable,
) error {
	return s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		p, err := s.projectOf(ctx, snap, r.Project)
		if err != nil {
			return err
		}
		last, err := s.readLastCommits(ctx, snap)
		if err != nil {
			return err
		}
		if p != nil && r.Folder == nil {
			if out.Path = last.folderOf(*p, files); out.Path == "" {
				return errors.Wrapf(
					query.ErrNotFound,
					"%s has no folder of the project %q. If the project had another "+
						"folder and another name then, name its folder",
					r.Commit, p.Name,
				)
			}
		}
		// A new project has no commit.
		if p != nil || out.Path == "" {
			if c, ok := last.commits[lo.FromPtr(r.Project)]; ok {
				out.Last = &c
			}
		}
		folder := out.Path
		if folder != "" && r.Folder != nil &&
			*r.Folder != path.Join(out.followed.Remote.Folder, folder) {
			// A stored commit names a folder of the tree that the Core follows, and
			// this one is in another tree.
			last, folder = lastCommits{}, *r.Folder
		}
		return last.checkRead(folder, readable)
	})
}

// Restored is what a restore did, or would do.
type Restored struct {
	session.UnitResult
	// Commit is the hash of the commit that the restore made, or "" when it changed no
	// file of the branch.
	Commit git.Hash
	// LostEdits is how many lines take back an edit in a file with a change that no
	// commit holds.
	LostEdits uint32
}

// Restore applies r with apply, then commits each file that changes on the Core's own
// branch, all in tx. A change of the Core in another file stays uncommitted. apply must
// write only in tx, and set session.UnitOptions.Restore. by is the author.
//
// Restore returns the errors of apply, and those that Commit returns for a file. It
// returns a validation error with the text "pull first" when the remote also changed
// one of the files.
func (s *Service) Restore(
	ctx context.Context,
	tx gorp.Tx,
	r Restorable,
	by user.Key,
	allowed func(resource.ID) bool,
	apply func() (session.UnitResult, error),
) (Restored, error) {
	author, err := s.authorOf(ctx, tx, by)
	if err != nil {
		return Restored{}, err
	}
	followed, err := s.cfg.Remote.Reread(ctx, tx, r.followed)
	if err != nil {
		return Restored{}, err
	}
	repo, err := s.readOwn(ctx, tx, followed)
	if err != nil {
		return Restored{}, err
	}
	var before comparison
	if r.Project != nil || r.Path == "" {
		p, err := s.projectOf(ctx, tx, r.Project)
		if err != nil {
			return Restored{}, err
		}
		if before, err = s.compareUnit(ctx, tx, repo, p, allowed); err != nil {
			return Restored{}, err
		}
	}
	res, err := apply()
	if err != nil {
		return Restored{}, err
	}
	if len(gorp.ChangesOf(tx)) == 0 {
		// The branch must not move for a restore that changes no record.
		return Restored{UnitResult: res}, nil
	}
	p, err := s.projectOf(ctx, tx, res.Owner)
	if err != nil {
		return Restored{}, err
	}
	hash, err := s.commitSince(ctx, tx, before, staged{
		repository: repo,
		branch:     followed.Remote.Branch,
		author:     author,
		message:    restoreMessage(p, r.Commit),
	}, followed, p, allowed)
	if err != nil {
		return Restored{}, err
	}
	return Restored{
		UnitResult: res,
		Commit:     hash,
		LostEdits:  before.lost(res.Lines),
	}, nil
}

// commitSince commits the files of the project p, or of the Global tier when p is nil,
// that changed since before, a comparison with the repository of c. It returns "" when
// it makes no commit.
func (s *Service) commitSince(
	ctx context.Context,
	tx gorp.Tx,
	before comparison,
	c staged,
	followed remote.Followed,
	p *project.Project,
	allowed func(resource.ID) bool,
) (git.Hash, error) {
	unit, err := s.compareUnit(ctx, tx, c.repository, p, allowed)
	if err != nil {
		return "", err
	}
	changed := unit.changedSince(before)
	if len(changed) == 0 {
		return "", nil
	}
	caught, err := s.cfg.Remote.CatchUp(ctx, tx, followed, c.author)
	if err != nil {
		return "", err
	}
	if caught.Own != followed.Own {
		if c.repository, err = s.readOwn(ctx, tx, caught); err != nil {
			return "", err
		}
		if unit, err = s.compareUnit(ctx, tx, c.repository, p, allowed); err != nil {
			return "", err
		}
	}
	c.unit = unit
	c.lines = lo.Filter(unit.lines, func(l line, _ int) bool {
		return changed.Contains(unit.identify(l))
	})
	if len(c.lines) == 0 {
		return "", nil
	}
	hash, err := s.commitLines(ctx, tx, c, allowed)
	if hash == caught.Own {
		return "", err
	}
	return hash, err
}

// identify returns text that is equal for one file in two comparisons of a unit, also
// when the project got another name between them.
func (c comparison) identify(l line) string {
	if l.File == nil || c.folder == "" {
		return identify(l.Compared)
	}
	return "core:" + below(l.File.Path, rootOf(c.files))
}

// changedSince returns what identify returns for each line of c that before does not
// have, or that before has with another text.
func (c comparison) changedSince(before comparison) set.Set[string] {
	had := lo.SliceToMap(before.lines, func(l line) (string, line) {
		return before.identify(l), l
	})
	changed := make(set.Set[string])
	for _, l := range c.lines {
		id := c.identify(l)
		was, ok := had[id]
		if !ok || !maps.Equal(was.Write, l.Write) ||
			!slices.Equal(was.Remove, l.Remove) {
			changed.Add(id)
		}
	}
	return changed
}

// lost returns how many of lines, the plan of an apply to the unit of c, take back an
// edit in a file with a line in c.
func (c comparison) lost(lines []impact.UnitLine) uint32 {
	var (
		paths   = make(set.Set[string])
		records = make(set.Set[resource.ID])
		lost    uint32
	)
	for _, l := range c.lines {
		paths.Add(pathsOf(l.Compared, c.folder)...)
		if l.File != nil {
			records.Add(l.File.Records...)
		}
	}
	for _, l := range lines {
		if l.Side == impact.UnitSideFiles ||
			lo.FromPtr(l.Choice) != impact.UnitChoiceApply {
			continue
		}
		edited := paths.Contains(fileOf(l.Path))
		if l.Record != nil {
			edited = records.Contains(*l.Record)
		}
		if edited {
			lost++
		}
	}
	return lost
}

// fileOf returns the path of the file with the record that an impact.UnitLine has at p.
func fileOf(p string) string {
	const extension = ".json"
	if file, _, ok := strings.Cut(p, extension+"#"); ok {
		return file + extension
	}
	return p
}

// restoreMessage returns the message of the commit of a restore of the project p, or of
// the Global tier when p is nil, from the commit hash.
func restoreMessage(p *project.Project, hash git.Hash) string {
	name := "the Global tier"
	if p != nil {
		name = p.Name
	}
	return fmt.Sprintf("Restored %s from %.10s", name, hash)
}
