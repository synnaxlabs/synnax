// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"context"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

// configsBeforeFill brings the stored configs to the shape that fillFromEntries reads.
// The config tables skip these migrations when they open.
func configsBeforeFill(devices *device.Service) map[string][]gorp.Migration {
	slaves := legacySlavesOf(devices)
	return map[string][]gorp.Migration{
		types.Name[ReadConfig]():  {v2.NewReadMigration(slaves), v3.ReadMigration},
		types.Name[WriteConfig](): {v2.NewWriteMigration(slaves), v3.WriteMigration},
	}
}

// legacySlavesOf reads the PDO entries of the EtherCAT slaves in the legacy device
// table. With nil devices it finds no slave.
func legacySlavesOf(devices *device.Service) v2.Slaves[string] {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []string,
	) (map[string]v2.Slave, error) {
		if devices == nil {
			return nil, nil
		}
		var found []device.Device
		if err := gorp.BindValues(
			devices.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](keys...)).
				SkipMissingKeys(),
			&found,
		).Exec(ctx, snap); err != nil {
			return nil, err
		}
		slaves := make(map[string]v2.Slave, len(found))
		for _, d := range found {
			var props struct {
				PDOs v2.Slave `json:"pdos"`
			}
			if !strings.EqualFold(d.Make, "ethercat") ||
				device.Decode(d, &props) != nil {
				// The cutover drops a slave that does not decode and reports it.
				continue
			}
			slaves[d.Key] = props.PDOs
		}
		return slaves, nil
	}
}

// legacyBindings holds the channels that a legacy slave gives its entries.
type legacyBindings struct {
	reads  []legacyReadBinding
	writes []legacyWriteBinding
}

// entryFiller gives the entries of the stored tasks the channels that their slaves
// bind.
type entryFiller struct {
	config.Filler
	slaves map[device.Key]legacyBindings
}

// fillFromEntries gives each entry of a stored EtherCAT task that holds no channel the
// one that its slave binds at the address of the entry. It keeps every channel that an
// entry holds. It leaves an entry with no channel when the bound channel does not exist
// or does not fit the entry, and when an enabled entry of the task uses it.
func fillFromEntries(
	ctx context.Context,
	tx gorp.Tx,
	channels *channel.Service,
	rows []legacyRow,
) error {
	f := entryFiller{slaves: make(map[device.Key]legacyBindings, len(rows))}
	keys := make(set.Set[channel.Key])
	for _, r := range rows {
		// A map that does not decode gives no channel, and the other map still does.
		reads, err := r.props.Read.reads()
		if err != nil {
			reads = nil
		}
		writes, err := r.props.Write.writes()
		if err != nil {
			writes = nil
		}
		f.slaves[r.Key] = legacyBindings{reads: reads, writes: writes}
		for _, b := range reads {
			keys.Add(b.Channel)
		}
		for _, b := range writes {
			keys.Add(b.Command, b.State)
		}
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

func (f entryFiller) fillRead(c *v3.ReadConfig) bool {
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled {
			used.Add(base.Channel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch, ok := c.Channels[i].Variant.(v3.EntryReadChannel)
		if !ok {
			continue
		}
		scaled := false
		switch ch.Scale.Variant.(type) {
		case nil, taskv2.NoneScale:
		default:
			scaled = true
		}
		// An entry can have one binding per data type, and only the type tells them
		// apart.
		accepts := []telem.DataType{ch.DataType}
		if scaled || ch.Calibrated {
			accepts[0] = telem.Float64T
		}
		for _, b := range f.slaves[ch.Device].reads {
			if b.Index == ch.Index && b.SubIndex == ch.SubIndex &&
				b.Scaled == scaled && b.Calibrated == ch.Calibrated &&
				f.Take(&ch.Channel, b.Channel, accepts, ch.Disabled, used) {
				c.Channels[i].Variant = ch
				filled = true
			}
		}
	}
	return filled
}

func (f entryFiller) fillWrite(c *v3.WriteConfig) bool {
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled {
			used.Add(base.CmdChannel, base.StateChannel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch, ok := c.Channels[i].Variant.(v3.EntryWriteChannel)
		if !ok {
			continue
		}
		for _, b := range f.slaves[ch.Device].writes {
			if b.Index == ch.Index && b.SubIndex == ch.SubIndex && f.TakeOutput(
				&ch.CmdChannel, &ch.StateChannel, b.Command, b.State,
				config.NumberTypes(ch.DataType), ch.Disabled, used,
			) {
				c.Channels[i].Variant = ch
				filled = true
			}
		}
	}
	return filled
}
