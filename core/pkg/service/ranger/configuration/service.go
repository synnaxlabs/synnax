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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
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
	// Unit compares the records of a unit with its commit.
	//
	// [REQUIRED]
	Unit *unit.Service
	// Task stores the tasks, whose configs belong to a unit.
	//
	// [REQUIRED]
	Task *task.Service
	// Status says which config each task runs.
	//
	// [REQUIRED]
	Status *status.Service
	// MaxPrepare is how long Prepare takes in total. It starts no compare of a unit
	// after it. The Python client gives up on a request after 5 seconds, which ends the
	// attach.
	//
	// [OPTIONAL] - Defaults to 4 seconds.
	MaxPrepare time.Duration
	// MaxFetch is how much of MaxPrepare can go to the wait for the Git host.
	//
	// [OPTIONAL] - Defaults to 3 seconds.
	MaxFetch time.Duration
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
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
	c.Unit = override.Nil(c.Unit, other.Unit)
	c.Task = override.Nil(c.Task, other.Task)
	c.Status = override.Nil(c.Status, other.Status)
	c.MaxPrepare = override.Numeric(c.MaxPrepare, other.MaxPrepare)
	c.MaxFetch = override.Numeric(c.MaxFetch, other.MaxFetch)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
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
	v.NotNil("unit", c.Unit)
	v.NotNil("task", c.Task)
	v.NotNil("status", c.Status)
	v.Positive("max_prepare", c.MaxPrepare)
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
	cfg, err := config.New(ServiceConfig{
		MaxPrepare: 4 * time.Second,
		MaxFetch:   3 * time.Second,
		Clock:      xtime.Real,
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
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
// in place of the configuration that the range had, and whether the records of the unit
// differed from it. p comes from a Prepare just before.
//
// Attach returns one warning for each unit that has applied no commit, and one for each
// other unit with tasks that run an older config. On a Core that follows a repository,
// it also returns one for each unit whose commit the Core lacks, whose records differ
// from its commit, or that the Core could not compare.
//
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
	sortCommits(commits)
	// A Core can apply a commit but follow no repository. It then cannot know where the
	// configuration is in the repository, so the folders start at the configuration.
	err := s.cfg.Remote.NewRetrieve().Entry(&followed).Exec(ctx, tx)
	if errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	follows := err == nil
	if err = s.cfg.Ranger.NewWriter(tx).AttachConfiguration(
		ctx,
		key,
		ranger.Configuration{
			Time:    telem.NewTimeStamp(s.cfg.Clock.Now()),
			Commits: unitCommits(commits, followed.Folder, p),
		},
	); err != nil {
		return nil, err
	}
	return s.warnings(ctx, tx, commits, follows, p)
}

// sortCommits puts the Global tier first, then the projects in the order of their
// folders.
func sortCommits(commits []commit.Commit) {
	slices.SortFunc(commits, func(a, b commit.Commit) int {
		if global := a.Project == nil; global != (b.Project == nil) {
			if global {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Path, b.Path)
	})
}

// unitCommits returns the commits as a range stores them, with the folder of each unit
// from the root of the repository, which holds the configuration in folder.
func unitCommits(
	commits []commit.Commit,
	folder string,
	p Prepared,
) []ranger.UnitCommit {
	return lo.Map(commits, func(c commit.Commit, _ int) ranger.UnitCommit {
		return ranger.UnitCommit{
			Project:  c.Project,
			Hash:     c.Hash,
			Path:     path.Join(folder, c.Path),
			Modified: p.of(c).modified,
		}
	})
}
