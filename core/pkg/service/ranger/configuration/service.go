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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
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
	// Remote stores the Git repository that the Core follows, and the folder of the
	// configuration in it.
	//
	// [REQUIRED]
	Remote *remote.Service
	// Clock gives the time of each attach.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Project = override.Nil(c.Project, other.Project)
	c.Commit = override.Nil(c.Commit, other.Commit)
	c.Remote = override.Nil(c.Remote, other.Remote)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("ranger", c.Ranger)
	v.NotNil("project", c.Project)
	v.NotNil("commit", c.Commit)
	v.NotNil("remote", c.Remote)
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
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Attach stores the commit that each unit last applied on the range with the given key,
// in place of the configuration that the range had. It returns one warning for each
// unit that has applied no commit. It returns an error wrapping
// validate.ErrValidation when no unit has applied a commit, and one wrapping
// query.ErrNotFound when no range has the key.
func (s *Service) Attach(
	ctx context.Context,
	tx gorp.Tx,
	key ranger.Key,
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
	if err := s.cfg.Remote.NewRetrieve().
		Entry(&followed).
		Exec(ctx, tx); errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	if err := s.cfg.Ranger.NewWriter(tx).AttachConfiguration(
		ctx,
		key,
		ranger.Configuration{
			Time:    telem.NewTimeStamp(s.cfg.Clock.Now()),
			Commits: unitCommits(commits, followed.Folder),
		},
	); err != nil {
		return nil, err
	}
	return warnings(projects, commits), nil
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
