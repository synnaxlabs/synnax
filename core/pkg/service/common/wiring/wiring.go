// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package wiring compares the channels in a task config with the channels that the
// devices of the task hold for the same places, such as a port or a register.
package wiring

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Slot is a field of a task config that holds the channel of a place on a device.
type Slot struct {
	// Device is the device, or the zero ID when the config names none.
	Device resource.ID
	// Place names the place on Device. Slots with the same text use the same place.
	Place string
	// Path is the path of the field in the config.
	Path []string
	// Channel is the channel in the field, or zero when it holds none.
	Channel channel.Key
	// Set puts a channel in the field.
	Set func(channel.Key)
	// Wired are the channels that Device holds for Place. Join sets it.
	Wired []channel.Key
}

// In reports whether config, in the form of a file, has the field of s.
func (s Slot) In(config map[string]any) bool {
	var at any = config
	for _, step := range s.Path {
		switch v := at.(type) {
		case map[string]any:
			next, ok := v[step]
			if !ok {
				return false
			}
			at = next
		case []any:
			i, err := strconv.Atoi(step)
			if err != nil || i < 0 || i >= len(v) {
				return false
			}
			at = v[i]
		default:
			return false
		}
	}
	return true
}

func (s Slot) sharesPlace(other Slot) bool {
	return s.Device == other.Device && s.Place == other.Place
}

// EntryPath returns the path of field in the channel at position i of a task config.
func EntryPath(i int, field string) []string {
	return []string{"channels", strconv.Itoa(i), field}
}

// Places holds the channels that one device has for each of its places.
type Places map[string][]channel.Key

// Add gives place the channel ch, unless ch is zero.
func (p Places) Add(place string, ch channel.Key) {
	if ch != 0 {
		p[place] = append(p[place], ch)
	}
}

// AddOptional gives place the channel that ch points to, unless ch is nil.
func (p Places) AddOptional(place string, ch *channel.Key) {
	if ch != nil {
		p.Add(place, *ch)
	}
}

// Reader returns the channels that the device with key holds for each of its places. It
// returns an error wrapping query.ErrNotFound when no device has key.
type Reader func(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) (Places, error)

// Join sets Wired of each slot to what read returns for its device, which it reads one
// time. It leaves out each slot that names no device, or a device that does not exist.
func Join(
	ctx context.Context,
	snap gorp.Snapshot,
	slots []Slot,
	read Reader,
) ([]Slot, error) {
	devices := make(map[resource.ID]Places)
	joined := make([]Slot, 0, len(slots))
	for _, s := range slots {
		if s.Device == (resource.ID{}) {
			continue
		}
		places, ok := devices[s.Device]
		if !ok {
			key, err := uuid.Parse(s.Device.Key)
			if err != nil {
				return nil, errors.Wrapf(err, "device %s", s.Device)
			}
			places, err = read(ctx, snap, key)
			if err != nil && !errors.Is(err, query.ErrNotFound) {
				return nil, err
			}
			devices[s.Device] = places
		}
		if places != nil {
			s.Wired = places[s.Place]
			joined = append(joined, s)
		}
	}
	return joined, nil
}

// Of returns a function that lists the slots of a config with list, and joins them with
// read.
func Of[C any](
	list func(C) []Slot,
	read Reader,
) func(context.Context, gorp.Snapshot, C) ([]Slot, error) {
	return func(ctx context.Context, snap gorp.Snapshot, c C) ([]Slot, error) {
		return Join(ctx, snap, list(c), read)
	}
}

// Covered returns the slots of one task whose channel Take puts back after it is left
// out of the config: the device holds exactly that channel for the place, and each slot
// at the place holds it too.
func Covered(slots []Slot) []Slot {
	var covered []Slot
	for _, s := range slots {
		if s.Channel == 0 || !slices.Equal(s.Wired, []channel.Key{s.Channel}) {
			continue
		}
		if !slices.ContainsFunc(slots, func(other Slot) bool {
			return s.sharesPlace(other) && other.Channel != s.Channel
		}) {
			covered = append(covered, s)
		}
	}
	return covered
}

// Take gives each empty slot of one task the channel that its device holds for the
// place. A slot stays empty when the device holds none or several, or when another slot
// at the place holds a channel. Take returns the slots that stay empty.
func Take(slots []Slot) []Slot {
	var empty []Slot
	for _, s := range slots {
		if s.Channel != 0 {
			continue
		}
		if len(s.Wired) != 1 || slices.ContainsFunc(slots, func(other Slot) bool {
			return s.sharesPlace(other) && other.Channel != 0
		}) {
			empty = append(empty, s)
			continue
		}
		s.Set(s.Wired[0])
	}
	return empty
}
