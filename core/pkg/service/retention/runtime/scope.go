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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
)

// Applied is a rule with the channels that it applies to.
type Applied struct {
	// Rule is the rule.
	Rule retention.Rule `json:"rule"`
	// Channels are the keys of the channels.
	Channels channel.Keys `json:"channels"`
}

// channelsOf returns the channels that store data and that each of rules applies to, by
// the key of the rule. The nearest rule applies to a channel: its own, then that of its
// folder, of each folder above, of its project, and of the whole Core.
func (s *Service) channelsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	rules []retention.Rule,
) (map[retention.Key]channel.Keys, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchVirtual(false)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return groupByRule(ctx, snap, rules, channels)
}

// Applied returns the rules that apply to the channels with the given keys, each with
// its channels in the order of keys. A channel with no rule and a virtual channel,
// which stores no data, are absent. Applied returns query.ErrNotFound when a channel
// does not exist.
func (s *Service) Applied(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...channel.Key,
) ([]Applied, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return s.appliedTo(ctx, snap, channels)
}

func (s *Service) appliedTo(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []channel.Channel,
) ([]Applied, error) {
	var rules []retention.Rule
	if err := s.cfg.Retention.NewRetrieve().
		Entries(&rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	channels = lo.Reject(
		channels,
		func(ch channel.Channel, _ int) bool { return ch.Virtual },
	)
	of, err := groupByRule(ctx, snap, rules, channels)
	if err != nil {
		return nil, err
	}
	var applied []Applied
	for _, r := range rules {
		if keys := of[r.Key]; len(keys) > 0 {
			applied = append(applied, Applied{Rule: r, Channels: keys})
		}
	}
	return applied, nil
}

// Loss is a channel whose data a change of the rules keeps for less time.
type Loss struct {
	// Channel is the key of the channel.
	Channel channel.Key
	// Before is the rule that applied before the change, or the zero Rule for none.
	Before retention.Rule
	// After is the rule that applies after the change.
	After retention.Rule
}

// Losses returns the channels whose data a change of the rules keeps for less time, in
// the order of after. before and after are what Applied returned for the same channels
// before and after the change. A channel that did not exist before the change is a loss
// too, though it holds no data yet.
func Losses(before, after []Applied) []Loss {
	prev := make(map[channel.Key]retention.Rule)
	for _, a := range before {
		for _, key := range a.Channels {
			prev[key] = a.Rule
		}
	}
	var losses []Loss
	for _, a := range after {
		for _, key := range a.Channels {
			if rule := prev[key]; retention.Shortens(rule, a.Rule) {
				losses = append(losses, Loss{Channel: key, Before: rule, After: a.Rule})
			}
		}
	}
	return losses
}

// groupByRule returns the channels that each of rules applies to, by the key of the
// rule.
func groupByRule(
	ctx context.Context,
	snap gorp.Snapshot,
	rules []retention.Rule,
	channels []channel.Channel,
) (map[retention.Key]channel.Keys, error) {
	paths, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	// The zero ID stands for the whole Core.
	byTarget := make(map[resource.ID]retention.Key, len(rules))
	for _, r := range rules {
		byTarget[lo.FromPtr(r.Target)] = r.Key
	}
	of := make(map[retention.Key]channel.Keys, len(rules))
	for i, ch := range channels {
		if rule, ok := nearest(byTarget, ch, paths[i]); ok {
			of[rule] = append(of[rule], ch.Key())
		}
	}
	return of, nil
}

func nearest(
	byTarget map[resource.ID]retention.Key,
	ch channel.Channel,
	path channel.Path,
) (retention.Key, bool) {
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
