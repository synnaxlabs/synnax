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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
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
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
		stat = env.Status
		rackSvc = env.Rack
		masters = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		svc = MustOpen(slave.OpenService(ctx, hardware.Config{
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
	set := func(path string, value any) slave.Action {
		return slave.NewSetAction(slave.SetPayload{Path: []string{path}, Value: value})
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[slave.Key, *slave.Slave] {
		return svctestutil.Handles[slave.Key, *slave.Slave]{
			Tx: tx,
			New: func(name string, h handle.Handle) *slave.Slave {
				r := newSlave()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle:      func(r *slave.Slave) handle.Handle { return r.Handle },
			Create:      w.Create,
			CreateLater: w.WithHandlesLater().Create,
			SetHandle: func(
				ctx context.Context,
				key slave.Key,
				h handle.Handle,
			) error {
				return w.Apply(ctx, key, slave.NewSetAction(
					slave.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*slave.Slave, error) {
				match, err := slave.MatchWhere(slave.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []slave.Slave
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
			Text:        func(name string) string { return string(m.Handle) + " " + name },
		}
	})

	Describe("Create", func() {
		It("Should mint a key and write a pending status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key).Serial).To(Equal(uint64(1001)))
			st := statusOf(ctx, s)
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(
				st.Details,
			).To(Equal(slave.StatusDetails{Rack: s.Rack, Slave: s.Key}))
		})

		It("Should refuse a slave whose key exists", func(ctx SpecContext) {
			s := create(ctx)
			again := newSlave()
			again.Key = s.Key
			again.Name = "Replaced"
			Expect(w.Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, s.Key).Name).To(Equal(s.Name))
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

		It("Should refuse a serial above 2^53 - 1", func(ctx SpecContext) {
			s := newSlave()
			s.Serial = 1 << 53
			Expect(w.Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("serial")),
			))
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
		It("Should accept two read bindings of one entry with different kinds", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(w.Apply(ctx, s.Key, set("read_bindings", []slave.ReadBinding{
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
			}))).To(Succeed())
		})

		DescribeTable("Should refuse bindings that do not match the PDOs",
			func(
				ctx SpecContext,
				bind func(chs channel.Keys) slave.Action,
				message string,
			) {
				s := create(ctx)
				Expect(w.Apply(ctx, s.Key, bind(chs))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(retrieve(ctx, s.Key).ReadBindings).To(BeEmpty())
			},
			Entry(
				"a read of an entry that is not an input",
				func(chs channel.Keys) slave.Action {
					return set("read_bindings", []slave.ReadBinding{
						{
							Index:    0x7000,
							SubIndex: 1,
							Samples:  slave.SamplesRaw,
							Channel:  chs[1],
						},
					})
				},
				"read_bindings.0: entry 0x7000:01 is not an input",
			),
			Entry(
				"a write of an entry that is not an output",
				func(chs channel.Keys) slave.Action {
					return set("write_bindings", []slave.WriteBinding{
						{Index: 0x6000, SubIndex: 0x11, Command: chs[1]},
					})
				},
				"write_bindings.0: entry 0x6000:11 is not an output",
			),
			Entry(
				"two reads of one entry and kind",
				func(chs channel.Keys) slave.Action {
					return set("read_bindings", []slave.ReadBinding{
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
					})
				},
				"read_bindings.1: entry 0x6000:11 is bound twice",
			),
			Entry(
				"two writes of one entry",
				func(chs channel.Keys) slave.Action {
					return set("write_bindings", []slave.WriteBinding{
						{Index: 0x7000, SubIndex: 1, Command: chs[1]},
						{Index: 0x7000, SubIndex: 1, Command: chs[2]},
					})
				},
				"write_bindings.1: entry 0x7000:01 is bound twice",
			),
			Entry(
				"a write without a command channel",
				func(chs channel.Keys) slave.Action {
					return set("write_bindings", []slave.WriteBinding{
						{Index: 0x7000, SubIndex: 1},
					})
				},
				"command",
			),
		)

		Describe("Channels that two bindings hold", func() {
			withTwoOutputs := func() slave.Slave {
				s := newSlave()
				s.PDOs.Outputs = append(s.PDOs.Outputs, slave.OutputEntry{
					Name:      "Output 2",
					Index:     0x7000,
					SubIndex:  2,
					BitLength: 1,
					DataType:  "uint8",
					PDOIndex:  0x1600,
				})
				return s
			}

			DescribeTable(
				"Should refuse a read or state channel that another binding holds",
				func(ctx SpecContext, bind func(s *slave.Slave), message string) {
					s := withTwoOutputs()
					bind(&s)
					Expect(w.Create(ctx, &s)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
				},
				Entry(
					"two reads of one channel",
					func(s *slave.Slave) {
						s.ReadBindings = []slave.ReadBinding{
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
								Channel:  chs[1],
							},
						}
					},
					"read_bindings.1: entry 0x6000:11 holds the channel of "+
						"read_bindings.0 (entry 0x6000:11)",
				),
				Entry(
					"two states of one channel",
					func(s *slave.Slave) {
						s.WriteBindings = []slave.WriteBinding{
							{
								Index:    0x7000,
								SubIndex: 1,
								Command:  chs[0],
								State:    new(chs[2]),
							},
							{
								Index:    0x7000,
								SubIndex: 2,
								Command:  chs[1],
								State:    new(chs[2]),
							},
						}
					},
					"write_bindings.1: entry 0x7000:02 holds the channel of "+
						"write_bindings.0 (entry 0x7000:01)",
				),
				Entry(
					"one channel as a read and a state",
					func(s *slave.Slave) {
						s.ReadBindings = []slave.ReadBinding{{
							Index:    0x6000,
							SubIndex: 0x11,
							Samples:  slave.SamplesRaw,
							Channel:  chs[1],
						}}
						s.WriteBindings = []slave.WriteBinding{
							{
								Index:    0x7000,
								SubIndex: 1,
								Command:  chs[0],
								State:    new(chs[1]),
							},
						}
					},
					"write_bindings.0: entry 0x7000:01 holds the channel of "+
						"read_bindings.0 (entry 0x6000:11)",
				),
			)

			It("Should accept one command channel for two outputs", func(
				ctx SpecContext,
			) {
				s := withTwoOutputs()
				s.WriteBindings = []slave.WriteBinding{
					{Index: 0x7000, SubIndex: 1, Command: chs[0], State: new(chs[1])},
					{Index: 0x7000, SubIndex: 2, Command: chs[0], State: new(chs[2])},
				}
				Expect(w.Create(ctx, &s)).To(Succeed())
				Expect(retrieve(ctx, s.Key).WriteBindings).To(HaveLen(2))
			})
		})

		It("Should refuse PDOs that drop a bound entry", func(ctx SpecContext) {
			s := create(ctx)
			Expect(w.Apply(ctx, s.Key, set("read_bindings", []slave.ReadBinding{
				{
					Index:    0x6000,
					SubIndex: 0x11,
					Samples:  slave.SamplesRaw,
					Channel:  chs[1],
				},
			}))).To(Succeed())
			Expect(w.Apply(ctx, s.Key, set("pdos", slave.PDOs{}))).
				To(MatchError(validate.ErrValidation))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(w.Apply(ctx, s.Key, set("rack", other.Key))).To(Succeed())
			Expect(statusOf(ctx, s).Details.Rack).To(Equal(other.Key))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(stat.NewWriter(tx).DeleteOwned(ctx, s.ResourceID())).To(Succeed())
			Expect(w.Apply(ctx, s.Key, set("name", "Inlet"))).To(Succeed())
			st := statusOf(ctx, s)
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal("Inlet"))
		})

		DescribeTable("Should reject an op mode cycle the ESC cannot hold",
			func(ctx SpecContext, cycle telem.TimeSpan) {
				s := create(ctx)
				Expect(w.Apply(ctx, s.Key, set("op_mode", map[string]any{
					"index":           0,
					"assign_activate": 0x300,
					"sync0_cycle":     int64(cycle),
				}))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("op_mode.sync0_cycle")),
				))
			},
			Entry("a zero cycle", telem.TimeSpan(0)),
			Entry("a cycle over 32 bits", telem.TimeSpan(1<<32)),
		)
	})

	Describe("Delete", func() {
		It("Should remove the slave and keep its key in the bus order", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(masters.NewWriter(tx).Apply(
				ctx,
				m.Key,
				master.NewSetAction(master.SetPayload{
					Path:  []string{"slaves"},
					Value: []uuid.UUID{s.Key},
				}),
			)).To(Succeed())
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
		It("Should drop the binding of a deleted command channel", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(w.Apply(ctx, s.Key, set("write_bindings", []slave.WriteBinding{
				{Index: 0x7000, SubIndex: 1, Command: chs[1]},
			}))).To(Succeed())
			Expect(channelSvc.NewWriter(tx).Delete(ctx, chs[1], false)).To(Succeed())
			Expect(retrieve(ctx, s.Key).WriteBindings).To(BeEmpty())
		})
	})
})
