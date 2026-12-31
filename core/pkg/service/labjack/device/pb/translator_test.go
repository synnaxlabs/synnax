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
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a device with its status", func() {
		key := uuid.New()
		d := device.Device{
			Key:        key,
			Rack:       rack.NewKey(1, 2),
			Name:       "T7",
			Serial:     470012345,
			Connection: device.ConnectionEthernet,
			Identifier: "t7",
			Model:      device.ModelT7,
			Status: &device.Status{
				Key:     "status",
				Owner:   new(device.ResourceID(key)),
				Variant: status.VariantSuccess,
				Message: "Device present",
				Labels:  []label.Key{uuid.New()},
				Details: device.StatusDetails{Rack: rack.NewKey(1, 2), Device: key},
			},
		}
		translated := MustSucceed(pb.DeviceToPB(d))
		Expect(pb.DeviceFromPB(translated)).To(Equal(d))
	})

	It("Should reject an unknown connection", func() {
		Expect(pb.ConnectionToPB(device.Connection("serial"))).Error().
			To(MatchError(ContainSubstring("unrecognized device.Connection value")))
	})
})
