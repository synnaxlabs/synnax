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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Rack of a task", func() {
	It("Should store a task of a device on the rack of the device", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		l := MustOpenContext(layer.Open(ctx, node))
		var coreRack rack.Rack
		Expect(l.Rack.NewRetrieve().
			Where(rack.MatchNames(fmt.Sprintf("Node %d", node.Identity.HostKey))).
			Entry(&coreRack).
			Exec(ctx, node.DB)).To(Succeed())
		dev := labjackdevice.Device{
			Rack:       l.Rack.EmbeddedKey,
			Name:       "T7-0001",
			Serial:     470010001,
			Connection: labjackdevice.ConnectionUSB,
			Model:      labjackdevice.ModelT7,
			Ports:      labjackdevice.Ports{Variant: labjackdevice.T7Ports{}},
		}
		t := task.Task{Name: "Write", Type: "labjack_write", Rack: &coreRack.Key}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.LabJack.Devices.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			t.Config = msgpack.EncodedJSON{
				"state_rate": 10, "device": dev.Key.String(),
			}
			return l.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		var stored task.Task
		Expect(l.Task.NewRetrieve().
			Where(task.MatchKeys(t.Key)).
			Entry(&stored).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(stored.Rack).To(HaveValue(Equal(l.Rack.EmbeddedKey)))
	})
})
