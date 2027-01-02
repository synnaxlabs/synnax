// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package configuration

import (
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/set"
)

// warnings returns the warnings of an attach of commits. follows reports whether the
// Core follows a repository.
func (s *Service) warnings(
	ctx context.Context,
	snap gorp.Snapshot,
	commits []commit.Commit,
	follows bool,
	p Prepared,
) ([]ranger.AttachWarning, error) {
	var (
		projects []project.Project
		missing  []git.Hash
	)
	err := s.cfg.Project.NewRetrieve().Entries(&projects).Exec(ctx, snap)
	if err != nil {
		return nil, err
	}
	if follows {
		if missing, err = s.missing(ctx, snap, commits); err != nil {
			return nil, err
		}
	}
	res := noCommits(projects, commits)
	for _, c := range commits {
		if follows {
			if v := p.warningOf(c, missing); v != nil {
				res = append(res, ranger.AttachWarning{Variant: v})
			}
		}
		if tasks := p.drifted[lo.FromPtr(c.Project)]; len(tasks) > 0 {
			res = append(res, ranger.AttachWarning{
				Variant: ranger.ChangedSinceDeployAttachWarning{
					Project: c.Project, Tasks: tasks,
				},
			})
		}
	}
	return res, nil
}

// warningOf returns the warning for the unit that last applied c, or nil when its
// records are the ones of c. missing are the commits that the Core does not hold.
func (p Prepared) warningOf(
	c commit.Commit,
	missing []git.Hash,
) ranger.AttachWarningVariant {
	found := p.of(c)
	switch {
	case slices.Contains(missing, c.Hash):
		return ranger.CommitMissingAttachWarning{
			Project: c.Project,
			Hash:    c.Hash,
			Reason:  cmp.Or(p.failures[c.Hash], appliedMeanwhile),
		}
	case found.modified == nil:
		return ranger.NotComparedAttachWarning{
			Project: c.Project, Reason: cmp.Or(found.reason, appliedMeanwhile),
		}
	case *found.modified:
		return ranger.ModifiedAttachWarning{Project: c.Project}
	default:
		return nil
	}
}

// noCommits returns a warning for the Global tier and for each of projects that has
// none of commits.
func noCommits(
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
