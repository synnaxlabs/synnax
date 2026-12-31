// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of a stored channel, which is the current
// format. It adds the origin of a channel that is a copy.
package v4

import (
	"fmt"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/control"
)

var _ gorp.Entry[Key] = Channel{}

// Key returns the key for the Channel.
func (c Channel) Key() Key { return c.RawKey }

// Free returns true if the channel is not leased to a particular node i.e. it is a
// non-leased virtual channel.
func (c Channel) Free() bool { return c.RawKey.Free() }

// Concurrency returns the policy for concurrent writes to the channel: shared for a
// virtual channel, and exclusive for a stored one.
func (c Channel) Concurrency() control.Concurrency {
	if c.Virtual {
		return control.ConcurrencyShared
	}
	return control.ConcurrencyExclusive
}

// UnitText returns the unit of new samples and of reads, or empty text for none.
func (c Channel) UnitText() string { return c.Units[c.Unit] }

// Distribution returns the minimal distribution-layer representation of the channel,
// carrying only the storage and routing metadata the distribution layer needs.
func (c Channel) Distribution() channel.Channel {
	var units map[uint16]string
	if len(c.Units) > 0 {
		units = make(map[uint16]string, len(c.Units))
		for key, text := range c.Units {
			units[uint16(key)] = text
		}
	}
	return channel.Channel{
		RawKey:   c.RawKey,
		Name:     c.Name,
		DataType: c.DataType,
		Virtual:  c.Virtual,
		Unit:     uint16(c.Unit),
		Units:    units,
	}
}

// Equals returns true if the two channels are meaningfully equal to each other. If the
// exclude parameter is provided, the function will ignore the fields specified in the
// exclude parameter.
func (c Channel) Equals(other Channel, exclude ...string) bool {
	comparisons := []struct {
		field string
		equal bool
	}{
		{"Key", c.RawKey == other.RawKey},
		{"Name", c.Name == other.Name},
		{"DataType", c.DataType == other.DataType},
		{"Virtual", c.Virtual == other.Virtual},
	}
	for _, comp := range comparisons {
		if !comp.equal && !slices.Contains(exclude, comp.field) {
			return false
		}
	}
	return true
}

// String implements stringer, returning a nicely formatted string representation of the
// Channel.
func (c Channel) String() string {
	if c.Name != "" {
		return fmt.Sprintf("[%s]<%d>", c.Name, c.RawKey)
	}
	return fmt.Sprintf("<%d>", c.RawKey)
}

// payloadSize is the most keys a payload holds: the fields of ToPayload, and the
// leaseholder and the built-in flag that signals add.
const payloadSize = 12

// ToPayload returns a map representation of the channel for signals. The "group" key is
// omitted when the channel has no group, the "project" key when it has no project, the
// "origin" key when it is no copy, and the "reduced" key when it never held averages,
// minimums, or maximums. The map has room for two more keys.
func (c Channel) ToPayload() map[string]any {
	p := make(map[string]any, payloadSize)
	p["key"] = c.RawKey
	p["name"] = c.Name
	p["data_type"] = c.DataType
	p["virtual"] = c.Virtual
	p["description"] = c.Description
	p["concurrency"] = c.Concurrency()
	p["unit"] = c.UnitText()
	if c.Group != nil {
		p["group"] = *c.Group
	}
	if c.Project != nil {
		p["project"] = *c.Project
	}
	if c.Origin != nil {
		p["origin"] = *c.Origin
	}
	if c.Reduced {
		p["reduced"] = true
	}
	return p
}
