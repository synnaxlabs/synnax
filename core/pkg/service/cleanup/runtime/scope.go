// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// channelsOf returns the channels that store data and that each of rules applies to, by
// the key of the rule. The nearest rule applies to a channel: its own, then that of its
// folder, of each folder above, of its project, and of the whole Core. Of two rules
// with one target, the last applies.
func (s *Service) channelsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	rules []cleanup.Rule,
) (map[cleanup.Key]channel.Keys, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchVirtual(false)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	paths, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	// The zero ID stands for the whole Core.
	byTarget := make(map[resource.ID]cleanup.Key, len(rules))
	for _, r := range rules {
		byTarget[lo.FromPtr(r.Target)] = r.Key
	}
	of := make(map[cleanup.Key]channel.Keys, len(rules))
	for i, ch := range channels {
		if rule, ok := nearest(byTarget, ch, paths[i]); ok {
			of[rule] = append(of[rule], ch.Key())
		}
	}
	return of, nil
}

func nearest(
	byTarget map[resource.ID]cleanup.Key,
	ch channel.Channel,
	path channel.Path,
) (cleanup.Key, bool) {
	if k, ok := byTarget[ch.ResourceID()]; ok {
		return k, true
	}
	for _, g := range slices.Backward(path.Folders) {
		if k, ok := byTarget[group.ResourceID(g.Key)]; ok {
			return k, true
		}
	}
	if k, ok := byTarget[project.ResourceID(path.Project)]; ok {
		return k, true
	}
	k, ok := byTarget[resource.ID{}]
	return k, ok
}
