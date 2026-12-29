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
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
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

// goneItems names each item of sources that this Core no longer has. stored holds the
// key of each channel of the Core.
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
			name string
			held bool
			err  error
		)
		switch i := s.Item.Variant.(type) {
		case ProjectItem:
			name = "project `" + i.Project.String() + "`"
			held, err = c.Project.NewRetrieve().
				Where(project.MatchKeys(i.Project)).
				Exists(ctx, snap)
		case GroupItem:
			name = "folder `" + i.Group.String() + "`"
			held, err = c.Group.NewRetrieve().
				Where(group.MatchKeys(i.Group)).
				Exists(ctx, snap)
		case ChannelItem:
			name = "channel `" + i.Channel.String() + "`"
			held = stored.Contains(i.Channel)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if !held {
			gone = append(gone, name)
		}
	}
	return gone, nil
}

// resolve returns the channels of the Core with cluster key core that sources copy. The
// Source nearest to a channel applies to it. A Source of one channel fails when a copy
// of that channel is not possible, and a wider one leaves such channels out. It also
// returns the key of each channel of the Core.
func resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	svc *channel.Service,
	core uuid.UUID,
	sources []Source,
) ([]copied, channelSet, error) {
	byItem := make(map[resource.ID]Source, len(sources))
	for _, s := range sources {
		byItem[itemID(s.Item)] = s
	}
	var stored []channel.Channel
	if err := svc.NewRetrieve().Entries(&stored).Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	paths, err := channel.Paths(ctx, snap, stored)
	if err != nil {
		return nil, nil, err
	}
	v := validate.New()
	var resolved []copied
	for i, ch := range stored {
		source, ok := channel.Nearest(byItem, ch, paths[i])
		if !ok || source.Excluded {
			continue
		}
		_, named := byItem[ch.ResourceID()]
		switch {
		case named:
			v.Ternaryf(
				"sources",
				ch.Virtual,
				"%s is virtual, so it has no stored samples",
				ch.Name,
			)
			v.Ternaryf(
				"sources",
				!madeHere(ch, core),
				"%s is a copy of a channel of another Core. Copy it from that Core",
				ch.Name,
			)
		case ch.Virtual || svc.IsBuiltin(ch.Key()) || !madeHere(ch, core):
			continue
		}
		resolved = append(
			resolved, copied{Channel: ch, path: paths[i], every: source.Every},
		)
	}
	if err := v.Error(); err != nil {
		return nil, nil, err
	}
	return resolved, set.New(channel.KeysFromChannels(stored)...), nil
}
