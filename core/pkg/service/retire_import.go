// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// indexImport finds what a v0.62 file reads in the place of an index channel that the
// upgrade removed.
type indexImport struct {
	framer       *framer.Service
	calculations *calculation.Service
}

// channel returns the time channel of clock with its users that have a record and that
// readable allows. The newest sample of each user is set when there are several.
func (i indexImport) channel(
	ctx context.Context,
	snap gorp.Snapshot,
	clock channel.RetiredClock,
	readable func(resource.ID) bool,
) (retired.Channel, error) {
	ch := retired.Channel{Key: clock.Key, Path: clock.Path}
	users, paths, err := retrieveReadable(ctx, snap, clock.Users, readable)
	if err != nil {
		return retired.Channel{}, err
	}
	for n, user := range users {
		u := retired.User{Key: user.Key(), Path: paths[n]}
		if len(users) > 1 && !user.Virtual {
			if u.Last, err = lastStamp(ctx, i.framer, u.Key); err != nil {
				return retired.Channel{}, err
			}
		}
		ch.Users = append(ch.Users, u)
	}
	return ch, nil
}

// kept returns the calculated channel of the times of a user of clock, and whether
// readable allows one: the one at the path of clock, else the one with the lowest key.
func (i indexImport) kept(
	ctx context.Context,
	snap gorp.Snapshot,
	clock channel.RetiredClock,
	readable func(resource.ID) bool,
) (channel.Key, bool, error) {
	users, _, err := retrieveReadable(ctx, snap, clock.Users, readable)
	if err != nil {
		return 0, false, err
	}
	var outputs channel.Keys
	for _, user := range users {
		times, err := i.calculations.TimesOf(ctx, snap, user.Key())
		if err != nil {
			return 0, false, err
		}
		outputs = append(outputs, times...)
	}
	kept, paths, err := retrieveReadable(ctx, snap, outputs, readable)
	if err != nil || len(kept) == 0 {
		return 0, false, err
	}
	if n := slices.Index(paths, clock.Path); n != -1 {
		return kept[n].Key(), true, nil
	}
	return kept[0].Key(), true, nil
}

// retrieveReadable returns the channels of keys that have a record and that readable
// allows, in
// key order, and the path of each.
func retrieveReadable(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
	readable func(resource.ID) bool,
) ([]channel.Channel, []string, error) {
	if len(keys) == 0 {
		return nil, nil, nil
	}
	var channels []channel.Channel
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel]().
		Where(gorp.MatchKeys[channel.Key, *channel.Channel](keys...)).
		SkipMissingKeys(), &channels).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	channels = slices.DeleteFunc(channels, func(c channel.Channel) bool {
		return !readable(channel.ResourceID(c.Key()))
	})
	slices.SortFunc(channels, func(a, b channel.Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
	paths, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, nil, err
	}
	return channels, channel.PathTexts(paths), nil
}
