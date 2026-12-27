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
	"fmt"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
)

// A place leaves out the byte and word order: the Console binds a value without them,
// and the Python client with them.

func coilPlace(address uint16) string { return fmt.Sprintf("coil %d", address) }

func discreteInputPlace(address uint16) string {
	return fmt.Sprintf("discrete input %d", address)
}

func numberPlace(table string, address uint16, dataType telem.DataType) string {
	return fmt.Sprintf("%s %d as %s", table, address, dataType)
}

func bitPlace(table string, address uint16, bit uint8) string {
	return fmt.Sprintf("bit %d of %s %d", bit, table, address)
}

func stringPlace(table string, address, length uint16) string {
	return fmt.Sprintf("%s %d as a string of %d", table, address, length)
}

const (
	holdingTable = "holding register"
	inputTable   = "input register"
	// writePrefix sets the places of commands apart from those of reads.
	writePrefix = "write of "
)

func valuePlace(table string, address uint16, value server.Value) string {
	switch v := value.Variant.(type) {
	case server.WholeValue:
		return numberPlace(table, address, telem.DataType(v.DataType))
	case server.BitValue:
		return bitPlace(table, address, v.Bit)
	case server.StringValue:
		return stringPlace(table, address, v.Length)
	default:
		return ""
	}
}

func readLocationPlace(l server.Location) string {
	switch l := l.Variant.(type) {
	case server.CoilLocation:
		return coilPlace(l.Address)
	case server.DiscreteInputLocation:
		return discreteInputPlace(l.Address)
	case server.HoldingRegisterLocation:
		return valuePlace(holdingTable, l.Address, l.Value)
	case server.InputRegisterLocation:
		return valuePlace(inputTable, l.Address, l.Value)
	default:
		return ""
	}
}

func writeLocationPlace(l server.WriteLocation) string {
	switch l := l.Variant.(type) {
	case server.CoilWriteLocation:
		return writePrefix + coilPlace(l.Address)
	case server.HoldingRegisterWriteLocation:
		switch v := l.Value.Variant.(type) {
		case server.WholeWriteValue:
			return writePrefix +
				numberPlace(holdingTable, l.Address, telem.DataType(v.DataType))
		case server.BitWriteValue:
			return writePrefix + bitPlace(holdingTable, l.Address, v.Bit)
		}
	}
	return ""
}

// places returns a wiring.Reader of the Modbus servers that servers holds.
func places(servers *server.Service) wiring.Reader {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		key server.Key,
	) (wiring.Places, error) {
		var srv server.Server
		if err := servers.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&srv).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		places := make(wiring.Places)
		for _, r := range srv.Reads {
			places.Add(readLocationPlace(r.Location), r.Channel)
		}
		for _, w := range srv.Writes {
			places.Add(writeLocationPlace(w.Location), w.Channel)
		}
		return places, nil
	}
}

func readPlace(ch ReadChannel) string {
	switch v := ch.Variant.(type) {
	case CoilReadChannel:
		return coilPlace(v.Address)
	case DiscreteInputReadChannel:
		return discreteInputPlace(v.Address)
	case HoldingRegisterReadChannel:
		return numberPlace(holdingTable, v.Address, v.DataType)
	case InputRegisterReadChannel:
		return numberPlace(inputTable, v.Address, v.DataType)
	case HoldingRegisterBitReadChannel:
		return bitPlace(holdingTable, v.Address, v.Bit)
	case InputRegisterBitReadChannel:
		return bitPlace(inputTable, v.Address, v.Bit)
	case HoldingRegisterStringReadChannel:
		return stringPlace(holdingTable, v.Address, v.Length)
	case InputRegisterStringReadChannel:
		return stringPlace(inputTable, v.Address, v.Length)
	default:
		return ""
	}
}

func writePlace(ch WriteChannel) string {
	switch v := ch.Variant.(type) {
	case CoilWriteChannel:
		return writePrefix + coilPlace(v.Address)
	case HoldingRegisterWriteChannel:
		return writePrefix + numberPlace(holdingTable, v.Address, v.DataType)
	case HoldingRegisterBitWriteChannel:
		return writePrefix + bitPlace(holdingTable, v.Address, v.Bit)
	default:
		return ""
	}
}

func readSlots(c *ReadConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, server.ResourceID)
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   readPlace(*ch),
			Path:    wiring.EntryPath(i, "channel"),
			Channel: ch.Base().Channel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.Channel = key
				ch.SetBase(base)
			},
		})
	}
	return slots
}

func writeSlots(c *WriteConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, server.ResourceID)
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   writePlace(*ch),
			Path:    wiring.EntryPath(i, "channel"),
			Channel: ch.Base().Channel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.Channel = key
				ch.SetBase(base)
			},
		})
	}
	return slots
}
