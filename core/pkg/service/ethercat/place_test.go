// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Placement", func() {
	var (
		env   *racktestutil.Services
		svc   *ethercat.Service
		tasks *tasktestutil.Tasks
		// one and two are on one bus, and away is on another.
		one, two, away slave.Slave
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		svc = MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: env.DB})),
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     env.DB,
			Status: env.Status,
			Rack:   env.Rack,
			Stores: svc.Stores(),
		}))
		entry := func(index uint16, dt telem.DataType) slave.PDOEntry {
			return slave.PDOEntry{
				Name: "Value", Index: index, SubIndex: 1,
				BitLength: uint8(dt.Density()) * 8, DataType: dt,
			}
		}
		pdos := slave.PDOs{
			Inputs: []slave.InputEntry{
				{PDOEntry: entry(0x6000, telem.Int16T), PDOIndex: 0x1A00},
				{PDOEntry: entry(0x6010, telem.Int16T), PDOIndex: 0x1A01},
				{PDOEntry: entry(0x6020, telem.Int32T), PDOIndex: 0x1A02},
			},
			Outputs: []slave.OutputEntry{
				{PDOEntry: entry(0x7000, telem.Int16T), PDOIndex: 0x1600},
				{PDOEntry: entry(0x7010, telem.Int16T), PDOIndex: 0x1601},
			},
		}
		rack := env.Rack.EmbeddedKey
		bus := master.Master{Rack: rack, Name: "Bus", Interface: "eth0"}
		other := master.Master{Rack: rack, Name: "Other bus", Interface: "eth1"}
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			masters := svc.Masters.NewWriter(tx)
			if err := masters.Create(ctx, &bus); err != nil {
				return err
			}
			if err := masters.Create(ctx, &other); err != nil {
				return err
			}
			one = slave.Slave{Master: bus.Key, Name: "One", Serial: 1}
			two = slave.Slave{Master: bus.Key, Name: "Two", Serial: 2}
			away = slave.Slave{Master: other.Key, Name: "Away", Serial: 3}
			for _, s := range []*slave.Slave{&one, &two, &away} {
				s.Rack, s.VendorID, s.PDOs = rack, 2, pdos
				if err := svc.Slaves.NewWriter(tx).Create(ctx, s); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	})

	read := func() config.Store { return svc.Read }
	write := func() config.Store { return svc.Write }
	configure := func(ctx SpecContext, store config.Store, index int) uuid.UUID {
		GinkgoHelper()
		return MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"channels": []any{
				map[string]any{
					"type": "entry", "key": "a", "device": one.Key,
					"index": index, "sub_index": 1, "data_type": "int16",
				},
				map[string]any{
					"type": "unresolved", "key": "b", "device": one.Key, "pdo": "Value",
				},
			},
		}))
	}
	at := func(s slave.Slave, address string) config.Point {
		return config.Point{
			Entry: "a", Device: slave.ResourceID(s.Key), Address: address,
		}
	}
	set := func(field string, value any) patch.Set {
		return patch.Set{Path: []string{field}, Value: value}
	}

	Describe("Place", func() {
		DescribeTable("Should return the edits that move a channel on its slave",
			func(
				ctx SpecContext,
				store func() config.Store,
				from int,
				address string,
				edits ...patch.Set,
			) {
				key := configure(ctx, store(), from)
				Expect(store().Place(ctx, env.DB, key, at(one, address))).
					To(HaveField("Edits", Equal(edits)))
			},
			Entry("an input", read, 0x6000, "0x6010:01", set("index", uint16(0x6010))),
			Entry("an output", write, 0x7000, "0x7010:01",
				set("index", uint16(0x7010))),
			Entry("an address in lowercase", read, 0x6000, "0x6010:1",
				set("index", uint16(0x6010))),
			Entry("an entry of another data type", read, 0x6000, "0x6020:01",
				set("index", uint16(0x6020)), set("data_type", telem.Int32T)),
		)

		DescribeTable("Should return the edit that moves a channel to another slave",
			func(
				ctx SpecContext,
				store func() config.Store,
				from int,
				address string,
			) {
				key := configure(ctx, store(), from)
				Expect(store().Place(ctx, env.DB, key, at(two, address))).
					To(HaveField("Edits", Equal([]patch.Set{
						set("device", two.Key.String()),
					})))
			},
			Entry("an input", read, 0x6000, "0x6000:01"),
			Entry("an output", write, 0x7000, "0x7000:01"),
		)

		DescribeTable("Should return no edits for a channel that is already there",
			func(ctx SpecContext, store func() config.Store, from int) {
				key := configure(ctx, store(), from)
				points := MustSucceed(store().Points(ctx, env.DB, key))
				Expect(store().Place(ctx, env.DB, key, points[0])).
					To(HaveField("Edits", BeEmpty()))
			},
			Entry("an input", read, 0x6000),
			Entry("an output", write, 0x7000),
		)

		DescribeTable("Should refuse an address that the channel cannot use",
			func(
				ctx SpecContext,
				store func() config.Store,
				from int,
				address, message string,
			) {
				key := configure(ctx, store(), from)
				Expect(store().Place(ctx, env.DB, key, at(two, address))).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
			},
			Entry("an entry that the slave lacks", read, 0x6000, "0x6030:01",
				"Two has no entry 0x6030:01"),
			Entry("an output for an input", read, 0x6000, "0x7000:01",
				"Two has no entry 0x7000:01"),
			Entry("an input for an output", write, 0x7000, "0x6000:01",
				"Two has no entry 0x6000:01"),
			Entry("text", read, 0x6000, "Value", `an address such as "0x6000:01"`),
			Entry("an index that is too large", read, 0x6000, "0x16000:01",
				`an address such as "0x6000:01"`),
		)

		DescribeTable("Should refuse a channel that has no entry yet",
			func(ctx SpecContext, store func() config.Store, address string) {
				p := at(two, address)
				p.Entry = "b"
				Expect(store().Place(ctx, env.DB, configure(ctx, store(), 0), p)).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("pick one in the task first")),
				))
			},
			Entry("an input", read, "0x6000:01"),
			Entry("an output", write, "0x7000:01"),
		)

		DescribeTable("Should return an error for an entry that the config lacks",
			func(ctx SpecContext, store func() config.Store) {
				p := at(two, "0x6000:01")
				p.Entry = "gone"
				Expect(store().Place(ctx, env.DB, configure(ctx, store(), 0), p)).
					Error().To(MatchError(query.ErrNotFound))
			},
			Entry("an input", read),
			Entry("an output", write),
		)

		It("Should return an error for a slave that does not exist", func(
			ctx SpecContext,
		) {
			key := configure(ctx, svc.Read, 0x6000)
			gone := slave.Slave{Key: uuid.New()}
			Expect(svc.Read.Place(ctx, env.DB, key, at(gone, "0x6010:01"))).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Beside", func() {
		DescribeTable("Should let one task use the slaves of one bus",
			func(ctx SpecContext, store func() config.Store) {
				id := func(s slave.Slave) config.Point { return at(s, "") }
				Expect(store().Beside(ctx, env.DB, id(one).Device, id(two).Device)).
					To(BeTrue())
				Expect(store().Beside(ctx, env.DB, id(one).Device, id(away).Device)).
					To(BeFalse())
			},
			Entry("a read task", read),
			Entry("a write task", write),
		)
	})
})
