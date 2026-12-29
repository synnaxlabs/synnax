// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus

import (
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// locationFiller gives the entries of the stored tasks the channels that the maps of
// their devices hold.
type locationFiller struct {
	config.Filler
	// servers holds the channel of each location, by the key that the cutover gives the
	// device. A location whose map key has no data type has none here.
	servers map[server.Key]map[location]channel.Key
}

// fillFromLocations gives each entry of a stored Modbus task that holds no channel the
// one that the map of its device holds for its location. It keeps every channel that an
// entry holds. It leaves an entry with no channel when the channel of the map does not
// exist or does not fit the location, and when an enabled entry of the task uses it.
func fillFromLocations(
	ctx context.Context,
	tx gorp.Tx,
	channels *channel.Service,
	devices []device.Device,
) error {
	f := locationFiller{servers: make(map[server.Key]map[location]channel.Key)}
	keys := make(set.Set[channel.Key])
	for _, d := range devices {
		p := newLegacyProperties()
		if err := device.Decode(d, &p); err != nil {
			// The cutover drops the device and reports it.
			continue
		}
		bound := make(map[location]channel.Key)
		for _, write := range []bool{false, true} {
			entries := p.Read.Channels
			if write {
				entries = p.Write.Channels
			}
			// Two spellings of a key can name one location. The newer one, with '-' for
			// each '_', sorts first and wins.
			for _, k := range slices.Sorted(maps.Keys(entries)) {
				loc, _, ok := parseKey(k, write)
				if _, held := bound[loc]; ok && !held {
					bound[loc] = entries[k]
					keys.Add(entries[k])
				}
			}
		}
		f.servers[device.TypedKey(d.Key)] = bound
	}
	var err error
	if f.Filler, err = config.NewFiller(ctx, tx, channels, keys); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillRead); err != nil {
		return err
	}
	return config.RewriteStored(ctx, tx, f.fillWrite)
}

// take gives the channel of the map of dev at loc to fields, the fields of an entry. It
// reports whether it did.
func (f locationFiller) take(
	fields reflect.Value,
	dev server.Key,
	loc location,
	disabled bool,
	used set.Set[channel.Key],
) bool {
	key, ok := f.servers[dev][loc]
	if !ok {
		untyped := loc
		untyped.dataType = ""
		key = f.servers[dev][untyped]
	}
	held := config.FieldOf[channel.Key](fields, "Channel")
	return f.Take(held, key, loc.channelTypes(), disabled, used)
}

func (f locationFiller) fillRead(c *ReadConfig) bool {
	if c.Device == nil {
		return false
	}
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled {
			used.Add(base.Channel)
		}
	}
	filled := false
	for i, ch := range c.Channels {
		loc, _, disabled, ok := readOverride(ch)
		if !ok {
			continue
		}
		fields := config.FieldsOf(ch.Variant)
		if !f.take(fields, *c.Device, loc, disabled, used) {
			continue
		}
		c.Channels[i].Variant, _ = reflect.TypeAssert[ReadChannelVariant](fields)
		filled = true
	}
	return filled
}

func (f locationFiller) fillWrite(c *WriteConfig) bool {
	if c.Device == nil {
		return false
	}
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled {
			used.Add(base.Channel)
		}
	}
	filled := false
	for i, ch := range c.Channels {
		loc, _, disabled, ok := writeOverride(ch)
		if !ok {
			continue
		}
		fields := config.FieldsOf(ch.Variant)
		if !f.take(fields, *c.Device, loc, disabled, used) {
			continue
		}
		c.Channels[i].Variant, _ = reflect.TypeAssert[WriteChannelVariant](fields)
		filled = true
	}
	return filled
}

// channelTypes returns the data types that the channel of l may have.
func (l location) channelTypes() []telem.DataType {
	switch l.value {
	case server.StringValueType:
		return []telem.DataType{telem.StringT}
	case server.WholeValueType:
		return config.NumberTypes(telem.DataType(l.dataType))
	default:
		return config.DigitalTypes()
	}
}
