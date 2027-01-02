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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
)

// CheckFolder returns an error wrapping access.ErrDenied when a project that readable
// refuses last applied from folder, and none that it allows did. An apply from the
// folder makes it one of another project, and whoever can retrieve that project can
// then read what Git has there.
func (s *Service) CheckFolder(
	ctx context.Context,
	snap gorp.Snapshot,
	folder string,
	readable func(project.Key) bool,
) error {
	last, err := s.readLastCommits(ctx, snap)
	if err != nil {
		return err
	}
	if visible, hidden := last.appliedFrom(folder, readable); visible || !hidden {
		return nil
	}
	return errors.Wrapf(
		access.ErrDenied,
		"%s is the folder of a project that the caller cannot retrieve", folder,
	)
}

// checkRead returns an error wrapping access.ErrDenied when no project that readable
// allows last applied from folder, since the Core cannot tell whose files Git has
// there. It returns nil for the Global tier, and when readable allows every project.
func (l lastCommits) checkRead(
	folder string,
	readable func(project.Key) bool,
) error {
	// No policy names the zero key, so only one that covers every project allows it.
	if folder == "" || readable(project.Key{}) {
		return nil
	}
	if visible, _ := l.appliedFrom(folder, readable); visible {
		return nil
	}
	return errors.Wrapf(
		access.ErrDenied,
		"no project that the caller can retrieve last applied from %s. To read it, the "+
			"caller must be able to retrieve every project",
		folder,
	)
}

// appliedFrom reports whether a project that readable allows last applied from folder,
// and whether one that it refuses did.
func (l lastCommits) appliedFrom(
	folder string,
	readable func(project.Key) bool,
) (visible, hidden bool) {
	for key, c := range l.commits {
		if c.Project == nil || c.Path != folder {
			continue
		}
		if readable(key) {
			visible = true
		} else {
			hidden = true
		}
	}
	return visible, hidden
}
