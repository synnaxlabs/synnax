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
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

// The reasons why the Core did not compare a unit with its commit. None holds the text
// of an error, which can name a record that the caller cannot retrieve.
const (
	appliedMeanwhile = "It was applied during the attach. Attach the configuration again."
	outOfTime        = "The attach had no time left for it. Attach the configuration " +
		"again."
	noFolder = "Its commit does not have the folder of the configuration. Check " +
		"the folder of the Git remote."
	compareFailed = "The Core could not compare it. The log of the Core says why."
)

// Prepared is what Prepare found for an Attach.
type Prepared struct {
	// failures says, by hash, why the Core could not fetch a commit.
	failures map[git.Hash]string
	// comparisons are the results for the units that Prepare looked at.
	comparisons map[commit.Key]comparison
	// drifted are the running tasks of each unit whose config changed since their
	// deploy. The zero key is the Global tier.
	drifted map[project.Key][]task.Key
}

// comparison is what the compare of a unit with its last commit found.
type comparison struct {
	// commit is the commit that the unit had then.
	commit commit.Commit
	// modified reports whether the records differ from commit. It is nil when no
	// compare gave an answer, and reason then says why.
	modified *bool
	reason   string
}

// of returns the comparison of the unit of c. A unit that applied a commit since, also
// the same one again, has no result.
func (p Prepared) of(c commit.Commit) comparison {
	if found, ok := p.comparisons[c.Key]; ok && found.commit.Hash == c.Hash &&
		found.commit.Path == c.Path && found.commit.Time == c.Time {
		return found
	}
	return comparison{commit: c, reason: appliedMeanwhile}
}

// Prepare does the slow work of an attach. It fetches the commit of each unit that the
// Core does not hold, compares the records of each unit with its commit, and finds the
// running tasks whose config changed since their deploy. It waits for the network and
// reads every record, for about ServiceConfig.MaxPrepare in total, so call it outside a
// transaction. A failed fetch or compare is no error: Attach warns of it.
func (s *Service) Prepare(ctx context.Context) (Prepared, error) {
	var (
		p       Prepared
		commits []commit.Commit
		end     = s.cfg.Clock.Now().Add(s.cfg.MaxPrepare)
	)
	err := s.cfg.Commit.NewRetrieve().Entries(&commits).Exec(ctx, s.cfg.DB)
	if err != nil || len(commits) == 0 {
		return Prepared{}, err
	}
	sortCommits(commits)
	if p.failures, err = s.fetch(ctx, commits); err != nil {
		return Prepared{}, err
	}
	if p.drifted, err = s.drifted(ctx); err != nil {
		return Prepared{}, err
	}
	p.comparisons = make(map[commit.Key]comparison, len(commits))
	for _, c := range commits {
		// A compare does not stop in the middle, so the limit counts between them.
		found := comparison{commit: c, reason: outOfTime}
		if s.cfg.Clock.Now().Before(end) {
			if found, err = s.compare(ctx, c.Project); err != nil {
				return Prepared{}, err
			}
		}
		p.comparisons[c.Key] = found
	}
	return p, nil
}

// fetch fetches each of commits that the Core does not hold. It says, by hash, why it
// could not fetch one.
func (s *Service) fetch(
	ctx context.Context,
	commits []commit.Commit,
) (map[git.Hash]string, error) {
	missing, err := s.missing(ctx, s.cfg.DB, commits)
	if err != nil || len(missing) == 0 {
		return nil, err
	}
	fetchCtx, cancel := context.WithTimeoutCause(ctx, s.cfg.MaxFetch, errors.Newf(
		"the Git host needed more than %s for the commits of this Core", s.cfg.MaxFetch,
	))
	defer cancel()
	failures, err := s.cfg.Remote.FetchCommits(fetchCtx, missing...)
	err = errors.Combine(errors.Skip(err, query.ErrNotFound), ctx.Err())
	if err != nil {
		return nil, err
	}
	return failures, nil
}

// compare compares the records of the project p, or the global records when p is nil,
// with the last commit of the unit, both in one snapshot. It returns an error only when
// ctx ends.
func (s *Service) compare(ctx context.Context, p *project.Key) (comparison, error) {
	var found comparison
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.cfg.Commit.NewRetrieve().
			Where(commit.MatchUnit(p)).
			Entry(&found.commit).
			Exec(ctx, snap); err != nil {
			return err
		}
		modified, err := s.cfg.Unit.Modified(ctx, snap, p)
		if err == nil {
			found.modified = &modified
		}
		return err
	})
	switch {
	case ctx.Err() != nil:
		return comparison{}, ctx.Err()
	case errors.Is(err, unit.ErrNoFolder):
		found.reason = noFolder
	case errors.Is(err, query.ErrNotFound):
		// The unit has no commit any more, the Core does not hold it, or the Core
		// follows no repository. Attach answers each of these itself.
	case err != nil:
		found.reason = compareFailed
		s.cfg.L.Error(
			"failed to compare a unit with its commit for an attach",
			zap.Stringer("unit", found.commit.Key),
			zap.String("commit", found.commit.Hash),
			zap.Error(err),
		)
	}
	return found, nil
}

// drifted returns, by unit, the running tasks whose stored config or rack changed since
// their deploy. A record that the config of a task uses, such as a device, changes it
// too. It leaves out internal tasks.
func (s *Service) drifted(ctx context.Context) (map[project.Key][]task.Key, error) {
	var (
		tasks    []task.Task
		statuses []*task.Status
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if err = s.cfg.Task.NewRetrieve().
			Where(task.MatchInternal(false)).
			Entries(&tasks).
			Exec(ctx, snap); err != nil {
			return err
		}
		statuses, err = s.cfg.Status.Join[task.StatusDetails](ctx, snap, lo.Map(
			tasks,
			func(t task.Task, _ int) resource.ID { return t.ResourceID() },
		))
		return err
	}); err != nil {
		return nil, err
	}
	res := make(map[project.Key][]task.Key)
	for i, t := range tasks {
		if task.Drifted(t, statuses[i]) {
			p := lo.FromPtr(t.Project)
			res[p] = append(res[p], t.Key)
		}
	}
	return res, nil
}
