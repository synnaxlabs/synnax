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
	"context"
	"maps"
	"path"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Commit is a commit of the changes of one unit.
type Commit struct {
	// Project is the unit, or nil for the Global tier.
	Project *project.Key
	// User is the author.
	User user.Key
	// Paths are the files to commit, as FileChange.Path names them. Nil takes each
	// added and changed file, and leaves out each removed one. An empty list takes
	// none.
	Paths []string
	// Message says what changed. It is required.
	Message string
}

// Commit stores c in tx on the Core's own branch and returns its hash. A push sends it
// to the remote. The commit follows the branch of the remote as the last fetch left it,
// so Commit first merges that branch when the two changed different files. With nothing
// to commit, it returns the head of the branch. followed is what
// remote.Service.Followed returned before tx opened.
//
// Commit returns a validation error with the text "pull first" when a file of c is a
// conflict. It returns a resource.DeniedError for a file with a record or a folder that
// allowed refuses, and an error wrapping access.ErrDenied for a file with a link to
// one, also when Paths is nil: a commit never leaves out a file without a word. It
// returns a validation error for a path with no change, and for no file in an empty
// repository. It returns an error wrapping query.ErrNotFound when the project or the
// user does not exist, and one wrapping git.ErrMoved when the remote changed after
// Followed.
func (s *Service) Commit(
	ctx context.Context,
	tx gorp.Tx,
	followed remote.Followed,
	c Commit,
	allowed func(resource.ID) bool,
) (git.Hash, error) {
	author, err := s.authorOf(ctx, tx, c.User)
	if err != nil {
		return "", err
	}
	p, err := s.projectOf(ctx, tx, c.Project)
	if err != nil {
		return "", err
	}
	if followed, err = s.cfg.Remote.Reread(ctx, tx, followed); err != nil {
		return "", err
	}
	if followed, err = s.cfg.Remote.CatchUp(ctx, tx, followed, author); err != nil {
		return "", err
	}
	r, err := s.readOwn(ctx, tx, followed)
	if err != nil {
		return "", err
	}
	unit, err := s.compareUnit(ctx, tx, r, p, allowed)
	if err != nil {
		return "", err
	}
	lines, err := c.pick(unit.lines)
	if err != nil {
		return "", err
	}
	return s.commitLines(ctx, tx, staged{
		repository: r,
		unit:       unit,
		lines:      lines,
		branch:     followed.Remote.Branch,
		author:     author,
		message:    c.Message,
	}, allowed)
}

// readOwn reads the branch f as tx holds it, with the branch of the Core as its head:
// the one that a commit goes on, and that CatchUp can leave as it was.
func (s *Service) readOwn(
	ctx context.Context,
	tx gorp.Tx,
	f remote.Followed,
) (*repository, error) {
	r, err := s.readRepository(ctx, tx, f)
	if err != nil {
		return nil, err
	}
	r.head = r.own
	return r, nil
}

// staged is a commit of lines, which are lines of unit, on branch. The head of
// repository is the head of branch.
type staged struct {
	repository *repository
	unit       comparison
	lines      []line
	branch     string
	author     git.Author
	message    string
}

// commitLines makes the commit c in tx and returns its hash, or the head of the branch
// when c changes nothing. It returns the errors that Commit documents for a file.
func (s *Service) commitLines(
	ctx context.Context,
	tx gorp.Tx,
	c staged,
	allowed func(resource.ID) bool,
) (git.Hash, error) {
	// An error that names a file comes after the check that the person can see it.
	for _, l := range c.lines {
		if err := s.refuse(ctx, tx, allowed, l); err != nil {
			return "", err
		}
		if l.hiddenLink() {
			return "", errors.Wrapf(
				access.ErrDenied,
				"%s links to a record that %s cannot retrieve", l.Path, c.author.Name,
			)
		}
	}
	if err := checkConflicts(c.lines); err != nil {
		return "", err
	}
	change, err := c.unit.changeOf(c.repository, c.lines)
	if err != nil {
		return "", err
	}
	change.Author, change.Message = c.author, c.message
	return s.cfg.Git.NewWriter(tx).Commit(ctx, c.branch, change)
}

