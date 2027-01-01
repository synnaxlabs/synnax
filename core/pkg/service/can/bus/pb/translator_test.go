// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus/pb"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Translator", func() {
	newBus := func() bus.Bus {
		return bus.Bus{
			Key:     uuid.New(),
			Rack:    rack.NewKey(1, 2),
			Name:    "Engine bus",
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
			Bitrate: 500000,
		}
	}

	It("Should round trip a bus with CAN FD and a status", func() {
		b := newBus()
		b.Fd = &bus.FD{DataBitrate: 5000000}
		b.ListenOnly = true
		b.Status = &bus.Status{
			Key:     "status",
			Owner:   new(bus.ResourceID(b.Key)),
			Variant: status.VariantSuccess,
			Message: "Bus open",
			Labels:  []label.Key{uuid.New()},
			Details: bus.StatusDetails{
				Rack:        rack.NewKey(1, 2),
				Bus:         b.Key,
				Connected:   true,
				State:       bus.StateErrorPassive,
				TxErrors:    new(uint16(128)),
				RxErrors:    new(uint16(0)),
				ErrorFrames: 5_000_000_000,
				Dropped:     7,
				Overruns:    2,
				BusLoad:     new(uint8(37)),
			},
		}
		Expect(pb.BusFromPB(MustSucceed(pb.BusToPB(b)))).To(Equal(b))
	})

	It("Should round trip a classic bus with no CAN FD", func() {
		b := newBus()
		Expect(pb.BusFromPB(MustSucceed(pb.BusToPB(b)))).To(Equal(b))
	})

	It("Should round trip a bus on a Kvaser adapter", func() {
		b := newBus()
		b.Adapter = bus.Adapter{Variant: bus.KvaserAdapter{
			Ean:       "73-30130-01424-4",
			Serial:    21728,
			Interface: 1,
		}}
		Expect(pb.BusFromPB(MustSucceed(pb.BusToPB(b)))).To(Equal(b))
	})

	It("Should round trip a bus on a gs_usb adapter", func() {
		b := newBus()
		b.Adapter = bus.Adapter{Variant: bus.GsUSBAdapter{
			Serial:    "0042002F3033510D35323839",
			Interface: 1,
		}}
		Expect(pb.BusFromPB(MustSucceed(pb.BusToPB(b)))).To(Equal(b))
	})

	It("Should reject a protobuf adapter with no variant", func() {
		encoded := MustSucceed(pb.BusToPB(newBus()))
		encoded.Adapter = &pb.Adapter{}
		Expect(pb.BusFromPB(encoded)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("Adapter: no variant set")),
		))
	})
})
