// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Filler gives the entries of stored configs the channels that the port map of their
// device held.
type Filler struct {
	// types holds the data type of each channel in the maps that exists.
	types map[channel.Key]telem.DataType
}

// NewFiller returns a Filler for the channels with keys. It ignores the zero key and
// each channel that does not exist.
func NewFiller(
	ctx context.Context,
	snap gorp.Snapshot,
	channels *channel.Service,
	keys set.Set[channel.Key],
) (Filler, error) {
	types, err := ChannelTypes(ctx, snap, channels, keys)
	return Filler{types: types}, err
}

// EntryType returns the data type of an entry that stores dt and holds a channel of
// type
// held, which is empty when the entry holds none.
func EntryType[T ~string](dt *T, held telem.DataType) telem.DataType {
	return cmp.Or(telem.DataType(lo.FromPtr(dt)), held, telem.Float32T)
}

// ChannelTypes returns the data type of each channel with one of keys. It leaves out
// the
// zero key and each channel that does not exist.
func ChannelTypes(
	ctx context.Context,
	snap gorp.Snapshot,
	channels *channel.Service,
	keys set.Set[channel.Key],
) (map[channel.Key]telem.DataType, error) {
	types := make(map[channel.Key]telem.DataType, len(keys))
	keys.Remove(0)
	if len(keys) == 0 {
		return types, nil
	}
	var found []channel.Channel
	if err := channels.NewRetrieve().
		Where(channel.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	for _, ch := range found {
		types[ch.Key()] = ch.DataType
	}
	return types, nil
}

// Take sets held to key when held is zero, key exists with one of the data types of
// accepts, and used does not hold it. An enabled entry adds its channel to used. It
// reports whether it set held.
func (f Filler) Take(
	held *channel.Key,
	key channel.Key,
	accepts []telem.DataType,
	disabled bool,
	used set.Set[channel.Key],
) bool {
	if *held != 0 || !slices.Contains(accepts, f.types[key]) ||
		!disabled && used.Contains(key) {
		return false
	}
	*held = key
	if !disabled {
		used.Add(key)
	}
	return true
}

// TakeOutput gives an output that holds no command channel the command and the state of
// the map, by the rules of Take. It takes state only together with command, since a
// state of the map belongs to the command of the map. It reports whether it set
// command.
func (f Filler) TakeOutput(
	heldCommand, heldState *channel.Key,
	command, state channel.Key,
	accepts []telem.DataType,
	disabled bool,
	used set.Set[channel.Key],
) bool {
	if !f.Take(heldCommand, command, accepts, disabled, used) {
		return false
	}
	f.Take(heldState, state, accepts, disabled, used)
	return true
}

// Mapped returns a lookup of the value that stored, a map of a stored device, holds for
// an address, or the zero value. own holds the addresses that the tasks of the device
// name.
//
// The Python client stored an address as it is. The Console converted the case of every
// key at each read and save, so an address matches the keys with the same converted
// form. When two addresses of own have that form, the value belongs to neither.
func Mapped[V any](stored map[string]V, own set.Set[string]) func(address string) V {
	convert := func(s string) string {
		return legacy.SnakeToCamel(legacy.CamelToSnake(s))
	}
	names := make(map[string]int, len(own))
	for address := range own {
		names[convert(address)]++
	}
	held := make(map[string][]V, len(stored))
	for key, value := range stored {
		form := convert(key)
		held[form] = append(held[form], value)
	}
	return func(address string) V {
		var none V
		form := convert(address)
		value, ok := stored[address]
		// The Console stored no key that a save would change.
		if ok && (names[form] < 2 || legacy.CamelToSnake(address) != address) {
			return value
		}
		if names[form] < 2 && len(held[form]) == 1 {
			return held[form][0]
		}
		return none
	}
}
