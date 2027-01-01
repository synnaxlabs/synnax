// Copyright 2027 Synnax Labs, Inc.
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
		masters *master.Service
		rackSvc *rack.Service
		svc     *slave.Service
		stat    *status.Service
		tx      gorp.Tx
		w       slave.Writer
		m       master.Master
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		stat = env.Status
		rackSvc = env.Rack
		masters = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		svc = MustOpen(slave.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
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
			Handle: func(r *slave.Slave) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, e *slave.Slave, rename bool) error {
				return w.WithRenameIfTaken(rename).Create(ctx, e)
			},
			CreateLater: w.WithHandlesLater().Create,
			Set: func(
				ctx context.Context,
				key slave.Key,
				field string,
				value any,
			) error {
				return w.Apply(ctx, key, slave.NewSetAction(
					slave.SetPayload{Path: []string{field}, Value: value},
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
			Text:        func(name string) string { return m.Handle + " " + name },
		}
	})

	It("Should keep a handle whose master took another handle", func(ctx SpecContext) {
		s := create(ctx)
		Expect(s.Handle).To(Equal("ethercat_eth0_el3102"))
		Expect(masters.NewWriter(tx).Apply(ctx, m.Key, master.NewSetAction(
			master.SetPayload{Path: []string{"name"}, Value: "Stand bus"},
		))).To(Succeed())
		Expect(w.Apply(ctx, s.Key, set("name", "Load cells"))).To(Succeed())
		Expect(retrieve(ctx, s.Key).Handle).To(Equal("ethercat_eth0_el3102"))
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
	})

	Describe("Apply", func() {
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
})
