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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// ErrNoFolder is returned when the last commit of a unit has no file in the folder of
// the unit. That happens when a person changes the folder of the remote after it.
var ErrNoFolder = errors.Wrap(
	query.ErrNotFound, "the commit does not have the folder of the unit",
)

// Modified reports whether the records of the project p, or the global records when p
// is nil, differ from the commit that the unit last applied or pushed. A record that
// has no file in the commit is a difference. Modified asks no host.
//
// It returns ErrNoFolder when the commit does not have the folder of the unit. It
// returns another error wrapping query.ErrNotFound when the Core has no remote or does
// not hold the commit, or when the unit has none.
func (s *Service) Modified(
	ctx context.Context,
	snap gorp.Snapshot,
	p *project.Key,
) (bool, error) {
	var (
		followed remote.Remote
		last     commit.Commit
		units    = session.Units{Global: true}
	)
	if p != nil {
		units = session.Units{Projects: []project.Key{*p}}
	}
	if err := s.cfg.Remote.NewRetrieve().Entry(&followed).Exec(ctx, snap); err != nil {
		return false, err
	}
	if err := s.cfg.Commit.NewRetrieve().
		Where(commit.MatchUnit(p)).
		Entry(&last).
		Exec(ctx, snap); err != nil {
		return false, err
	}
	stored, err := readTree(
		ctx, s.cfg.Git.NewReader(snap), last.Hash, followed.Folder, last.Path,
	)
	if err != nil {
		return false, err
	}
	if len(stored) == 0 {
		return false, ErrNoFolder
	}
	if p == nil {
		stored = stored.unit("")
	}
	files, _, err := s.cfg.Applier.Export(ctx, snap, units, nil)
	if err != nil {
		return false, err
	}
	compared, err := s.cfg.Applier.Compare(
		ctx, snap, files, last.Path, stored.in(last.Path),
	)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(compared, func(f session.Compared) bool {
		return !f.Equal
	}), nil
}
