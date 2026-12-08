// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	slave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/versions/v0"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
)

// ResolveReadConfig addresses each unresolved channel in cfg to the input entry its
// slave lists under the channel's entry name, with no scale. A channel stays unresolved
// when the name matches no entry, or entries at more than one address.
func ResolveReadConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	slaves v2.Slaves[slave.Key],
	cfg *ReadConfig,
) error {
	found, err := v2.ReadSlaves(
		ctx,
		snap,
		slaves,
		lo.FilterMap(cfg.Channels, func(ch ReadChannel, _ int) (slave.Key, bool) {
			u, ok := ch.Variant.(UnresolvedReadChannel)
			return lo.FromPtr(u.Device), ok && u.Device != nil
		}),
	)
	if err != nil {
		return err
	}
	for i, ch := range cfg.Channels {
		u, ok := ch.Variant.(UnresolvedReadChannel)
		if !ok || u.Device == nil {
			continue
		}
		if e, ok := v2.FindEntry(found[*u.Device].Inputs, u.PDO); ok {
			cfg.Channels[i].Variant = EntryReadChannel{
				BaseReadChannel: u.BaseReadChannel,
				Index:           e.Index,
				SubIndex:        e.SubIndex,
				DataType:        lo.EmptyableToPtr(e.DataType),
				Scale:           task.Scale{Variant: task.NoneScale{}},
			}
		}
	}
	return nil
}

// ResolveWriteConfig addresses each unresolved channel in cfg to the output entry its
// slave lists under the channel's entry name. A channel stays unresolved when the name
// matches no entry, or entries at more than one address.
func ResolveWriteConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	slaves v2.Slaves[slave.Key],
	cfg *WriteConfig,
) error {
	found, err := v2.ReadSlaves(
		ctx,
		snap,
		slaves,
		lo.FilterMap(cfg.Channels, func(ch WriteChannel, _ int) (slave.Key, bool) {
			u, ok := ch.Variant.(UnresolvedWriteChannel)
			return lo.FromPtr(u.Device), ok && u.Device != nil
		}),
	)
	if err != nil {
		return err
	}
	for i, ch := range cfg.Channels {
		u, ok := ch.Variant.(UnresolvedWriteChannel)
		if !ok || u.Device == nil {
			continue
		}
		if e, ok := v2.FindEntry(found[*u.Device].Outputs, u.PDO); ok {
			cfg.Channels[i].Variant = EntryWriteChannel{
				BaseWriteChannel: u.BaseWriteChannel,
				Index:            e.Index,
				SubIndex:         e.SubIndex,
				DataType:         lo.EmptyableToPtr(e.DataType),
			}
		}
	}
	return nil
}
