// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Imports", func() {
	Describe("NewNotFoundError", func() {
		DescribeTable("Should name the device and the place that must hold it",
			func(opts imex.ImportOptions, place string) {
				err := hardware.NewNotFoundError("T7", resource.TypeLabjackDevice, opts)
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						`name: no LabJack device named "T7" is in `+place+
							": a scan must find the device first, and the device "+
							"must then be in "+place+" with this name",
					)),
				))
			},
			Entry("a project",
				imex.ImportOptions{Parent: project.ResourceID(uuid.New())},
				"the project",
			),
			Entry("Global", imex.ImportOptions{}, "Global"),
		)
	})

	Describe("OwnersOf", func() {
		var (
			r = rack.Key(65538)
			p = uuid.New()
		)

		It("Should return the rack and the project of the options", func() {
			gotRack, gotProject := MustSucceed2(hardware.OwnersOf(imex.ImportOptions{
				Rack: r.ResourceID(), Parent: project.ResourceID(p), Tree: true,
			}))
			Expect(gotRack).To(Equal(r))
			Expect(gotProject).To(HaveValue(Equal(p)))
		})

		It("Should return no project for a global device", func() {
			_, gotProject := MustSucceed2(hardware.OwnersOf(imex.ImportOptions{
				Rack: r.ResourceID(), Tree: true,
			}))
			Expect(gotProject).To(BeNil())
		})

		DescribeTable("Should refuse options", func(
			opts imex.ImportOptions, message string,
		) {
			Expect(hardware.OwnersOf(opts)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
			Entry("with no rack",
				imex.ImportOptions{Tree: true}, "rack: pick the rack of the device"),
			Entry("with a rack of another type",
				imex.ImportOptions{Rack: project.ResourceID(p), Tree: true}, "rack: "),
			Entry("with a parent that is no project",
				imex.ImportOptions{
					Rack: r.ResourceID(), Parent: r.ResourceID(), Tree: true,
				}, "parent: "),
		)
	})

	Describe("KeyBindings", func() {
		type binding struct {
			key     string
			channel channel.Key
		}
		fields := func(b *binding) (*string, channel.Key) { return &b.key, b.channel }

		It("Should keep the keys that the bindings have", func() {
			bindings := []binding{{key: "a", channel: 1}, {key: "b", channel: 2}}
			hardware.KeyBindings([]binding{{key: "c", channel: 1}}, bindings, fields)
			Expect(bindings).To(Equal(
				[]binding{{key: "a", channel: 1}, {key: "b", channel: 2}},
			))
		})

		It("Should take the key of the stored binding of the channel", func() {
			bindings := []binding{{channel: 2}, {channel: 1}}
			hardware.KeyBindings(
				[]binding{{key: "a", channel: 1}, {key: "b", channel: 2}},
				bindings,
				fields,
			)
			Expect(bindings).To(Equal(
				[]binding{{key: "b", channel: 2}, {key: "a", channel: 1}},
			))
		})

		It("Should make a new key for any other binding", func() {
			// The first binding holds the key of the stored binding of channel 2.
			bindings := []binding{
				{key: "b", channel: 1}, {channel: 2}, {channel: 3}, {channel: 3},
			}
			hardware.KeyBindings(
				[]binding{{key: "b", channel: 2}, {key: "c", channel: 3}},
				bindings,
				fields,
			)
			Expect(bindings[0].key).To(Equal("b"))
			Expect(bindings[2].key).To(Equal("c"))
			first := MustSucceed(uuid.Parse(bindings[1].key))
			second := MustSucceed(uuid.Parse(bindings[3].key))
			Expect(first).ToNot(Equal(second))
		})
	})
})
