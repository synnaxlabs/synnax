// Copyright 2027 Synnax Labs, Inc.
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
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// Misfit is what a deploy does with a channel whose data type its slot does not list.
type Misfit uint8

const (
	// MisfitChange sets the channel to the data type of the slot when both are numbers,
	// and refuses any other channel.
	MisfitChange Misfit = iota
	// MisfitRefuse refuses the channel, as for a command, and never changes one.
	MisfitRefuse
	// MisfitKeep keeps the channel, also one that holds no numbers, because the task
	// starts with it.
	MisfitKeep
)

// Slot is a place in a config that holds the key of a channel, with what a deploy needs
// to make that channel.
type Slot struct {
	// Name is the name that the config stores for a channel made for the slot, before a
	// number is added to a name that is taken. It can start with the path of a folder,
	// as in "engine.fuel.level". The deploy creates the folders that do not exist.
	Name string
	// Default is the name when the last part of Name is empty. Its folder is that of
	// Name.
	Default string
	// NamePosition is the path of the field that stores Name, in the form of Position.
	// An error about the name goes there. It is empty when the config stores no name.
	NamePosition []string
	// NotReady is the error of a deploy while the entry lacks what the task needs to
	// run, such as its device, whether or not the slot holds a channel. A deploy
	// ignores it when Disabled is set.
	NotReady error
	// Unnamed is the error of a deploy that must make a channel for the slot while
	// neither Name nor Default gives a name. It is nil when Default is set.
	Unnamed error
	// DataType is the data type of a channel made for the slot.
	DataType telem.DataType
	// Path is the path of the key in the config, in the form of the path of a set
	// action: a segment into a list names the key of the entry, or its position when
	// the entry has no key of its own.
	Path []string
	// Position is Path with the position of each list entry in place of its key, as the
	// path of a validation error has it.
	Position []string
	// Accepts holds the data types that a channel of the slot may have. Misfit says
	// what a deploy does with a channel of another type.
	Accepts []telem.DataType
	// Converts is whether a channel of any number type works in the slot, because the
	// Driver converts its samples. A deploy then keeps a virtual channel of a number
	// type that Accepts lacks. Misfit still holds for a stored one.
	Converts bool
	// Misfit is what a deploy does with a channel of a data type that Accepts lacks.
	Misfit Misfit
	// Channel is the key in the slot, or zero when it holds none yet.
	Channel channel.Key
	// Virtual is whether a channel made for the slot streams its samples and stores
	// none. A slot that holds a channel keeps it, virtual or not.
	Virtual bool
	// Disabled is whether the task skips the slot.
	Disabled bool
	// Entry is what an error calls the entry that has the slot, such as its port.
	Entry string
	// Scale is the key of the scale between the port of the entry and the channel, or
	// nil when the entry has none.
	Scale *scale.Key
	// Unit is the unit at the port of the entry, or of its field, and empty when it is
	// not known. A channel behind a Scale is in the scaled unit of that scale.
	Unit string
	// Command is whether the task sends the samples of the channel out.
	Command bool
	// Exclusive is whether the Driver refuses a task in which the same field of another
	// enabled entry holds the same channel. The deploy then refuses it too. A command
	// and a state may share a channel.
	Exclusive bool
	// Set returns the set action that puts the key of a new channel in the config: its
	// path, and the whole value there. A slot has it when no path can name the key,
	// since an entry on the way has no key of its own. The deploy calls Set in slot
	// order and sets only the last value of a path, so each value must also hold the
	// keys that earlier calls put there. It is nil for a slot that Path names.
	Set func(channel.Key) (path []string, value any)
	// Drop returns the set action that takes the channel out of the config: its path,
	// in the form of Path, and the whole value there. The value is nil when the list
	// entry with the path has nothing left and is to go too. A slot has it when its
	// channel leaves without the rest of its list entry. A caller calls Drop in slot
	// order and sets only the last value of a path, so each value also leaves out what
	// earlier calls dropped. It is nil for a slot that leaves with its whole entry. The
	// Path of such a slot starts with the list and the key of that entry.
	Drop func() (path []string, value any)
	// RawOf is whether the slot saves the readings of the slot before it in the list,
	// before the scale and the tare. The deploy then takes Default, DataType, Accepts,
	// and Virtual from the channel of that slot, and leaves out the slot when that
	// channel holds no numbers.
	RawOf bool
}

