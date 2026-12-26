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
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a controller with its bindings", func() {
		c := controller.Controller{
			Key:     uuid.New(),
			Rack:    rack.NewKey(1, 2),
			Name:    "PLC",
			Address: net.Address{Host: "plc.local", Port: new(uint16(44819))},
			Path:    "1,3",
			Reads:   []controller.Read{{Key: "2", Tag: "Speed", Channel: 2}},
			Writes: []controller.Write{
				{Key: "5", Tag: "Program:Main.Start", Channel: 5},
			},
		}
		encoded := MustSucceed(pb.ControllerToPB(c))
		Expect(pb.ControllerFromPB(encoded)).To(Equal(c))
	})
})
