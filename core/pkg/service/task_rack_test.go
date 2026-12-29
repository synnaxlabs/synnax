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
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/copy"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Rack of a task", func() {
	var (
		db *gorp.DB
		l  *service.Layer
		// coreRack and driverRack are the racks of the Core and of its Driver.
		coreRack, driverRack rack.Key
		line                 link.Link
	)

	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		var own rack.Rack
		Expect(l.Rack.NewRetrieve().
			Where(rack.MatchNames(fmt.Sprintf("Node %d", node.Identity.HostKey))).
			Entry(&own).
			Exec(ctx, db)).To(Succeed())
		coreRack, driverRack = own.Key, l.Rack.EmbeddedKey
		Expect(coreRack).ToNot(Equal(driverRack))
		line = link.Link{Name: "Core B", Route: link.Route{Variant: link.DialRoute{
			Address:   net.Address{Host: "127.0.0.1", Port: new(uint16(1))},
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			s := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: "Key of Core B"},
			}}
			if err := l.Secret.NewWriter(tx).Create(
				ctx, &s, []byte("key"),
			); err != nil {
				return err
			}
			line.Secret = s.Base().Key
			return l.Link.NewWriter(tx).Create(ctx, &line)
		})).To(Succeed())
	})

	create := func(ctx SpecContext, t task.Task) task.Task {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}

	storedRack := func(ctx SpecContext, key task.Key) *rack.Key {
		GinkgoHelper()
		var t task.Task
		Expect(l.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, db)).To(Succeed())
		return t.Rack
	}

	DescribeTable("Should store a task of a link on the rack of the Core",
		func(ctx SpecContext, given func() *rack.Key) {
			t := create(ctx, task.Task{
				Name:   "Copy",
				Type:   linkcopy.TaskType,
				Rack:   given(),
				Config: msgpack.EncodedJSON{"link": line.Key.String()},
			})
			Expect(t.Rack).To(HaveValue(Equal(coreRack)))
			Expect(storedRack(ctx, t.Key)).To(HaveValue(Equal(coreRack)))
		},
		Entry("when a client names the rack of the Driver", func() *rack.Key {
			return new(driverRack)
		}),
		Entry("when a client names no rack", func() *rack.Key { return nil }),
	)

	It("Should take an edit of a task that names a deleted channel", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{Name: "p_01", DataType: telem.Int64T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		t := create(ctx, task.Task{
			Name: "Copy",
			Type: linkcopy.TaskType,
			Config: msgpack.EncodedJSON{
				"link": line.Key.String(),
				"sources": []any{map[string]any{
					"item": map[string]any{"type": "channel", "channel": ch.Key()},
				}},
			},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Task.NewWriter(tx).Apply(
				ctx,
				t.Key,
				task.NewSetAction(task.SetPayload{
					Path: []string{"config", "keeps_deleted"}, Value: true,
				}),
			)
			return err
		})).To(Succeed())
		Expect(storedRack(ctx, t.Key)).To(HaveValue(Equal(coreRack)))
	})

	It("Should store a task of a device on the rack of the device", func(
		ctx SpecContext,
	) {
		dev := labjackdevice.Device{
			Rack:       driverRack,
			Name:       "T7-0001",
			Serial:     470010001,
			Connection: labjackdevice.ConnectionUSB,
			Model:      labjackdevice.ModelT7,
			Ports:      labjackdevice.Ports{Variant: labjackdevice.T7Ports{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		t := create(ctx, task.Task{
			Name: "Write",
			Type: "labjack_write",
			Rack: new(coreRack),
			Config: msgpack.EncodedJSON{
				"state_rate": 10, "device": dev.Key.String(),
			},
		})
		Expect(storedRack(ctx, t.Key)).To(HaveValue(Equal(driverRack)))
	})
})
