// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package configuration attaches the configuration of the Core to ranges: the commit
// that each unit last applied. A unit is one project, or the Global tier.
package configuration

import (
	"cmp"
	"context"
	"path"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for creating a Service.
type ServiceConfig struct {
	// DB stores the records of the other services.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Ranger stores the ranges.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Project stores the projects, each of which is a unit.
	//
	// [REQUIRED]
	Project *project.Service
	// Commit stores the commit that each unit last applied.
	//
	// [REQUIRED]
	Commit *commit.Service
	// Git keeps the commits that a range records.
	//
	// [REQUIRED]
	Git *git.Service
	// Remote stores the Git repository that the Core follows, and the folder of the
	// configuration in it.
	//
	// [REQUIRED]
	Remote *remote.Service
	// MaxFetch is how long an attach waits for the Git host in total. The Python client
	// gives up on a request after 5 seconds, which ends the attach.
	//
	// [OPTIONAL] - Defaults to 4 seconds.
	MaxFetch time.Duration
	// Clock gives the time of each attach.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Project = override.Nil(c.Project, other.Project)
	c.Commit = override.Nil(c.Commit, other.Commit)
	c.Git = override.Nil(c.Git, other.Git)
	c.Remote = override.Nil(c.Remote, other.Remote)
	c.MaxFetch = override.Numeric(c.MaxFetch, other.MaxFetch)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("ranger", c.Ranger)
	v.NotNil("project", c.Project)
	v.NotNil("commit", c.Commit)
	v.NotNil("git", c.Git)
	v.NotNil("remote", c.Remote)
	v.Positive("max_fetch", c.MaxFetch)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service attaches the configuration of the Core to ranges.
type Service struct {
	cfg ServiceConfig
}

// NewService returns a Service. It returns a validation error when the configuration
// is invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{MaxFetch: 4 * time.Second, Clock: xtime.Real}, cfgs...,
	)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Prepared says, by hash, why the Core could not fetch a commit. Prepare makes it.
type Prepared map[git.Hash]string

// Prepare fetches the commit of each unit that the Core does not hold. It waits for the
// network, for at most ServiceConfig.MaxFetch in total, so call it outside a
// transaction. A failed fetch is no error: Attach warns of it.
func (s *Service) Prepare(ctx context.Context) (Prepared, error) {
	var commits []commit.Commit
	if err := s.cfg.Commit.NewRetrieve().
		Entries(&commits).
		Exec(ctx, s.cfg.DB); err != nil {
		return nil, err
	}
	missing, err := s.missing(ctx, s.cfg.DB, commits)
	if err != nil || len(missing) == 0 {
		return nil, err
	}
	fetchCtx, cancel := context.WithTimeoutCause(ctx, s.cfg.MaxFetch, errors.Newf(
		"the Git host needed more than %s for the commits of this Core", s.cfg.MaxFetch,
	))
	defer cancel()
	failures, err := s.cfg.Remote.FetchCommits(fetchCtx, missing...)
	if err = errors.Combine(
		errors.Skip(err, query.ErrNotFound), ctx.Err(),
	); err != nil {
		return nil, err
	}
	return failures, nil
}

// missing returns the hash of each of commits that the Core does not hold.
func (s *Service) missing(
	ctx context.Context,
	snap gorp.Snapshot,
	commits []commit.Commit,
) ([]git.Hash, error) {
	return s.cfg.Git.NewReader(snap).Missing(
		ctx,
		lo.UniqMap(commits, func(c commit.Commit, _ int) git.Hash { return c.Hash })...,
	)
}

// Attach stores the commit that each unit last applied on the range with the given key,
// in place of the configuration that the range had. p comes from a Prepare just before.
// Attach returns one warning for each unit that has applied no commit. On a Core that
// follows a repository, it also returns one for each unit whose commit the Core lacks.
// It returns an error wrapping validate.ErrValidation when no unit has applied a
// commit, and one wrapping query.ErrNotFound when no range has the key.
func (s *Service) Attach(
	ctx context.Context,
	tx gorp.Tx,
	key ranger.Key,
	p Prepared,
) ([]ranger.AttachWarning, error) {
	var (
		commits  []commit.Commit
		projects []project.Project
		followed remote.Remote
	)
	if err := s.cfg.Commit.NewRetrieve().Entries(&commits).Exec(ctx, tx); err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"nothing on this Core has applied a commit, so there is no configuration "+
				"to attach",
		)
	}
	if err := s.cfg.Project.NewRetrieve().
		Entries(&projects).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	// A Core can apply a commit but follow no repository. It then cannot know where the
	// configuration is in the repository, so the folders start at the configuration.
	err := s.cfg.Remote.NewRetrieve().Entry(&followed).Exec(ctx, tx)
	if errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	follows := err == nil
	units := unitCommits(commits, followed.Folder)
	if err := s.cfg.Ranger.NewWriter(tx).AttachConfiguration(
		ctx,
		key,
		ranger.Configuration{
			Time:    telem.NewTimeStamp(s.cfg.Clock.Now()),
			Commits: units,
		},
	); err != nil {
		return nil, err
	}
	res := warnings(projects, commits)
	if !follows {
		return res, nil
	}
	missing, err := s.missing(ctx, tx, commits)
	if err != nil {
		return nil, err
	}
	return append(res, missingWarnings(units, missing, p)...), nil
}

// unitCommits returns the commits as a range stores them, with the folder of each unit
// from the root of the repository, which holds the configuration in folder. The Global
// tier comes first, then the projects in the order of their folders.
func unitCommits(commits []commit.Commit, folder string) []ranger.UnitCommit {
	units := lo.Map(commits, func(c commit.Commit, _ int) ranger.UnitCommit {
		return ranger.UnitCommit{
			Project: c.Project,
			Hash:    c.Hash,
			Path:    path.Join(folder, c.Path),
		}
	})
	slices.SortFunc(units, func(a, b ranger.UnitCommit) int {
		if global := a.Project == nil; global != (b.Project == nil) {
			if global {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Path, b.Path)
	})
	return units
}

// warnings returns a warning for the Global tier and for each of projects that has none
// of commits.
func warnings(
	projects []project.Project,
	commits []commit.Commit,
) []ranger.AttachWarning {
	var (
		res     []ranger.AttachWarning
		applied = make(set.Set[project.Key], len(commits))
		global  bool
	)
	for _, c := range commits {
		if c.Project == nil {
			global = true
		} else {
			applied.Add(*c.Project)
		}
	}
	if !global {
		res = append(res, noCommit(nil))
	}
	for _, p := range projects {
		if !applied.Contains(p.Key) {
			res = append(res, noCommit(&p.Key))
		}
	}
	return res
}

func noCommit(p *project.Key) ranger.AttachWarning {
	return ranger.AttachWarning{Variant: ranger.NoCommitAttachWarning{Project: p}}
}

// missingWarnings returns a warning for each of units whose commit is one of missing.
func missingWarnings(
	units []ranger.UnitCommit,
	missing []git.Hash,
	p Prepared,
) []ranger.AttachWarning {
	var res []ranger.AttachWarning
	for _, u := range units {
		if !slices.Contains(missing, u.Hash) {
			continue
		}
		res = append(res, ranger.AttachWarning{
			Variant: ranger.CommitMissingAttachWarning{
				Project: u.Project,
				Hash:    u.Hash,
				Reason: cmp.Or(p[u.Hash], "It was applied during the attach. Attach "+
					"the configuration again."),
			},
		})
	}
	return res
}