// FloatTypes returns the data types that keep decimals.
func FloatTypes() []telem.DataType {
	return []telem.DataType{telem.Float32T, telem.Float64T}
}

// AnalogTypes returns the data types that the channel of an analog entry may have. It
// leaves out uint8: such a channel comes from a port that was digital.
func AnalogTypes() []telem.DataType {
	return []telem.DataType{
		telem.Float32T, telem.Float64T,
		telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T,
		telem.Uint16T, telem.Uint32T, telem.Uint64T,
	}
}

// DigitalTypes returns the data types that the channel of a digital entry may have.
func DigitalTypes() []telem.DataType { return append(AnalogTypes(), telem.Uint8T) }

// SwitchTypes returns the data types that the channel of an on or off value may have,
// such as the command and the state of a digital output. The Driver converts booleans.
func SwitchTypes() []telem.DataType { return append(DigitalTypes(), telem.BooleanT) }

// NumberTypes returns the data types that the channel of an entry of type dt may have,
// when the Driver converts between numbers.
func NumberTypes(dt telem.DataType) []telem.DataType {
	if dt == telem.Uint8T {
		return DigitalTypes()
	}
	return AnalogTypes()
}

// CheckChosen returns a path error at the field "device" of a config when key, the
// record that the field names, is nil. what is what an error calls the record.
func CheckChosen[K any](key *K, what string) error {
	if key != nil {
		return nil
	}
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, "choose a %s", what), "device",
	)
}

// EntrySlot returns the slot of field in the entry of "channels" at i, which has the
// given key. nameField is the field of the entry that stores the name of its channel.
func EntrySlot(key string, i int, field, nameField string) Slot {
	position := strconv.Itoa(i)
	return Slot{
		Path:         []string{"channels", key, field},
		Position:     []string{"channels", position, field},
		NamePosition: []string{"channels", position, nameField},
	}
}

// Input returns s for an entry that reads, which shares its channel with no other. Its
// Scale makes its numbers a float64, and an input of decimals accepts only a float.
func (s Slot) Input() Slot {
	s.Exclusive = true
	if s.Scale != nil && unit.Measures(s.DataType) {
		s.DataType = telem.Float64T
	}
	if slices.Contains(FloatTypes(), s.DataType) {
		s.Accepts, s.Converts = FloatTypes(), false
	}
	return s
}

// Raw returns the slot of the channel key held, which saves the readings of the input
// of s before its scale and tare. s is the slot of the field "channel" of an entry.
func (s Slot) Raw(held channel.Key) Slot {
	field := func(of []string) []string {
		return append(slices.Clip(of[:len(of)-1]), "raw", "channel")
	}
	return Slot{
		Path:      field(s.Path),
		Position:  field(s.Position),
		Channel:   held,
		Entry:     "the raw reading of " + s.Entry,
		Disabled:  s.Disabled,
		Scale:     s.Scale,
		Unit:      s.Unit,
		Exclusive: true,
		RawOf:     true,
	}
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

// NameField returns the field that stores the name of a new channel, for an entry with
// a name beside each channel field: "name" for "channel", and "cmd_channel_name" for
// "cmd_channel".
func NameField(field string) string {
	if field == "channel" {
		return "name"
	}
	return field + "_name"
}

// EntryType returns the data type of an entry that stores dt and holds a channel of
// type held, which is empty when the entry holds none.
func EntryType[T ~string](dt *T, held telem.DataType) telem.DataType {
	return cmp.Or(telem.DataType(lo.FromPtr(dt)), held, telem.Float32T)
}
