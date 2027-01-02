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
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MatchDevices", func() {
	var (
		node testutil.Node
		svc  *channel.Service
		a, b channel.Channel
		// asked holds the devices, and read the snapshot, of the last call to
		// DevicePoints.
		asked []resource.ID
		read  gorp.Snapshot
		left  = resource.ID{Type: "labjack", Key: "left"}
		right = resource.ID{Type: "labjack", Key: "right"}
	)
	open := func(ctx SpecContext, cfgs ...channel.ServiceConfig) {
		GinkgoHelper()
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node, cfgs...)
		chs := []channel.Channel{
			{Handle: "a", DataType: telem.Float32T, Virtual: true},
			{Handle: "b", DataType: telem.Float32T, Virtual: true},
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		a, b = chs[0], chs[1]
	}
	// onDevices puts a on left and b on right.
	onDevices := channel.ServiceConfig{
		DevicePoints: func(
			_ context.Context,
			snap gorp.Snapshot,
			devices []resource.ID,
			allowed func(resource.ID) bool,
		) ([]channel.Point, error) {
			GinkgoHelper()
			// The filter counts a task that the subject cannot retrieve.
			Expect(allowed).To(BeNil())
			asked, read = devices, snap
			var points []channel.Point
			for _, d := range devices {
				if d == left {
					points = append(points, channel.Point{Device: d, Channel: a.Key()})
				} else {
					points = append(points, channel.Point{Device: d, Channel: b.Key()})
				}
			}
			return points, nil
		},
	}
	matched := func(
		ctx SpecContext,
		q channel.Retrieve,
		snap gorp.Snapshot,
	) []channel.Key {
		GinkgoHelper()
		var res []channel.Channel
		Expect(q.
			Where(channel.MatchKeys(a.Key(), b.Key())).
			Entries(&res).
			Exec(ctx, snap)).To(Succeed())
		return channel.KeysFromChannels(res)
	}

	It(
		"Should match the channels at the points that DevicePoints returns",
		func(ctx SpecContext) {
			open(ctx, onDevices)
			q := svc.NewRetrieve().Where(channel.MatchDevices(left))
			Expect(matched(ctx, q, node.DB)).To(ConsistOf(a.Key()))
			Expect(asked).To(Equal([]resource.ID{left}))
		},
	)

	It("Should pass DevicePoints the snapshot that the query reads", func(
		ctx SpecContext,
	) {
		open(ctx, onDevices)
		tx := DeferClose(node.DB.OpenTx())
		matched(ctx, svc.NewRetrieve().Where(channel.MatchDevices(left)), tx)
		Expect(read).To(BeIdenticalTo(gorp.Snapshot(tx)))
	})

	It("Should leave out a device that Allow refuses, set before or after Where", func(
		ctx SpecContext,
	) {
		open(ctx, onDevices)
		allowed := func(id resource.ID) bool { return id != left }
		both := channel.MatchDevices(left, right)
		Expect(matched(ctx, svc.NewRetrieve().Allow(allowed).Where(both), node.DB)).
			To(ConsistOf(b.Key()))
		Expect(asked).To(Equal([]resource.ID{right}))
		Expect(matched(ctx, svc.NewRetrieve().Where(both).Allow(allowed), node.DB)).
			To(ConsistOf(b.Key()))
	})

	It("Should fail a query on a service with no DevicePoints", func(
		ctx SpecContext,
	) {
		open(ctx)
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchDevices(left)).
			Entries(&res).
			Exec(ctx, node.DB)).
			To(MatchError(ContainSubstring("no source of the channels of devices")))
	})
})

