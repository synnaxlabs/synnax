// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy

import (
	"context"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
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
}

// equal reports whether the copies of c and other are the same on the other Core.
func (c copied) equal(other copied) bool {
	return c.Key() == other.Key() && c.every == other.every && c.Name == other.Name &&
		c.DataType == other.DataType && c.Description == other.Description
}

// isAt reports whether c still has the path other, by the names in it.
func (c copied) isAt(other channel.Path) bool {
	texts := channel.PathTexts([]channel.Path{c.path, other})
	return c.path.Project == other.Project && texts[0] == texts[1]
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

// resolve returns the channels of this Core that sources copy. The Source nearest to a
// channel applies to it. A Source of one channel fails when a copy of that channel is
// not possible, and a wider one leaves such channels out. A Source of the metrics of
// this Core fails too. It also returns the key of each channel of the Core.
func (c FactoryConfig) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	sources []Source,
) ([]copied, channelSet, error) {
	byItem := make(map[resource.ID]Source, len(sources)+1)
	for _, s := range sources {
		byItem[itemID(s.Item)] = s
	}
	var (
		resolved []copied
		refused  []string
		metrics  = c.MetricsFolder()
	)
	// Each Core has metrics of the same names, so they would clash on the other one.
	if s, named := byItem[group.ResourceID(metrics)]; named && !s.Excluded {
		refused = append(refused, "The metrics of this Core stay on this Core.")
	}
	byItem[group.ResourceID(metrics)] = Source{Excluded: true}
	var stored []channel.Channel
	if err := c.Channel.NewRetrieve().Entries(&stored).Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	paths, err := channel.Paths(ctx, snap, stored)
	if err != nil {
		return nil, nil, err
	}
	for i, ch := range stored {
		source, ok := channel.Nearest(byItem, ch, paths[i])
		if !ok || source.Excluded {
			continue
		}
		_, named := byItem[ch.ResourceID()]
		switch {
		case slices.ContainsFunc(paths[i].Folders, func(g group.Group) bool {
			return g.Key == metrics
		}):
			refused = append(refused, ch.Name+
				" is a metric of this Core, and metrics stay on their Core.")
		case named:
			if ch.Virtual {
				refused = append(refused, ch.Name+
					" is virtual, so it has no stored samples.")
			}
			if !madeHere(ch, c.ClusterKey) {
				refused = append(refused, ch.Name+
					" is a copy of a channel of another Core. Copy it from that Core.")
			}
		case ch.Virtual || c.Channel.IsBuiltin(ch.Key()) || !madeHere(ch, c.ClusterKey):
			continue
		}
		resolved = append(
			resolved, copied{Channel: ch, path: paths[i], every: source.Every},
		)
	}
	if len(refused) > 0 {
		return nil, nil, refuse(strings.Join(refused, " ") +
			" Take what cannot be copied out of the task.")
	}
	return resolved, set.New(channel.KeysFromChannels(stored)...), nil
}
