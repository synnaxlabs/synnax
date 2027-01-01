// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Names with spaces at an end of an older release", func() {
	It("Should number a label whose trimmed name is taken", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		c := color.Ref{Variant: color.FixedRef{Value: xcolor.Color{A: 255}}}
		Expect(gorp.WrapWriter[label.Key, *label.Label](n.DB).Set(
			ctx,
			&label.Label{Key: uuid.New(), Name: "Tank", Color: c},
			&label.Label{Key: uuid.New(), Name: "Tank ", Color: c},
		)).To(Succeed())
		forgetApplied(ctx, n.DB, "Label", "v63_trim_names")
		forgetApplied(ctx, n.DB, "Composition", "v63_number_duplicate_names")
		l := MustOpenContext(layer.Open(ctx, n))
		var stored []label.Label
		Expect(l.Label.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).To(Succeed())
		Expect(stored).To(ConsistOf(
			HaveField("Name", "Tank"),
			HaveField("Name", "Tank (1)"),
		))
	})

	DescribeTable(
		"Should copy the corrected name of a device to its typed device and its status",
		func(
			ctx SpecContext, name, expected string,
		) {
			key := uuid.MustParse("1a2b3c4d-0000-4000-8000-000000000000")
			n, _ := newLegacyDeviceNode(ctx, device.Device{
				Key:      key.String(),
				Name:     name,
				Make:     "can",
				Model:    "can",
				Location: "can1",
				Properties: msgpack.EncodedJSON{
					"backend": "socketcan", "port": "can1", "bitrate": 250000,
				},
			})
			markChainApplied(
				ctx, n.DB, types.Name[status.Status[any]](), statusversions.Migrations,
			)
			Expect(gorp.WrapWriter[status.Key, *status.Status[any]](n.DB).Set(
				ctx,
				&status.Status[any]{
					Key:     "legacy",
					Owner:   new(device.Device{Key: key.String()}.ResourceID()),
					Name:    name,
					Variant: status.VariantSuccess,
					Message: "Bus connected",
					Details: msgpack.EncodedJSON{"connected": true},
					Time:    telem.Now(),
				},
			)).To(Succeed())
			forgetApplied(ctx, n.DB, "Device", "v63_trim_names")
			l := MustOpenContext(layer.Open(ctx, n))
			var b bus.Bus
			Expect(l.CAN.Buses.NewRetrieve().
				Where(bus.MatchKeys(key)).
				Entry(&b).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(b.Name).To(Equal(expected))
			var carried status.Status[any]
			Expect(l.Status.NewRetrieve[any]().
				Where(status.MatchOwners[any](b.ResourceID())).
				Entry(&carried).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(carried.Name).To(Equal(expected))
			Expect(carried.Message).To(Equal("Bus connected"))
			var all []status.Status[any]
			Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(all).ToNot(ContainElement(HaveField("Name", name)))
		},
		Entry("with only spaces", "  ", "Device 1a2b3c4d"),
		Entry("with a space at the end", "Engine bus ", "Engine bus"),
	)
})
