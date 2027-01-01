// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
)

// DiskUsage returns the disk space of the samples of the channels of req, and the space
// of the disk that holds them.
func (s *Service) DiskUsage(
	ctx context.Context,
	req DiskUsageRequest,
) (DiskUsage, error) {
	var keys channel.Keys
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		keys, err = s.measurable(ctx, snap, req)
		return err
	}); err != nil {
		return DiskUsage{}, err
	}
	slices.Sort(keys)
	usage, err := s.cfg.Framer.DiskUsage(ctx, keys, req.TimeRanges...)
	if err != nil {
		return DiskUsage{}, err
	}
	res := DiskUsage{
		Channels: lo.Map(keys, func(key channel.Key, _ int) ChannelUsage {
			return ChannelUsage{Key: key, Usage: newUsage(usage.Channels[uint32(key)])}
		}),
		Clocks:     newUsage(usage.Clocks),
		TimeRanges: usage.TimeRanges,
		Unread:     channel.KeysFromUint32(usage.Unread),
	}
	if req.Deletable && len(req.TimeRanges) > 0 {
		if res.TimeRanges, err = s.deletableIn(ctx, keys, req.TimeRanges); err != nil {
			return DiskUsage{}, err
		}
	}
	if disk, ok := s.cfg.Framer.DiskSpace(); ok {
		res.Disk = &DiskSpace{Size: disk.Size, Free: disk.Free, Reserve: disk.Reserve}
	}
	return res, nil
}

// deletableIn returns what a delete of all the samples of keys takes in each of
// timeRanges.
func (s *Service) deletableIn(
	ctx context.Context,
	keys channel.Keys,
	timeRanges []telem.TimeRange,
) ([]telem.Size, error) {
	whole := timeRanges[0]
	for _, tr := range timeRanges[1:] {
		whole = whole.Union(tr)
	}
	p, err := s.cfg.Framer.PreviewDelete(ctx, keys, whole, nil, timeRanges)
	return p.Inside, err
}

// measurable returns the keys of the channels of req. It fails when one does not exist
// or when the subject of ctx cannot retrieve the samples of one. When req gives no
// channel, it returns each channel whose samples the subject can retrieve.
func (s *Service) measurable(
	ctx context.Context,
	snap gorp.Snapshot,
	req DiskUsageRequest,
) (channel.Keys, error) {
	subject := auth.GetSubject(ctx)
	if len(req.Keys) > 0 || len(req.Names) > 0 {
		keys, err := s.lookUp(
			ctx, snap, access.ActionRetrieve, req.Project, req.Keys, req.Names,
		)
		if err != nil {
			return nil, err
		}
		if err = apichannel.EnforceData(
			ctx, snap, s.cfg.RBAC, subject, keys,
		); err != nil {
			return nil, err
		}
		return keys, nil
	}
	allowed, err := s.cfg.RBAC.NewEnforcer(snap).
		Allowed(ctx, subject, access.ActionRetrieve)
	if err != nil {
		return nil, err
	}
	var channels []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	keys := channel.KeysFromChannels(channels)
	ids := framer.ResourceIDs(keys)
	return lo.Filter(
		keys,
		func(_ channel.Key, i int) bool { return allowed(ids[i]) },
	), nil
}

// lookUp returns the key of each channel of keys and names once. It finds the channels
// of names, read in the project unit, that the subject of ctx can take action on. It
// fails when a channel does not exist.
func (s *Service) lookUp(
	ctx context.Context,
	snap gorp.Snapshot,
	action access.Action,
	unit *project.Key,
	keys channel.Keys,
	names []string,
) (channel.Keys, error) {
	named, err := apichannel.LookUpToAct(
		ctx,
		snap,
		s.cfg.RBAC,
		s.cfg.Channel,
		action,
		resource.TypeFramer,
		unit,
		names,
	)
	if err != nil {
		return nil, err
	}
	var channels []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(slices.Concat(keys, named)...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return channel.KeysFromChannels(channels), nil
}

func newUsage(u framer.Usage) Usage {
	res := Usage{Size: u.Size, Deleted: u.Deleted}
	if !u.Stored.IsZero() {
		res.Stored = &u.Stored
	}
	return res
}
