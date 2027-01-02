// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// createLabJack stores a LabJack device with a name.
func createLabJack(tx gorp.Tx, ctx SpecContext, name string) device.Device {
	GinkgoHelper()
	d := device.Device{
		Rack:       layer.Rack.EmbeddedKey,
		Name:       name,
		Serial:     rand.Uint32() | 1,
		Connection: device.ConnectionUSB,
		Model:      device.ModelT7,
	}
	Expect(layer.LabJack.Devices.NewWriter(tx).Create(ctx, &d)).To(Succeed())
	return d
}

var _ = Describe("Search by point", func() {
	var (
		u user.User
		// word is a part of the name of each device that no other spec uses.
		word        string
		left, right device.Device
		// valve is at AIN2 and pump at DIO8 of left, and tank at AIN2 of right.
		valve, pump, tank      channel.Channel
		leftTask, rightTask    task.Task
		channels, tasks, units resource.ID
	)
	createReadTask := func(
		ctx SpecContext,
		dev device.Device,
		ports map[string]channel.Key,
	) task.Task {
		GinkgoHelper()
		tsk := task.Task{
			Name: "read " + uuid.New().String(),
			Type: "labjack_read",
			Config: msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": lo.MapToSlice(ports, func(port string, ch channel.Key) any {
					kind := "analog"
					if port[0] == 'D' {
						kind = "digital"
					}
					return map[string]any{
						"type": kind, "key": port, "port": port, "channel": ch,
					}
				}),
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		return tsk
	}
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, layer)
		channels = resource.ID{Type: resource.TypeChannel}
		tasks = resource.ID{Type: resource.TypeTask}
		units = resource.ID{Type: resource.TypeLabjackDevice}
		word = "daq" + uuid.New().String()[:8]
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			left = createLabJack(tx, ctx, word+" left")
			right = createLabJack(tx, ctx, word+" right")
			return nil
		})).To(Succeed())
		valve = createChannel(ctx, telem.Float32T)
		pump = createChannel(ctx, telem.Uint8T)
		tank = createChannel(ctx, telem.Float32T)
		leftTask = createReadTask(ctx, left, map[string]channel.Key{
			"AIN2": valve.Key(), "DIO8": pump.Key(),
		})
		rightTask = createReadTask(ctx, right, map[string]channel.Key{
			"AIN2": tank.Key(),
		})
	})

	find := func(
		ctx SpecContext,
		req apichannel.RetrieveRequest,
	) channel.Keys {
		GinkgoHelper()
		res := MustSucceed(retrieveChannels(AuthedCtx(ctx, u), req))
		return lo.Map(res.Channels, func(ch apichannel.Channel, _ int) channel.Key {
			return ch.Key
		})
	}
	byPoint := func(ctx SpecContext, term string) channel.Keys {
		GinkgoHelper()
		return find(ctx, apichannel.RetrieveRequest{SearchTerm: term, ByPoint: true})
	}

	It("Should find a channel by its device and the address on it", func(
		ctx SpecContext,
	) {
		GrantRetrieve(ctx, db, layer, u, channels, tasks, units)
		Expect(byPoint(ctx, word+" left ain2")).To(Equal(channel.Keys{valve.Key()}))
		Expect(byPoint(ctx, "ain2 "+word+" right")).To(Equal(channel.Keys{tank.Key()}))
		Expect(byPoint(ctx, word+" ain2")).
			To(ConsistOf(valve.Key(), tank.Key()))
	})

	It("Should find a digital line by both of its names", func(ctx SpecContext) {
		GrantRetrieve(ctx, db, layer, u, channels, tasks, units)
		Expect(byPoint(ctx, word+" left dio8")).To(Equal(channel.Keys{pump.Key()}))
		Expect(byPoint(ctx, word+" left eio0")).To(Equal(channel.Keys{pump.Key()}))
	})

	It(
		"Should give the other names of an address with the uses",
		func(ctx SpecContext) {
			GrantRetrieve(ctx, db, layer, u, channels, tasks, units)
			pointsOf := func(ch channel.Key) []apichannel.Point {
				GinkgoHelper()
				res := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, u),
					apichannel.RetrieveRequest{
						Where: &channel.Where{
							Key: &filter.Set[channel.Key]{In: channel.Keys{ch}},
						},
						IncludeUses: true,
					},
				))
				Expect(res.Channels).To(HaveLen(1))
				Expect(res.Channels[0].Uses).To(HaveLen(1))
				return res.Channels[0].Uses[0].Points
			}
			id := left.ResourceID()
			Expect(pointsOf(pump.Key())).To(Equal([]apichannel.Point{
				{Device: &id, Address: "DIO8", Names: []string{"EIO0"}},
			}))
			Expect(pointsOf(valve.Key())).To(Equal([]apichannel.Point{
				{Device: &id, Address: "AIN2"},
			}))
		},
	)

	It("Should find nothing by a device alone, or without the flag", func(
		ctx SpecContext,
	) {
		GrantRetrieve(ctx, db, layer, u, channels, tasks, units)
		Expect(byPoint(ctx, word+" left")).To(BeEmpty())
		Expect(find(ctx, apichannel.RetrieveRequest{SearchTerm: word + " left ain2"})).
			To(BeEmpty())
	})

	It("Should search only within the where of the request", func(ctx SpecContext) {
		GrantRetrieve(ctx, db, layer, u, channels, tasks, units)
		Expect(find(ctx, apichannel.RetrieveRequest{
			SearchTerm: word + " ain2",
			ByPoint:    true,
			Where: &channel.Where{
				Devices: []resource.ID{device.ResourceID(right.Key)},
			},
		})).To(Equal(channel.Keys{tank.Key()}))
	})

	It("Should match by no device that the caller cannot retrieve", func(
		ctx SpecContext,
	) {
		GrantRetrieve(ctx, db, layer, u, channels, tasks, device.ResourceID(right.Key))
		Expect(byPoint(ctx, word+" ain2")).To(Equal(channel.Keys{tank.Key()}))
		Expect(byPoint(ctx, word+" left ain2")).To(BeEmpty())
	})

	It("Should match by no task that the caller cannot retrieve", func(
		ctx SpecContext,
	) {
		GrantRetrieve(
			ctx,
			db,
			layer,
			u,
			channels,
			units,
			task.ResourceID(rightTask.Key),
		)
		Expect(byPoint(ctx, word+" ain2")).To(Equal(channel.Keys{tank.Key()}))
		GrantRetrieve(ctx, db, layer, u, task.ResourceID(leftTask.Key))
		Expect(byPoint(ctx, word+" ain2")).To(ConsistOf(valve.Key(), tank.Key()))
	})

	It("Should still refuse the search term of a strict retrieve", func(
		ctx SpecContext,
	) {
		Expect(retrieveChannels(AuthedCtx(ctx, u), apichannel.RetrieveRequest{
			SearchTerm: word, ByPoint: true, Strict: true,
		})).Error().To(MatchError(ContainSubstring("takes no search term")))
	})
})
