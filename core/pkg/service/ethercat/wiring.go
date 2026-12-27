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
	"fmt"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

func readPlace(index uint16, subIndex uint8, samples slave.Samples) string {
	return fmt.Sprintf("%s samples of %s", samples, entryAddress(index, subIndex))
}

func writePlace(index uint16, subIndex uint8, kind string) string {
	return fmt.Sprintf("%s of %s", kind, entryAddress(index, subIndex))
}

// places returns a wiring.Reader of the EtherCAT slaves that slaves holds.
func places(slaves *slave.Service) wiring.Reader {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		key slave.Key,
	) (wiring.Places, error) {
		var sl slave.Slave
		if err := slaves.NewRetrieve().
			Where(slave.MatchKeys(key)).
			Entry(&sl).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		places := make(wiring.Places)
		for _, b := range sl.ReadBindings {
			places.Add(readPlace(b.Index, b.SubIndex, b.Samples), b.Channel)
		}
		for _, b := range sl.WriteBindings {
			places.Add(writePlace(b.Index, b.SubIndex, "command"), b.Command)
			places.AddOptional(writePlace(b.Index, b.SubIndex, "state"), b.State)
		}
		return places, nil
	}
}

// samplesOf returns the samples of its entry that ch writes to its channel.
func samplesOf(ch EntryReadChannel) slave.Samples {
	scaled := false
	switch ch.Scale.Variant.(type) {
	case nil, task.NoneScale:
	default:
		scaled = true
	}
	switch {
	case scaled && ch.Calibrated:
		return slave.SamplesCalibratedScaled
	case scaled:
		return slave.SamplesScaled
	case ch.Calibrated:
		return slave.SamplesCalibrated
	default:
		return slave.SamplesRaw
	}
}

// readSlots leaves out a channel that names its entry only by the name of its PDO.
func readSlots(c *ReadConfig) []wiring.Slot {
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		entry, ok := ch.Variant.(EntryReadChannel)
		if !ok {
			continue
		}
		slots = append(slots, wiring.Slot{
			Device:  config.DeviceID(entry.Device, slave.ResourceID),
			Place:   readPlace(entry.Index, entry.SubIndex, samplesOf(entry)),
			Path:    wiring.EntryPath(i, "channel"),
			Channel: entry.Channel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.Channel = key
				ch.SetBase(base)
			},
		})
	}
	return slots
}

// writeSlots leaves out a channel that names its entry only by the name of its PDO.
func writeSlots(c *WriteConfig) []wiring.Slot {
	slots := make([]wiring.Slot, 0, 2*len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		entry, ok := ch.Variant.(EntryWriteChannel)
		if !ok {
			continue
		}
		dev := config.DeviceID(entry.Device, slave.ResourceID)
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   writePlace(entry.Index, entry.SubIndex, "command"),
			Path:    wiring.EntryPath(i, "cmd_channel"),
			Channel: entry.CmdChannel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.CmdChannel = key
				ch.SetBase(base)
			},
		}, wiring.Slot{
			Device:  dev,
			Place:   writePlace(entry.Index, entry.SubIndex, "state"),
			Path:    wiring.EntryPath(i, "state_channel"),
			Channel: entry.StateChannel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.StateChannel = key
				ch.SetBase(base)
			},
		})
	}
	return slots
}
