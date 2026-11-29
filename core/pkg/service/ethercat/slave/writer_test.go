// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var (
		masters    *master.Service
		channelSvc *channel.Service
		chs        channel.Keys
		rackSvc    *rack.Service
		svc        *slave.Service
		stat       *status.Service
		tx         gorp.Tx
		w          slave.Writer
		m          master.Master
	)
	BeforeEach(func(ctx SpecContext) {
		MustOpen(group.OpenService(ctx, group.ServiceConfig{DB: db}))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    node.Identity.HostKey,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		masters = MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  stat,
		}))
		svc = MustOpen(slave.OpenService(ctx, slave.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
		channels := make([]channel.Channel, 3)
		for i := range channels {
			channels[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		Expect(channelSvc.NewWriter(tx).CreateMany(ctx, &channels)).To(Succeed())
		chs = channel.KeysFromChannels(channels)
		w = svc.NewWriter(tx)
		m = master.Master{
			Rack:      rackSvc.EmbeddedKey,
			Name:      "EtherCAT eth0",
			Interface: "eth0",
		}
		Expect(masters.NewWriter(tx).Create(ctx, &m)).To(Succeed())
	})

	newSlave := func() slave.Slave {
		return slave.Slave{
			Rack:        m.Rack,
			Name:        "EL3102",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
			Master:      m.Key,
			PDOs: slave.PDOs{
				Inputs: []slave.InputEntry{{
					Name:      "Value",
					Index:     0x6000,
					SubIndex:  0x11,
					BitLength: 16,
					DataType:  "int16",
					PDOIndex:  0x1A00,
				}},
				Outputs: []slave.OutputEntry{{
					Name:      "Output",
					Index:     0x7000,
					SubIndex:  1,
					BitLength: 1,
					DataType:  "uint8",
					PDOIndex:  0x1600,
				}},
			},
		}
	}
	create := func(ctx context.Context) slave.Slave {
		GinkgoHelper()
		s := newSlave()
		Expect(w.Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key slave.Key) slave.Slave {
		GinkgoHelper()
		var s slave.Slave
		Expect(svc.NewRetrieve().
			Where(slave.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	statusOf := func(ctx context.Context, s slave.Slave) slave.Status {
		GinkgoHelper()
		var st slave.Status
		Expect(stat.NewRetrieve[slave.StatusDetails]().
			Where(status.MatchOwners[slave.StatusDetails](s.ResourceID())).
			Entry(&st).
			Exec(ctx, tx)).To(Succeed())
		return st
	}
	configure := func(c slave.Configuration) slave.Update {
		return slave.Update{Variant: slave.ConfigurationUpdate{Configuration: c}}
	}

	Describe("Create", func() {
		It("Should mint a key and write an unknown status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key).Serial).To(Equal(uint32(1001)))
			st := statusOf(ctx, s)
			Expect(st.Message).To(Equal("Status unknown"))
			Expect(
				st.Details,
			).To(Equal(slave.StatusDetails{Rack: s.Rack, Slave: s.Key}))
		})

		It("Should give an existing status the name of a replaced slave", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			running := statusOf(ctx, s)
			running.Variant = status.VariantSuccess
			running.Message = "Running"
			Expect(stat.NewWriter(tx).Set(ctx, &running)).To(Succeed())
			s.Name = "Replaced"
			Expect(w.Create(ctx, &s)).To(Succeed())
			st := statusOf(ctx, s)
			Expect(st.Message).To(Equal("Running"))
			Expect(st.Name).To(Equal("Replaced"))
			Expect(st.Details.Rack).To(Equal(s.Rack))
		})

		It("Should refuse a slave whose master does not exist", func(ctx SpecContext) {
			s := newSlave()
			s.Master = uuid.New()
			Expect(w.Create(ctx, &s)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a slave whose rack does not exist", func(ctx SpecContext) {
			s := newSlave()
			s.Rack = rack.NewKey(9, 9)
			Expect(w.Create(ctx, &s)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a slave without a name", func(ctx SpecContext) {
			s := newSlave()
			s.Name = ""
			Expect(w.Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name")),
			))
		})

		It("Should refuse a binding that is not an entry of its PDOs", func(
			ctx SpecContext,
		) {
			s := newSlave()
			s.ReadBindings = []slave.ReadBinding{
				{
					Index:    0x6001,
					SubIndex: 1,
					Samples:  slave.SamplesRaw,
					Channel:  chs[1],
				},
			}
			Expect(w.Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("read_bindings.0: entry 0x6001:01")),
			))
		})
	})

	Describe("Apply", func() {
		It("Should write the identity and keep the configuration", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name:       "Inlet",
				Identifier: "inlet",
			}))).To(Succeed())
			pdos := slave.PDOs{Inputs: []slave.InputEntry{{
				Name:      "Value",
				Index:     0x6000,
				SubIndex:  0x11,
				BitLength: 16,
				DataType:  "int16",
				PDOIndex:  0x1A00,
			}}}
			Expect(w.ApplyUpdate(ctx, s.Key, slave.Update{Variant: slave.IdentityUpdate{
				Identity: slave.Identity{
					Rack:        s.Rack,
					Serial:      2002,
					VendorID:    s.VendorID,
					ProductCode: s.ProductCode,
					Revision:    3,
					Master:      s.Master,
					PDOs:        pdos,
					OpModes: []slave.OpMode{
						{Name: new("DC"), AssignActivate: 0x300},
					},
					SwitchedAt: new(telem.TimeStamp(5)),
				},
			}})).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Serial).To(Equal(uint32(2002)))
			Expect(got.Revision).To(Equal(uint32(3)))
			Expect(got.PDOs.Inputs).To(Equal(pdos.Inputs))
			Expect(got.PDOs.Outputs).To(BeEmpty())
			Expect(got.OpModes).To(HaveLen(1))
			Expect(got.SwitchedAt).To(HaveValue(Equal(telem.TimeStamp(5))))
			Expect(got.Name).To(Equal("Inlet"))
			Expect(got.Identifier).To(Equal("inlet"))
		})

		It("Should write the configuration and keep the identity", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			bindings := []slave.ReadBinding{
				{
					Index:    0x6000,
					SubIndex: 0x11,
					Samples:  slave.SamplesRaw,
					Channel:  chs[1],
				},
			}
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name:         "Inlet",
				Identifier:   "inlet",
				Disabled:     true,
				OpMode:       &slave.OpModeChoice{Index: 1, AssignActivate: 0x300},
				ReadIndex:    &chs[0],
				ReadBindings: bindings,
			}))).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Disabled).To(BeTrue())
			Expect(
				got.OpMode,
			).To(Equal(&slave.OpModeChoice{Index: 1, AssignActivate: 0x300}))
			Expect(got.ReadBindings).To(Equal(bindings))
			Expect(got.Serial).To(Equal(s.Serial))
			Expect(got.Master).To(Equal(s.Master))
			Expect(statusOf(ctx, s).Name).To(Equal("Inlet"))
		})

		It("Should write startup parameters and clear omitted optionals", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			params := []slave.StartupParameter{
				{Variant: slave.Int8StartupParameter{
					StartupParameterBase: slave.StartupParameterBase{
						Index:    0x8000,
						SubIndex: 0x01,
						Name:     "Filter",
					},
					Value: -5,
				}},
				{Variant: slave.Uint16StartupParameter{
					StartupParameterBase: slave.StartupParameterBase{
						Index:    0x8010,
						SubIndex: 0x02,
						Name:     "Range",
					},
					Value: 600,
				}},
			}
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name:              "Inlet",
				Identifier:        "inlet",
				OpMode:            &slave.OpModeChoice{Index: 1, AssignActivate: 0x300},
				StartupParameters: params,
				ReadIndex:         &chs[0],
				WriteStateIndex:   &chs[1],
			}))).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.StartupParameters).To(Equal(params))
			Expect(got.OpMode).ToNot(BeNil())
			Expect(got.ReadIndex).To(HaveValue(Equal(chs[0])))
			Expect(got.WriteStateIndex).To(HaveValue(Equal(chs[1])))
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name:       "Inlet",
				Identifier: "inlet",
			}))).To(Succeed())
			got = retrieve(ctx, s.Key)
			Expect(got.StartupParameters).To(BeEmpty())
			Expect(got.OpMode).To(BeNil())
			Expect(got.ReadIndex).To(BeNil())
			Expect(got.WriteStateIndex).To(BeNil())
		})

		It("Should accept two read bindings of one entry with different kinds", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name: "Inlet",
				ReadBindings: []slave.ReadBinding{
					{
						Index:    0x6000,
						SubIndex: 0x11,
						Samples:  slave.SamplesRaw,
						Channel:  chs[1],
					},
					{
						Index:    0x6000,
						SubIndex: 0x11,
						Samples:  slave.SamplesScaled,
						Channel:  chs[2],
					},
				},
			}))).To(Succeed())
		})

		DescribeTable("Should refuse bindings that do not match the PDOs",
			func(
				ctx SpecContext,
				config func(chs channel.Keys) slave.Configuration,
				message string,
			) {
				s := create(ctx)
				c := config(chs)
				c.Name = "Inlet"
				Expect(w.ApplyUpdate(ctx, s.Key, configure(c))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(retrieve(ctx, s.Key).ReadBindings).To(BeEmpty())
			},
			Entry(
				"a read of an entry that is not an input",
				func(chs channel.Keys) slave.Configuration {
					return slave.Configuration{
						ReadBindings: []slave.ReadBinding{
							{
								Index:    0x7000,
								SubIndex: 1,
								Samples:  slave.SamplesRaw,
								Channel:  chs[1],
							},
						},
					}
				},
				"read_bindings.0: entry 0x7000:01 is not an input",
			),
			Entry(
				"a write of an entry that is not an output",
				func(chs channel.Keys) slave.Configuration {
					return slave.Configuration{
						WriteBindings: []slave.WriteBinding{
							{Index: 0x6000, SubIndex: 0x11, Command: chs[1]},
						},
					}
				},
				"write_bindings.0: entry 0x6000:11 is not an output",
			),
			Entry(
				"two reads of one entry and kind",
				func(chs channel.Keys) slave.Configuration {
					return slave.Configuration{
						ReadBindings: []slave.ReadBinding{
							{
								Index:    0x6000,
								SubIndex: 0x11,
								Samples:  slave.SamplesRaw,
								Channel:  chs[1],
							},
							{
								Index:    0x6000,
								SubIndex: 0x11,
								Samples:  slave.SamplesRaw,
								Channel:  chs[2],
							},
						},
					}
				},
				"read_bindings.1: entry 0x6000:11 is bound twice",
			),
			Entry(
				"two writes of one entry",
				func(chs channel.Keys) slave.Configuration {
					return slave.Configuration{
						WriteBindings: []slave.WriteBinding{
							{Index: 0x7000, SubIndex: 1, Command: chs[1]},
							{Index: 0x7000, SubIndex: 1, Command: chs[2]},
						},
					}
				},
				"write_bindings.1: entry 0x7000:01 is bound twice",
			),
			Entry(
				"a write without a command channel",
				func(chs channel.Keys) slave.Configuration {
					return slave.Configuration{
						WriteBindings: []slave.WriteBinding{
							{Index: 0x7000, SubIndex: 1},
						},
					}
				},
				"command",
			),
		)

		It("Should refuse PDOs that drop a bound entry", func(ctx SpecContext) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name: "Inlet",
				ReadBindings: []slave.ReadBinding{
					{
						Index:    0x6000,
						SubIndex: 0x11,
						Samples:  slave.SamplesRaw,
						Channel:  chs[1],
					},
				},
			}))).To(Succeed())
			Expect(w.ApplyUpdate(ctx, s.Key, slave.Update{Variant: slave.IdentityUpdate{
				Identity: slave.Identity{
					Rack:        s.Rack,
					VendorID:    s.VendorID,
					ProductCode: s.ProductCode,
					Revision:    s.Revision,
					Master:      s.Master,
				},
			}})).To(MatchError(validate.ErrValidation))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(w.ApplyUpdate(ctx, s.Key, slave.Update{Variant: slave.IdentityUpdate{
				Identity: slave.Identity{
					Rack:        other.Key,
					VendorID:    s.VendorID,
					ProductCode: s.ProductCode,
					Master:      s.Master,
				},
			}})).To(Succeed())
			Expect(statusOf(ctx, s).Details.Rack).To(Equal(other.Key))
		})

		It("Should write an unknown status when the status is missing", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(stat.NewWriter(tx).DeleteOwned(ctx, s.ResourceID())).To(Succeed())
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name: "Inlet",
			}))).To(Succeed())
			st := statusOf(ctx, s)
			Expect(st.Message).To(Equal("Status unknown"))
			Expect(st.Name).To(Equal("Inlet"))
		})

		DescribeTable("Should reject an op mode cycle the ESC cannot hold",
			func(ctx SpecContext, cycle telem.TimeSpan) {
				s := create(ctx)
				Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
					Name: "Inlet",
					OpMode: &slave.OpModeChoice{
						AssignActivate: 0x300,
						Sync0Cycle:     new(cycle),
					},
				}))).To(MatchError(validate.ErrValidation))
			},
			Entry("a zero cycle", telem.TimeSpan(0)),
			Entry("a cycle over 32 bits", telem.TimeSpan(1<<32)),
		)

		It("Should reject a configuration without a name", func(ctx SpecContext) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{}))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, s.Key).Name).To(Equal(s.Name))
		})

		It("Should reject an identity without a master", func(ctx SpecContext) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, slave.Update{Variant: slave.IdentityUpdate{
				Identity: slave.Identity{Rack: s.Rack, VendorID: 2},
			}})).To(MatchError(validate.ErrValidation))
		})

		It("Should reject an update with no field group", func(ctx SpecContext) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, slave.Update{})).
				To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing slave", func(ctx SpecContext) {
			Expect(w.ApplyUpdate(ctx, uuid.New(), configure(slave.Configuration{
				Name: "Inlet",
			}))).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should remove the slave and keep its key in the bus order", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(masters.NewWriter(tx).ApplyUpdate(ctx, m.Key, master.Update{
				Variant: master.IdentityUpdate{Identity: master.Identity{
					Rack:      m.Rack,
					Interface: m.Interface,
					Slaves:    []uuid.UUID{s.Key},
				}},
			})).To(Succeed())
			Expect(w.Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().Where(slave.MatchKeys(s.Key)).Exists(ctx, tx)).
				To(BeFalse())
			var statuses []slave.Status
			Expect(stat.NewRetrieve[slave.StatusDetails]().
				Where(status.MatchOwners[slave.StatusDetails](s.ResourceID())).
				Entries(&statuses).
				Exec(ctx, tx)).To(Succeed())
			Expect(statuses).To(BeEmpty())
			var got master.Master
			Expect(masters.NewRetrieve().
				Where(master.MatchKeys(m.Key)).
				Entry(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got.Slaves).To(Equal([]uuid.UUID{s.Key}))
		})

		It("Should succeed for a missing slave", func(ctx SpecContext) {
			Expect(w.Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Channels", func() {
		It("Should keep a channel that a slave binds from being deleted", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(w.ApplyUpdate(ctx, s.Key, configure(slave.Configuration{
				Name: "Inlet",
				WriteBindings: []slave.WriteBinding{
					{Index: 0x7000, SubIndex: 1, Command: chs[1]},
				},
			}))).To(Succeed())
			Expect(channelSvc.NewWriter(tx).Delete(ctx, chs[1], false)).
				To(MatchError(validate.ErrValidation))
		})
	})
})
