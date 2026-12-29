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
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

// Slot is a place in a config that holds the key of a channel, with what a deploy needs
// to make that channel.
type Slot struct {
	// Name is the name of a channel made for the slot, before a number is added to a
	// name that is taken.
	Name string
	// Unnamed is the error of a deploy that must make a channel for the slot while the
	// integration has no name for it. It is nil when Name is set.
	Unnamed error
	// DataType is the data type of a channel made for the slot.
	DataType telem.DataType
	// Path is the path of the key in the config, in the form of the path of a set
	// action: a segment into a list names the key of the entry.
	Path []string
	// Position is Path with the position of each list entry in place of its key, as the
	// path of a validation error has it.
	Position []string
	// Accepts holds the data types that a channel of the slot may have. A deploy sets
	// the data type of a channel with another one to DataType.
	Accepts []telem.DataType
	// Channel is the key in the slot, or zero when it holds none yet.
	Channel channel.Key
	// Virtual is whether a channel made for the slot streams its samples and stores
	// none. A slot that holds a channel keeps it, virtual or not.
	Virtual bool
	// Disabled is whether the task skips the slot.
	Disabled bool
	// Entry is what an error calls the entry that has the slot, such as its port.
	Entry string
	// Exclusive is whether the Driver refuses a task in which another enabled slot
	// that is Exclusive holds the same channel. The deploy then refuses it too.
	Exclusive bool
	// Set returns the set action that puts the key of a new channel in the config: its
	// path, and the whole value there. A slot has it when no path can name the key,
	// since an entry on the way has no key of its own. The deploy calls Set in slot
	// order and sets only the last value of a path, so each value must also hold the
	// keys that earlier calls put there. It is nil for a slot that Path names.
	Set func(channel.Key) (path []string, value any)
	// RawOf is whether the slot saves the readings of the slot before it in the list,
	// before the scale and the tare. The deploy then takes Name, DataType, Accepts, and
	// Virtual from the channel of that slot, and leaves out the slot when that channel
	// holds no numbers.
	RawOf bool
}

// SlotsFunc returns the slots of e in deploy order. snap reads the records that e
// references, such as the device that names the channels. It writes nothing.
type SlotsFunc[E any] func(ctx context.Context, snap gorp.Snapshot, e E) ([]Slot, error)

// Slots implements Store.
func (s *Service[T, E]) Slots(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) ([]Slot, error) {
	if s.cfg.Slots == nil {
		return nil, nil
	}
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return nil, err
	}
	return s.cfg.Slots(ctx, snap, e)
}
