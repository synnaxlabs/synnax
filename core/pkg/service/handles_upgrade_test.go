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
	"context"
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Handles of an older release", func() {
	const (
		namesStep   = "v63_number_duplicate_names"
		handlesStep = "v63_fill_handles"
	)
	var n testutil.Node
	// start starts the services, calls f, and stops them.
	start := func(ctx context.Context, f func(*service.Layer)) {
		GinkgoHelper()
		l := MustSucceed(layer.Open(ctx, n))
		defer func() { Expect(l.Close(ctx)).To(Succeed()) }()
		f(l)
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		start(ctx, func(*service.Layer) {})
		forgetApplied(ctx, n.DB, "Composition", namesStep)
		forgetApplied(ctx, n.DB, "Composition", handlesStep)
	})

	It("Should fill the handles after it numbers the names, once", func(
		ctx SpecContext,
	) {
		Expect(gorp.WrapWriter[project.Key, *project.Project](n.DB).Set(
			ctx,
			&project.Project{Key: uuid.New(), Name: "Fridge"},
			&project.Project{Key: uuid.New(), Name: "Fridge"},
		)).To(Succeed())
		filled := func(l *service.Layer) {
			GinkgoHelper()
			var stored []project.Project
			Expect(l.Project.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(stored).To(ConsistOf(
				SatisfyAll(
					HaveField("Name", "Fridge"),
					HaveField("Handle", handle.Handle("fridge")),
				),
				SatisfyAll(
					HaveField("Name", "Fridge (1)"),
					HaveField("Handle", handle.Handle("fridge_1")),
				),
			))
		}
		start(ctx, filled)
		start(ctx, filled)
	})

	It("Should give a built-in role its handle before a role of a user", func(
		ctx SpecContext,
	) {
		// The first key in key order, so that only the built-in rule can put it last.
		mine := role.Role{
			Key:  uuid.MustParse("00000000-0000-4000-8000-000000000001"),
			Name: "owner",
		}
		roles := gorp.WrapWriter[role.Key, *role.Role](n.DB)
		var stored []role.Role
		start(ctx, func(l *service.Layer) {
			Expect(l.RBAC.Role.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).
				To(Succeed())
		})
		forgetApplied(ctx, n.DB, "Composition", handlesStep)
		for _, r := range stored {
			r.Handle = ""
			Expect(roles.Set(ctx, &r)).To(Succeed())
		}
		Expect(roles.Set(ctx, &mine)).To(Succeed())
		start(ctx, func(l *service.Layer) {
			var after []role.Role
			Expect(l.RBAC.Role.NewRetrieve().Entries(&after).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(after).To(HaveLen(len(stored) + 1))
			Expect(after).To(ContainElements(
				SatisfyAll(
					HaveField("Internal", true),
					HaveField("Handle", handle.Handle("owner")),
				),
				SatisfyAll(
					HaveField("Key", mine.Key),
					HaveField("Handle", handle.Handle("owner_2")),
				),
			))
		})
	})

	It("Should give Arcs and their folders the names that imports use", func(
		ctx SpecContext,
	) {
		handles := make(map[string]string)
		names := func(l *service.Layer) {
			GinkgoHelper()
			clear(handles)
			var arcs []arc.Arc
			Expect(l.Arc.NewRetrieve().Entries(&arcs).Exec(ctx, n.DB)).To(Succeed())
			for _, a := range arcs {
				handles[a.Base().Name] = a.Base().Handle
			}
			for _, d := range retrieveAll[arcfolder.Key, *arcfolder.Folder](
				ctx,
				n.DB,
			) {
				if d.Parent != nil {
					handles[d.Name] = d.Handle
				}
			}
		}
		start(ctx, func(l *service.Layer) {
			var root arcfolder.Folder
			Expect(l.Arc.NewFolderRetrieve().Entry(&root).Exec(ctx, n.DB)).
				To(Succeed())
			lib := arcfolder.Folder{Name: "Tank_Lib", Handle: "other"}
			text := arc.Source{Variant: arc.TextSource{}}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := l.Arc.NewWriter(tx)
				if err := w.CreateFolder(ctx, &lib, root.Key); err != nil {
					return err
				}
				if err := w.Create(ctx, &arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
					Name: "Tank", Handle: "a", Folder: &lib.Key, Source: text,
				}}}); err != nil {
					return err
				}
				return w.Create(ctx, &arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "Fill the tank", Handle: "b", Source: text,
				}}})
			})).To(Succeed())
		})
		// An older release stored no handle.
		for _, a := range retrieveAll[arc.Key, *arc.Arc](ctx, n.DB) {
			b := a.Base()
			b.Handle = ""
			a.SetBase(b)
			storeOld(ctx, n.DB, a)
		}
		for _, d := range retrieveAll[arcfolder.Key, *arcfolder.Folder](ctx, n.DB) {
			d.Handle = ""
			storeOld(ctx, n.DB, d)
		}
		forgetApplied(ctx, n.DB, "Composition", handlesStep)
		start(ctx, names)
		Expect(handles).To(Equal(map[string]string{
			"Tank_Lib":      "Tank_Lib",
			"Tank":          "Tank",
			"Fill the tank": "Fill_the_tank",
		}))
	})

	It(
		"Should make the handle of an Arc from the name that it gets with a number",
		func(
			ctx SpecContext,
		) {
			const first, second = "Pump", "Pump (1)"
			start(ctx, func(l *service.Layer) {
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					w := l.Arc.NewWriter(tx)
					for _, name := range []string{first, "Valve"} {
						if err := w.Create(ctx, &arc.Arc{
							Variant: arc.AutomationArc{Base: arc.Base{
								Name:   name,
								Source: arc.Source{Variant: arc.TextSource{}},
							}},
						}); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
			})
			// An older release could store one name twice in a folder, and no handle.
			for _, a := range retrieveAll[arc.Key, *arc.Arc](ctx, n.DB) {
				b := a.Base()
				b.Name, b.Handle = first, ""
				a.SetBase(b)
				storeOld(ctx, n.DB, a)
			}
			forgetApplied(ctx, n.DB, "Composition", namesStep)
			forgetApplied(ctx, n.DB, "Composition", handlesStep)
			start(ctx, func(l *service.Layer) {
				var arcs []arc.Arc
				Expect(l.Arc.NewRetrieve().Entries(&arcs).Exec(ctx, n.DB)).To(Succeed())
				handles := make(map[string]string)
				for _, a := range arcs {
					handles[a.Base().Name] = a.Base().Handle
				}
				Expect(handles).To(Equal(map[string]string{
					first: "Pump", second: "Pump_1",
				}))
			})
		},
	)

	It("Should tell the hardware of two stands apart by rack", func(ctx SpecContext) {
		const standA, standB = rack.Key(1<<16 | 101), rack.Key(1<<16 | 102)
		// Keys go against the order of the racks and of the bus, so that only the
		// order of the upgrade can give the expected handles.
		key := func(i int) uuid.UUID {
			return uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", 100-i))
		}
		card := func(i int, r rack.Key, c *chassis.Key, alias string) *device.Device {
			return &device.Device{
				Key:   key(i),
				Rack:  r,
				Name:  "NI 9205",
				Model: "9205",
				Alias: alias,
				Serial: new(
					alias + r.String(),
				),
				ResourceName: key(i).String(),
				Chassis:      c,
			}
		}
		slaveOf := func(i int, m master.Key, r rack.Key) *slave.Slave {
			return &slave.Slave{
				Key: key(i), Rack: r, Name: "EL3102", Serial: uint64(i), Master: m,
			}
		}
		modbusAt := func(i int, r rack.Key, host string) *server.Server {
			return &server.Server{
				Key: key(i), Rack: r, Name: "Modbus server",
				Connection: server.Connection{Variant: server.TCPConnection{
					Address: net.Address{Host: host},
				}},
			}
		}
		storeOld(ctx, n.DB,
			&rack.Rack{Key: standA, Name: "stand-a-pc"},
			&rack.Rack{Key: standB, Name: "stand-b-pc"},
		)
		chassisOn := func(i int, r rack.Key) *chassis.Chassis {
			return &chassis.Chassis{
				Key: key(i), Rack: r, Name: "NI cDAQ-9178", Model: "cDAQ-9178",
				Alias: "cDAQ1", Serial: key(i).String(), ResourceName: key(i).String(),
			}
		}
		storeOld(ctx, n.DB, chassisOn(1, standA), chassisOn(2, standB))
		named := card(9, standA, nil, "Dev1")
		named.Name = "Thrust stand DAQ"
		storeOld(ctx, n.DB,
			card(3, standA, new(key(1)), "cDAQ1Mod1"),
			card(4, standA, new(key(1)), "cDAQ1Mod2"),
			card(5, standB, new(key(2)), "cDAQ1Mod1"),
			card(6, standB, new(key(2)), "cDAQ1Mod5"),
			named,
			card(10, standB, nil, "Dev1"),
		)
		storeOld(ctx, n.DB,
			&master.Master{
				Key: key(11), Rack: standA, Name: "Ethernet 2", Interface: "eth1",
				Slaves: []slave.Key{key(13), key(14)},
			},
			&master.Master{
				Key: key(12), Rack: standB, Name: "Ethernet 2", Interface: "eth1",
				Slaves: []slave.Key{key(15)},
			},
		)
		storeOld(ctx, n.DB,
			slaveOf(13, key(11), standA),
			slaveOf(14, key(11), standA),
			slaveOf(15, key(12), standB),
		)
		storeOld(ctx, n.DB,
			&labjack.Device{Key: key(16), Rack: standA, Name: "T7-1234", Serial: 1},
			&labjack.Device{Key: key(17), Rack: standB, Name: "T7-1234", Serial: 2},
		)
		storeOld(ctx, n.DB,
			modbusAt(18, standA, "10.0.0.5"), modbusAt(19, standB, "10.0.0.6"),
		)
		start(ctx, func(*service.Layer) {})
		handles := make(map[int]handle.Handle)
		collect := func(k uuid.UUID, h handle.Handle) {
			for i := range 20 {
				if key(i) == k {
					handles[i] = h
				}
			}
		}
		for _, c := range retrieveAll[chassis.Key, *chassis.Chassis](ctx, n.DB) {
			collect(c.Key, c.Handle)
		}
		for _, d := range retrieveAll[device.Key, *device.Device](ctx, n.DB) {
			collect(d.Key, d.Handle)
		}
		for _, m := range retrieveAll[master.Key, *master.Master](ctx, n.DB) {
			collect(m.Key, m.Handle)
		}
		for _, s := range retrieveAll[slave.Key, *slave.Slave](ctx, n.DB) {
			collect(s.Key, s.Handle)
		}
		for _, d := range retrieveAll[labjack.Key, *labjack.Device](ctx, n.DB) {
			collect(d.Key, d.Handle)
		}
		for _, s := range retrieveAll[server.Key, *server.Server](ctx, n.DB) {
			collect(s.Key, s.Handle)
		}
		Expect(handles).To(Equal(map[int]handle.Handle{
			1:  "cdaq1",
			2:  "cdaq1_stand_b_pc",
			3:  "cdaq1mod1",
			4:  "cdaq1mod2",
			5:  "cdaq1mod1_stand_b_pc",
			6:  "cdaq1mod5_stand_b_pc",
			9:  "thrust_stand_daq",
			10: "dev1",
			11: "ethernet_2",
			12: "ethernet_2_stand_b_pc",
			13: "ethernet_2_el3102",
			14: "ethernet_2_el3102_2",
			15: "ethernet_2_stand_b_pc_el3102",
			16: "t7_1234",
			17: "t7_1234_stand_b_pc",
			18: "modbus_server",
			19: "modbus_server_2",
		}))
	})
})

// storeOld stores entries as an older release did, with no check.
func storeOld[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	db *gorp.DB,
	entries ...E,
) {
	GinkgoHelper()
	Expect(gorp.WrapWriter[K, E](db).Set(ctx, entries...)).To(Succeed())
}

// retrieveAll returns each stored entry.
func retrieveAll[K gorp.Key, E gorp.Entry[K]](ctx context.Context, db *gorp.DB) []E {
	GinkgoHelper()
	iter, closer := MustSucceed2(gorp.WrapReader[K, E](db).OpenNexter(ctx))
	defer func() { Expect(closer.Close()).To(Succeed()) }()
	return slices.Collect(iter)
}
