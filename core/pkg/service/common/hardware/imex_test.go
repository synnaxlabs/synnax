// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Imports", func() {
	Describe("IsFound", func() {
		It("Should hold for each type whose devices a scan finds", func() {
			Expect(lo.Filter(resource.DeviceTypes(), func(
				t resource.Type, _ int,
			) bool {
				return hardware.IsFound(t)
			})).To(ConsistOf(
				resource.TypeEtherCATMaster,
				resource.TypeEtherCATSlave,
				resource.TypeLabjackDevice,
				resource.TypeNIChassis,
				resource.TypeNIDevice,
			))
		})

		It("Should not hold for a record that is no device", func() {
			Expect(hardware.IsFound(resource.TypeTask)).To(BeFalse())
		})
	})

	Describe("IntegrationOf", func() {
		It("Should return an integration for each type of device", func() {
			Expect(resource.DeviceTypes()).To(HaveEach(Satisfy(
				func(t resource.Type) bool {
					i, ok := hardware.IntegrationOf(t)
					return ok && i.IsValid()
				},
			)))
			Expect(MustBeOK(hardware.IntegrationOf(resource.TypeOPCUAServer))).
				To(Equal(rack.IntegrationOpc))
		})

		It("Should return false for a record that is no device", func() {
			_, ok := hardware.IntegrationOf(resource.TypeTask)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("NewNotFoundError", func() {
		DescribeTable("Should name the device and the place that must hold it",
			func(opts imex.ImportOptions, place string) {
				Expect(hardware.NewNotFoundError(
					"T7", resource.TypeLabjackDevice, opts,
				)).To(SatisfyAll(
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
})
