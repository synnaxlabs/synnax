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
	"encoding/json/v2"
	"path"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

const (
	// projectFile is the file in the folder of a project that names the project.
	projectFile = "project.json"
	// emailDomain ends the email address of an author. A Git host takes authors with
	// one address for one person, so each user has another.
	emailDomain = "@synnax.local"
)

// Push sends the commits of the Core to the remote as the user by, the way that
// remote.Service.Push does. When the followed branch takes them, the pushed commit
// becomes the commit of each unit that the push changed. A unit keeps its old commit
// when the branch held another change of it, because the next pull needs that commit to
// find the change.
//
// Push returns an error wrapping query.ErrNotFound when the Core has no such user or no
// remote.
func (s *Service) Push(ctx context.Context, by user.Key) (remote.Push, error) {
	var u user.User
	if err := s.cfg.User.NewRetrieve().
		Where(user.MatchKeys(by)).
		Entry(&u).
		Exec(ctx, s.cfg.DB); err != nil {
		return remote.Push{}, err
	}
	author := git.Author{Name: u.Name, Email: by.String() + emailDomain}
	return s.cfg.Remote.Push(ctx, author, func(
		ctx context.Context, tx gorp.Tx, taken remote.Taken,
	) error {
		return s.storeCommits(ctx, tx, by, taken)
	})
}

// storeCommits stores taken.To as the commit of each unit that Push names.
func (s *Service) storeCommits(
	ctx context.Context,
	tx gorp.Tx,
	by user.Key,
	taken remote.Taken,
) error {
	var (
		commits  []commit.Commit
		projects []project.Project
	)
	if err := s.cfg.Commit.NewRetrieve().Entries(&commits).Exec(ctx, tx); err != nil {
		return err
	}
	if err := s.cfg.Project.NewRetrieve().
		Entries(&projects).
		Exec(ctx, tx); err != nil {
		return err
	}
	p := push{Taken: taken, git: s.cfg.Git.NewReader(tx), claimed: set.New[string]()}
	// The zero key is the one of the Global tier.
	stored := make(map[project.Key]*commit.Commit, len(commits))
	for i, c := range commits {
		var key project.Key
		if c.Project != nil {
			key = *c.Project
			p.claimed.Add(c.Path)
		}
		stored[key] = &commits[i]
	}
	var err error
	if p.before, err = p.projects(ctx, taken.From); err != nil {
		return err
	}
	if p.after, err = p.projects(ctx, taken.To); err != nil {
		return err
	}
	w := s.cfg.Commit.NewWriter(tx)
	store := func(unit *project.Project, last *commit.Commit) error {
		folder, moves, err := p.next(ctx, unit, last)
		if err != nil || !moves {
			return err
		}
		c := commit.Commit{Hash: taken.To, Path: folder, User: &by}
		if unit != nil {
			c.Project = &unit.Key
		}
		return w.Set(ctx, &c)
	}
	if err = store(nil, stored[project.Key{}]); err != nil {
		return err
	}
	for i := range projects {
		if err = store(&projects[i], stored[projects[i].Key]); err != nil {
			return err
		}
	}
	return nil
}

// push is a push that the followed branch took, with what the two commits hold. Each
// path of a unit starts at the folder of the configuration.
type push struct {
	remote.Taken
	git git.Reader
	// before and after are the folders of the projects at From and at To, by the name
	// of the project.
	before, after map[string][]string
	// claimed are the folders of the projects at their stored commits.
	claimed set.Set[string]
}

// projects returns the folder of each project at the commit hash, by the name in its
// file. It leaves out a file that names no project, which an apply reports.
func (p push) projects(
	ctx context.Context,
	hash git.Hash,
) (map[string][]string, error) {
	folders := make(map[string][]string)
	if hash == "" {
		return folders, nil
	}
	files, err := p.git.ChildFiles(
		ctx, hash, path.Join(p.Folder, projectsFolder), projectFile,
	)
	if err != nil {
		return nil, err
	}
	for folder, content := range files {
		var named struct {
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(content), &named) != nil || named.Name == "" {
			continue
		}
		folders[named.Name] = append(
			folders[named.Name], path.Join(projectsFolder, folder),
		)
	}
	return folders, nil
}

// next returns the folder of unit at To, and whether To becomes its stored commit. unit
// is nil for the Global tier, and last for a unit with no stored commit.
func (p push) next(
	ctx context.Context,
	unit *project.Project,
	last *commit.Commit,
) (folder string, moves bool, err error) {
	version := func(hash git.Hash, folder string) (git.Hash, error) {
		if hash == "" {
			return "", nil
		}
		return p.git.Version(ctx, folderOf(unit == nil, hash, p.Folder, folder))
	}
	var base git.Hash
	if last != nil {
		folder = last.Path
		base, err = version(last.Hash, folder)
		if errors.Is(err, query.ErrNotFound) {
			// An apply can name a commit that the Core never fetched.
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
	}
	var before, after git.Hash
	if unit == nil || last != nil {
		if before, err = version(p.From, folder); err != nil || before != base {
			return "", false, err
		}
		if after, err = version(p.To, folder); err != nil {
			return "", false, err
		}
	}
	if unit == nil {
		return folder, after != "" && after != before, nil
	}
	named := p.after[unit.Name]
	if after != "" {
		// When only another folder has the name, a person has to say which one it is.
		isNamed := len(named) == 0 || slices.Contains(named, folder)
		return folder, isNamed && after != before, nil
	}
	if len(named) != 1 || p.claimed.Contains(named[0]) ||
		last == nil && len(p.before[unit.Name]) > 0 {
		return "", false, nil
	}
	folder = named[0]
	before, err = version(p.From, folder)
	return folder, before == "", err
}
