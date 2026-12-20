// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides test helpers for working with channels.
package testutil

import (
	"context"
	"crypto/rand"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
)

// NameRules returns the name rule of each scope that has one, as the service layer
// gives them to the group service.
func NameRules() map[resource.Type]group.NameRule {
	return map[resource.Type]group.NameRule{
		resource.TypeChannel: channel.CheckFolderName,
	}
}

// UniqueChannelName generates a random channel name that should be unique. Channel name
// uniqueness itself is enforced by the channel service during creation.
func UniqueChannelName() string {
	return "test_ch_" + rand.Text()
}

// Names returns the names of channels, in order.
func Names(channels []channel.Channel) []string {
	return lo.Map(channels, func(c channel.Channel, _ int) string { return c.Name })
}

// CreateVirtual creates count virtual channels with unique names through svc in db and
// returns their keys in creation order.
func CreateVirtual(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	count int,
) (channel.Keys, error) {
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
	}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).CreateMany(ctx, &channels)
	}); err != nil {
		return nil, err
	}
	return channel.KeysFromChannels(channels), nil
}

// Delete deletes the channels with keys through svc in tx, as a delete with no picks
// does. A built-in channel or a record that restricts a channel fails it.
func Delete(
	ctx context.Context,
	svc *channel.Service,
	tx gorp.Tx,
	keys ...channel.Key,
) error {
	removed, effects, err := svc.PlanDelete(ctx, tx, keys)
	if err != nil {
		return err
	}
	return svc.NewWriter(tx).DeletePlanned(ctx, removed, effects)
}

// Clock returns fr with the clock of each series set to the index of its channel in
// db, as the writer of the service layer sets it. A frame written through the writer
// of the distribution layer keeps the clocks it has.
func Clock(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	fr frame.Frame,
) (frame.Frame, error) {
	var channels []channel.Channel
	if err := svc.NewRetrieve().
		Where(channel.MatchKeys(fr.KeysSlice()...)).
		Entries(&channels).
		Exec(ctx, db); err != nil {
		return fr, err
	}
	clocks := make(map[channel.Key]uint32, len(channels))
	for _, ch := range channels {
		clocks[ch.Key()] = uint32(ch.Index())
	}
	out := frame.Frame{}
	for k, s := range fr.Entries() {
		s.Clock = clocks[k]
		out = out.Append(k, s)
	}
	return out, nil
}