var _ = Describe("Search by point", func() {
	var (
		node testutil.Node
		svc  *channel.Service
		// valve is at AIN2 of left, pump at DIO8 of left, which is also EIO0, and tank
		// at AIN2 of right, and heater at AIN12 of left. The name of named holds "daq
		// left ain2".
		valve, pump, tank, heater, named channel.Channel
		// asked holds the devices of each call to DevicePoints, and read the snapshots
		// of each call to SearchDevices and DevicePoints.
		asked [][]resource.ID
		read  []gorp.Snapshot
		// rightTask is the task that uses right.
		rightTask = resource.ID{Type: resource.TypeTask, Key: "right"}
		left      = resource.ID{Type: resource.TypeLabjackDevice, Key: "left"}
		right     = resource.ID{Type: resource.TypeLabjackDevice, Key: "right"}
	)
	searchDevices := func(
		_ context.Context,
		snap gorp.Snapshot,
		term string,
		allowed func(resource.ID) bool,
	) ([]resource.Resource, error) {
		read = append(read, snap)
		names := map[resource.ID]string{left: "DAQ left", right: "DAQ right"}
		idx := search.New[resource.ID]()
		for id, name := range names {
			if allowed == nil || allowed(id) {
				idx.Set(id, name)
			}
		}
		return lo.Map(
			idx.Search(search.Query[resource.ID]{Term: term}).Keys,
			func(id resource.ID, _ int) resource.Resource {
				return resource.Resource{ID: id, Name: names[id]}
			},
		), nil
	}
	devicePoints := func(
		_ context.Context,
		snap gorp.Snapshot,
		devices []resource.ID,
		allowed func(resource.ID) bool,
	) ([]channel.Point, error) {
		asked, read = append(asked, devices), append(read, snap)
		points := []channel.Point{
			{Device: left, Address: "AIN12", Channel: heater.Key()},
			{Device: left, Address: "AIN2", Channel: valve.Key()},
			{
				Device:  left,
				Address: "DIO8",
				Names:   []string{"EIO0"},
				Channel: pump.Key(),
			},
			{Device: right, Address: "AIN2", Channel: tank.Key()},
		}
		return lo.Filter(points, func(p channel.Point, _ int) bool {
			return slices.Contains(devices, p.Device) &&
				(p.Device == left || allowed == nil || allowed(rightTask))
		}), nil
	}
	open := func(ctx SpecContext, cfg channel.ServiceConfig) {
		GinkgoHelper()
		asked, read = nil, nil
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node, cfg)
		chs := lo.Map(
			[]string{"valve", "pump", "tank", "heater", "daq_left_ain2"},
			func(name string, _ int) channel.Channel {
				return channel.Channel{
					Handle:   name,
					DataType: telem.Float32T,
					Virtual:  true,
				}
			},
		)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		valve, pump, tank, heater, named = chs[0], chs[1], chs[2], chs[3], chs[4]
	}
	full := channel.ServiceConfig{
		DevicePoints:  devicePoints,
		SearchDevices: searchDevices,
	}
	// every is an allowed that refuses nothing.
	every := func(resource.ID) bool { return true }
	refuse := func(ids ...resource.ID) func(resource.ID) bool {
		return func(id resource.ID) bool { return !slices.Contains(ids, id) }
	}
	// retrieve searches with Retrieve.ByPoint, and find with SearchByPoint.
	retrieve := func(
		ctx SpecContext,
		term string,
		allowed func(resource.ID) bool,
	) []string {
		GinkgoHelper()
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			ByPoint().
			Allow(allowed).
			Where(channel.MatchSearch(term)).
			Entries(&res).
			Exec(ctx, node.DB)).To(Succeed())
		return lo.Map(res, func(ch channel.Channel, _ int) string { return ch.Handle })
	}
	find := func(
		ctx SpecContext,
		term string,
		allowed func(resource.ID) bool,
	) []string {
		GinkgoHelper()
		res := MustSucceed(svc.SearchByPoint(ctx, node.DB, search.Query[resource.ID]{
			Term:   term,
			Except: func(id resource.ID) bool { return !allowed(id) },
		}))
		names := map[resource.ID]string{}
		for _, ch := range []channel.Channel{valve, pump, tank, heater, named} {
			names[ch.ResourceID()] = ch.Handle
		}
		return lo.Map(res.Keys, func(id resource.ID, _ int) string { return names[id] })
	}

	DescribeTable("Should find the channels at the points that a term names",
		func(ctx SpecContext, term string, expected []string) {
			open(ctx, full)
			Expect(retrieve(ctx, term, every)).To(Equal(expected))
			Expect(find(ctx, term, every)).To(Equal(expected))
		},
		Entry("the device and the address, after a name that matches",
			"daq left ain2", []string{"daq_left_ain2", "valve"}),
		Entry("the address first", "ain2 daq right", []string{"tank"}),
		Entry("words joined by dots", "daq_right.ain2", []string{"tank"}),
		Entry("the other name of an address", "left eio0", []string{"pump"}),
		Entry("the start of an address", "left dio", []string{"pump"}),
		Entry("the start of two addresses, in the order of the addresses",
			"daq left ain", []string{"daq_left_ain2", "valve", "heater"}),
		Entry("an address one digit off", "right ain3", []string{"daq_left_ain2"}),
		Entry("the name of a device alone", "daq right", []string{"daq_left_ain2"}),
		Entry("an address alone", "dio8", []string{}),
		Entry("the name of a channel alone", "tank", []string{"tank"}),
	)

	DescribeTable(
		"Should match by no device and no task that a subject cannot retrieve",
		func(ctx SpecContext, refused resource.ID) {
			open(ctx, full)
			Expect(retrieve(ctx, "right ain2", every)).To(Equal([]string{"tank"}))
			Expect(retrieve(ctx, "right ain2", refuse(refused))).
				ToNot(ContainElement("tank"))
			Expect(find(ctx, "right ain2", refuse(refused))).
				ToNot(ContainElement("tank"))
		},
		Entry("the device", right),
		Entry("the task", rightTask),
	)

	It("Should read no points when the name of a device matches every word", func(
		ctx SpecContext,
	) {
		open(ctx, full)
		retrieve(ctx, "daq left", every)
		Expect(asked).To(BeEmpty())
		retrieve(ctx, "left ain2", every)
		Expect(asked).To(Equal([][]resource.ID{{left}}))
	})

	It("Should skip each device whose name alone matches every word", func(
		ctx SpecContext,
	) {
		open(ctx, channel.ServiceConfig{
			DevicePoints: devicePoints,
			// The handle of right still holds its old name, "DAQ left".
			SearchDevices: func(
				context.Context, gorp.Snapshot, string, func(resource.ID) bool,
			) ([]resource.Resource, error) {
				return []resource.Resource{
					{ID: right, Name: "Bay 3"}, {ID: left, Name: "DAQ left"},
				}, nil
			},
		})
		Expect(retrieve(ctx, "daq left", every)).To(Equal([]string{"daq_left_ain2"}))
		Expect(asked).To(Equal([][]resource.ID{{right}}))
	})

	It("Should match names alone without ByPoint", func(ctx SpecContext) {
		open(ctx, full)
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchSearch("right ain2")).
			Entries(&res).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(res).ToNot(ContainElement(HaveField("Handle", "tank")))
		Expect(read).To(BeEmpty())
	})

	It("Should keep the matches that the other filters keep", func(ctx SpecContext) {
		open(ctx, full)
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			ByPoint().
			Where(channel.MatchSearch("daq ain2")).
			Where(channel.MatchKeys(tank.Key())).
			Entries(&res).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(res).To(HaveExactElements(HaveField("Handle", "tank")))
	})

	It("Should read through the snapshot of the query", func(ctx SpecContext) {
		open(ctx, full)
		tx := DeferClose(node.DB.OpenTx())
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			ByPoint().
			Where(channel.MatchSearch("left ain2")).
			Entries(&res).
			Exec(ctx, tx)).To(Succeed())
		MustSucceed(svc.SearchByPoint(
			ctx, tx, search.Query[resource.ID]{Term: "left ain2"},
		))
		Expect(read).To(HaveLen(4))
		Expect(read).To(HaveEach(BeIdenticalTo(gorp.Snapshot(tx))))
	})

	DescribeTable("Should return the error of a source",
		func(ctx SpecContext, cfg channel.ServiceConfig, message string) {
			open(ctx, cfg)
			var res []channel.Channel
			Expect(svc.NewRetrieve().
				ByPoint().
				Where(channel.MatchSearch("left ain2")).
				Entries(&res).
				Exec(ctx, node.DB)).To(MatchError(ContainSubstring(message)))
			Expect(svc.SearchByPoint(
				ctx, node.DB, search.Query[resource.ID]{Term: "left ain2"},
			)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("no sources", channel.ServiceConfig{},
			"no source of the channels of devices"),
		Entry("no SearchDevices", channel.ServiceConfig{DevicePoints: devicePoints},
			"no source of the channels of devices"),
		Entry("a failed search of devices", channel.ServiceConfig{
			DevicePoints: devicePoints,
			SearchDevices: func(
				context.Context, gorp.Snapshot, string, func(resource.ID) bool,
			) ([]resource.Resource, error) {
				return nil, errors.New("no devices")
			},
		}, "no devices"),
		Entry("a failed read of points", channel.ServiceConfig{
			DevicePoints: func(
				context.Context, gorp.Snapshot, []resource.ID, func(resource.ID) bool,
			) ([]channel.Point, error) {
				return nil, errors.New("no points")
			},
			SearchDevices: searchDevices,
		}, "no points"),
	)
})
