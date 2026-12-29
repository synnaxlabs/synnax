// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Devices filter", func() {
	var (
		u           user.User
		left, right resource.ID
		// both is on the two devices, off is on left in an entry that is disabled, and
		// free is on none.
		both, onLeft, onRight, off, free channel.Channel
		tsk                              task.Task
	)
	createDevice := func(ctx SpecContext) resource.ID {
		GinkgoHelper()
		d := device.Device{
			Key:          uuid.New(),
			Rack:         layer.Rack.EmbeddedKey,
			Name:         "daq " + uuid.New().String(),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return device.ResourceID(d.Key)
	}
	entry := func(
		key string,
		dev resource.ID,
		port int,
		ch channel.Key,
		disabled bool,
	) map[string]any {
		return map[string]any{
			"type":     "ai_voltage",
			"key":      key,
			"device":   dev.Key,
			"port":     port,
			"channel":  ch,
			"disabled": disabled,
		}
	}
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, layer)
		left, right = createDevice(ctx), createDevice(ctx)
		both = createChannel(ctx, telem.Float32T)
		onLeft = createChannel(ctx, telem.Float32T)
		onRight = createChannel(ctx, telem.Float32T)
		off = createChannel(ctx, telem.Float32T)
		free = createChannel(ctx, telem.Float32T)
		tsk = task.Task{
			Name: "read " + uuid.New().String(),
			Type: "ni_analog_read",
			Config: msgpack.EncodedJSON{"channels": []any{
				entry("a", left, 0, both.Key(), false),
				entry("b", right, 0, both.Key(), false),
				entry("c", left, 1, onLeft.Key(), false),
				entry("d", right, 1, onRight.Key(), false),
				entry("e", left, 2, off.Key(), true),
				entry("f", left, 3, 0, false),
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
	})

	grant := func(ctx SpecContext, types ...resource.Type) {
		GinkgoHelper()
		ids := make([]resource.ID, len(types))
		for i, t := range types {
			ids[i] = resource.ID{Type: t}
		}
		GrantRetrieve(ctx, db, layer, u, ids...)
	}
	matched := func(ctx SpecContext, where channel.Where) channel.Keys {
		GinkgoHelper()
		res := MustSucceed(retrieveChannels(
			AuthedCtx(ctx, u),
			apichannel.RetrieveRequest{Where: &where},
		))
		keys := make(channel.Keys, len(res.Channels))
		for i, ch := range res.Channels {
			keys[i] = ch.Key
		}
		return keys
	}
	onDevices := func(ids ...resource.ID) channel.Where {
		return channel.Where{Devices: ids}
	}

	It("Should match the channels of the entries that name the device, a disabled one "+
		"included", func(ctx SpecContext) {
		grant(ctx, resource.TypeChannel, resource.TypeTask, left.Type)
		Expect(matched(ctx, onDevices(left))).
			To(ConsistOf(both.Key(), onLeft.Key(), off.Key()))
		Expect(matched(ctx, onDevices(right))).To(ConsistOf(both.Key(), onRight.Key()))
	})

	It("Should match a channel on several of the devices once", func(ctx SpecContext) {
		grant(ctx, resource.TypeChannel, resource.TypeTask, left.Type)
		Expect(matched(ctx, onDevices(left, right))).
			To(ConsistOf(both.Key(), onLeft.Key(), onRight.Key(), off.Key()))
	})

	It("Should match no channel of a device that no task uses, or of no device", func(
		ctx SpecContext,
	) {
		grant(ctx, resource.TypeChannel, resource.TypeTask, left.Type)
		Expect(matched(ctx, onDevices(createDevice(ctx)))).To(BeEmpty())
		Expect(matched(ctx, onDevices([]resource.ID{}...))).To(BeEmpty())
	})

	It("Should follow an entry to another device", func(ctx SpecContext) {
		grant(ctx, resource.TypeChannel, resource.TypeTask, left.Type)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Task.NewWriter(tx).Apply(ctx, tsk.Key, task.NewSetAction(
				task.SetPayload{
					Path:  []string{"config", "channels", "c", "device"},
					Value: right.Key,
				},
			))
			return err
		})).To(Succeed())
		Expect(matched(ctx, onDevices(left))).To(ConsistOf(both.Key(), off.Key()))
		Expect(matched(ctx, onDevices(right))).
			To(ConsistOf(both.Key(), onLeft.Key(), onRight.Key()))
	})

	It("Should count a task that the caller cannot retrieve", func(ctx SpecContext) {
		grant(ctx, resource.TypeChannel, left.Type)
		Expect(matched(ctx, onDevices(left))).
			To(ConsistOf(both.Key(), onLeft.Key(), off.Key()))
	})

	It("Should match no channel of a device that the caller cannot retrieve", func(
		ctx SpecContext,
	) {
		grant(ctx, resource.TypeChannel, resource.TypeTask)
		GrantRetrieve(ctx, db, layer, u, right)
		Expect(matched(ctx, onDevices(left))).To(BeEmpty())
		Expect(matched(ctx, onDevices(left, right))).
			To(ConsistOf(both.Key(), onRight.Key()))
		notLeft := onDevices(left)
		Expect(matched(ctx, channel.Where{Not: &notLeft})).
			To(ContainElements(onLeft.Key(), off.Key()))
	})

	It("Should match the other channels inside a not", func(ctx SpecContext) {
		grant(ctx, resource.TypeChannel, resource.TypeTask, left.Type)
		notLeft := onDevices(left)
		Expect(matched(ctx, channel.Where{Not: &notLeft})).To(SatisfyAll(
			ContainElements(onRight.Key(), free.Key()),
			Not(ContainElements(both.Key())),
			Not(ContainElements(onLeft.Key())),
		))
	})
})