// projectOf returns the project with key, or nil for the Global tier when key is nil.
func (s *Service) projectOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key *project.Key,
) (*project.Project, error) {
	if key == nil {
		return nil, nil
	}
	var p project.Project
	if err := s.cfg.Project.NewRetrieve().
		Where(project.MatchKeys(*key)).
		Entry(&p).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return &p, nil
}

// authorOf returns the user with key as the author of a commit.
func (s *Service) authorOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key user.Key,
) (git.Author, error) {
	var u user.User
	if err := s.cfg.User.NewRetrieve().
		Where(user.MatchKeys(key)).
		Entry(&u).
		Exec(ctx, snap); err != nil {
		return git.Author{}, err
	}
	return git.Author{Name: u.Name, Email: key.String() + emailDomain}, nil
}

// pick returns the lines that c commits.
func (c Commit) pick(lines []line) ([]line, error) {
	picked := make([]line, 0, len(lines))
	if c.Paths == nil {
		picked = lo.Filter(lines, func(l line, _ int) bool {
			return l.change.Kind != ChangeKindRemoved
		})
	}
	v := validate.New()
	for _, p := range lo.Uniq(c.Paths) {
		l, ok := lo.Find(lines, func(l line) bool { return l.Path == p })
		v.Ternaryf("paths", !ok, "%s has no change to commit", p)
		picked = append(picked, l)
	}
	if err := v.Error(); err != nil {
		return nil, err
	}
	return picked, nil
}

// checkConflicts returns errPullFirst when one of lines is a conflict.
func checkConflicts(lines []line) error {
	conflicts := lo.FilterMap(lines, func(l line, _ int) (string, bool) {
		return l.Path, l.change.Conflict
	})
	if len(conflicts) == 0 {
		return nil
	}
	return errors.Wrapf(
		errPullFirst, "Git has another change of %s", strings.Join(conflicts, ", "),
	)
}

// changeOf returns what a commit of lines, which are lines of c, writes and removes.
func (c comparison) changeOf(r *repository, lines []line) (git.Change, error) {
	files, removed := make(tree), []string(nil)
	for _, l := range lines {
		maps.Copy(files, l.Write)
		removed = append(removed, l.Remove...)
	}
	// Two lines can change the file of one folder: its name and its rule.
	for _, l := range lines {
		if text, ok := l.Write[l.Path]; ok {
			files[l.Path] = text
		} else {
			delete(files, l.Path)
		}
	}
	if len(lines) > 0 {
		if err := c.addHeaders(r, files); err != nil {
			return git.Change{}, err
		}
	}
	kept := r.head.inUse(files, removed)
	for _, l := range lines {
		if l.File != nil && path.Base(l.Path) == imex.FolderFilename &&
			!kept.Contains(path.Dir(l.Path)) {
			return git.Change{}, errors.Wrapf(
				validate.ErrValidation,
				"%s needs a file of a channel in its folder too", l.Path,
			)
		}
	}
	removed = append(removed, emptied(kept, removed)...)
	for i, p := range removed {
		removed[i] = path.Join(r.folder, p)
	}
	return git.Change{Files: files.in(r.folder), Removed: removed}, nil
}

// addHeaders adds to files the two files without which no apply reads the unit, when
// the branch lacks them: the one of the tree and the one of the project. It returns a
// validation error when another folder of the branch has the name of the project.
func (c comparison) addHeaders(r *repository, files tree) error {
	header := path.Join(c.folder, projectFile)
	for _, f := range c.files {
		at := f.Path
		if len(f.Records) > 0 && f.Records[0].Type == resource.TypeProject {
			at = header
		} else if at != imex.FormatFilename {
			continue
		}
		if _, ok := r.head[at]; ok {
			continue
		}
		text, err := f.Content()
		if err != nil {
			return err
		}
		files[at] = text
	}
	text, ok := files[header]
	if !ok || c.folder == "" {
		return nil
	}
	for _, folder := range r.head.projects(nameOf(text)) {
		if folder != c.folder {
			return errors.Wrapf(
				validate.ErrValidation,
				"%s in Git also names a project %q. Commit the new name of that "+
					"project first, or remove its folder in Git",
				path.Join(folder, projectFile), nameOf(text),
			)
		}
	}
	return nil
}
