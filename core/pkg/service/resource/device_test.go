// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package resource identifies each Core record by type and key. Its Service searches
// and retrieves records of every type.
package resource_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("Device", func() {
	Describe("DeviceTypes", func() {
		It("Should return a new list each time", func() {
			first := resource.DeviceTypes()
			first[0] = resource.TypeRack
			Expect(resource.DeviceTypes()).ToNot(ContainElement(resource.TypeRack))
		})
	})

	DescribeTable("IsDevice",
		func(t resource.Type, device bool) {
			Expect(resource.IsDevice(t)).To(Equal(device))
		},
		Entry("a device in a rack", resource.TypeNIDevice, true),
		Entry("a device of another device", resource.TypeEtherCATSlave, true),
		Entry("a bus", resource.TypeCANBus, true),
		Entry("a rack", resource.TypeRack, false),
		Entry("a channel", resource.TypeChannel, false),
	)
})
