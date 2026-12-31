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
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// madeHere returns true for a channel that was made on the Core with cluster key core,
// also when another Core sent it back.
func madeHere(ch channel.Channel, core uuid.UUID) bool {
	return ch.Origin == nil || ch.Origin.Core == core
}

type channelSet = set.Set[channel.Key]

// copied is a channel here that a task copies.
type copied struct {
	channel.Channel
	path  channel.Path
	every uint32
	// aggregation is what the copy holds for each group of every samples.
	aggregation telem.Aggregation
}

// isReduced reports whether the copy holds other values than samples of c.
func (c copied) isReduced() bool { return c.aggregation != telem.AggregationDecimate }

// aggregationOf returns what a copy of samples of type dt holds for each group of them,
// and why it is not what source asks for. The first sample of each group then stands
// for the group.
func aggregationOf(
	source Source,
	dt telem.DataType,
) (aggregation telem.Aggregation, whyNot string) {
	const first = telem.AggregationDecimate
	switch {
	case source.Every == 1:
		return first, ""
	case source.Aggregation == first || reduce.Supports(source.Aggregation, dt):
		return source.Aggregation, ""
	case source.Aggregation == telem.AggregationAverage:
		return first, " has no average, since its data type is " + string(dt) + "."
	default:
		return first, " has no minimum and maximum, since its data type is " +
			string(dt) + "."
	}
}

// itemID returns the ID of the record that item names, or the zero ID for nil, which is
// the whole Core.
func itemID(item *Item) resource.ID {
	if item == nil {
		return resource.ID{}
	}
	switch i := item.Variant.(type) {
	case ProjectItem:
		return project.ResourceID(i.Project)
	case GroupItem:
		return group.ResourceID(i.Group)
	case ChannelItem:
		return channel.ResourceID(i.Channel)
	default:
		return resource.ID{}
	}
}

// goneItems returns the kind of each item of sources that this Core no longer has, such
// as "folder". stored holds the key of each channel of the Core.
func (c FactoryConfig) goneItems(
	ctx context.Context,
	snap gorp.Snapshot,
	sources []Source,
	stored channelSet,
) ([]string, error) {
	var gone []string
	for _, s := range sources {
		if s.Item == nil {
			continue
		}
		var (
			kind string
			held bool
			err  error
		)
		switch i := s.Item.Variant.(type) {
		case ProjectItem:
			kind = "project"
			held, err = c.Project.NewRetrieve().
				Where(project.MatchKeys(i.Project)).
				Exists(ctx, snap)
		case GroupItem:
			kind = "folder"
			held, err = c.Group.NewRetrieve().
				Where(group.MatchKeys(i.Group)).
				Exists(ctx, snap)
		case ChannelItem:
			kind = "channel"
			held = stored.Contains(i.Channel)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if !held {
			gone = append(gone, kind)
		}
	}
	return gone, nil
}

// countGone returns how many items of each kind gone holds, such as "1 project and 2
// folders".
func countGone(gone []string) string {
	kinds := lo.CountValues(gone)
	counts := lo.FilterMap(
		[]string{"project", "folder", "channel"},
		func(kind string, _ int) (string, bool) {
			return count(kinds[kind], kind), kinds[kind] > 0
		},
	)
	return strings.Join(counts, " and ")
}

// found is what the sources of a task name on this Core.
type found struct {
	// here are the channels that the task copies.
	here []copied
	// stored holds the key of each channel of this Core.
	stored channelSet
	// refused says why no task can copy what a source names. The text for the metrics
	// of this Core comes first, and each other one is for one channel.
	refused []string
}

// validate returns the validation error for the refused channels of f, or nil.
func (f found) validate() error {
	if len(f.refused) == 0 {
		return nil
	}
	return refuse(strings.Join(f.refused, " ") + " " + takeOut)
}

// takeOut is what a person does about a source that cannot be copied.
const takeOut = "Take what cannot be copied out of the task."

// resolve returns what sources name. The Source nearest to a channel applies to it. A
// Source of one channel, or of the metrics of this Core, refuses what cannot be copied,
// and a wider one leaves such channels out. A wider one also copies the first sample of
// each group of a channel that has no average or no extremes.
func (c FactoryConfig) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	sources []Source,
) (found, error) {
	byItem := make(map[resource.ID]Source, len(sources)+1)
	var (
		f       found
		metrics = group.ResourceID(c.MetricsFolder())
	)
	for _, s := range sources {
		byItem[itemID(s.Item)] = s
	}
	// Each Core has metrics of the same names, so they would clash on the other one.
	if s, named := byItem[metrics]; named && !s.Excluded {
		f.refused = append(f.refused, "The metrics of this Core stay on this Core.")
	}
	byItem[metrics] = Source{Excluded: true}
	var stored []channel.Channel
	if err := c.Channel.NewRetrieve().Entries(&stored).Exec(ctx, snap); err != nil {
		return found{}, err
	}
	paths, err := channel.Paths(ctx, snap, stored)
	if err != nil {
		return found{}, err
	}
	for i, ch := range stored {
		source, ok := channel.Nearest(byItem, ch, paths[i])
		if !ok || source.Excluded {
			continue
		}
		named := lo.HasKey(byItem, ch.ResourceID())
		aggregation, whyFirst := aggregationOf(source, ch.DataType)
		why := c.whyNot(ch, paths[i])
		if why == "" && named {
			why = whyFirst
		}
		switch {
		case why != "" && (named || c.isInMetrics(paths[i])):
			f.refused = append(f.refused, ch.Name+why)
		case why == "" && (named || !c.Channel.IsBuiltin(ch.Key())):
			f.here = append(f.here, copied{
				Channel: ch, path: paths[i], every: source.Every,
				aggregation: aggregation,
			})
		}
	}
	f.stored = set.New(channel.KeysFromChannels(stored)...)
	return f, nil
}

// isInMetrics reports whether path is in the metrics folder of this Core.
func (c FactoryConfig) isInMetrics(path channel.Path) bool {
	return slices.ContainsFunc(path.Folders, func(g group.Group) bool {
		return g.Key == c.MetricsFolder()
	})
}

// whyNot returns why no task can copy ch, and nothing when one can.
func (c FactoryConfig) whyNot(ch channel.Channel, path channel.Path) string {
	switch {
	case c.IsMetric(ch), c.isInMetrics(path):
		return " is a metric of this Core, and metrics stay on their Core."
	case ch.Virtual:
		return " is virtual, so it has no stored samples."
	case !madeHere(ch, c.ClusterKey):
		return " is a copy of a channel of another Core. Copy it from that Core."
	default:
		return ""
	}
}
