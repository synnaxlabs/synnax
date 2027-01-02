// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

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
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var (
		env    *racktestutil.Services
		svc    *master.Service
		slaves *slave.Service
		tx     gorp.Tx
		w      master.Writer
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		svc = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		slaves = MustOpen(slave.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx = DeferClose(env.DB.OpenTx())
		w = svc.NewWriter(tx)
	})

	newMaster := func() master.Master {
		return master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "EtherCAT " + uuid.New().String(),
			Interface: "eth0",
		}
	}
	create := func(ctx context.Context) master.Master {
		GinkgoHelper()
		m := newMaster()
		Expect(w.Create(ctx, &m)).To(Succeed())
		return m
	}
	retrieve := func(ctx context.Context, key master.Key) master.Master {
		GinkgoHelper()
		var m master.Master
		Expect(svc.NewRetrieve().
			Where(master.MatchKeys(key)).
			Entry(&m).
			Exec(ctx, tx)).To(Succeed())
		return m
	}
	statusOf := func(ctx context.Context, m master.Master) master.Status {
		GinkgoHelper()
		var s master.Status
		Expect(env.Status.NewRetrieve[master.StatusDetails]().
			Where(status.MatchOwners[master.StatusDetails](m.ResourceID())).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[master.Key, *master.Master] {
		return svctestutil.Handles[master.Key, *master.Master]{
			Tx: tx,
			New: func(name string, h handle.Handle) *master.Master {
				r := newMaster()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *master.Master) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, e *master.Master, rename bool) error {
				return w.WithRenameIfTaken(rename).Create(ctx, e)
			},
			CreateLater: w.WithHandlesLater().Create,
			Set: func(
				ctx context.Context,
				key master.Key,
				field string,
				value any,
			) error {
				return w.Apply(ctx, key, master.NewSetAction(
					master.SetPayload{Path: []string{field}, Value: value},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*master.Master, error) {
				match, err := master.MatchWhere(master.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []master.Master
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
			Rack:        env.Rack.EmbeddedKey,
		}
	})

	Describe("Create", func() {
		It("Should mint a key and write a pending status", func(ctx SpecContext) {
			m := create(ctx)
			Expect(m.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, m.Key).Interface).To(Equal("eth0"))
			s := statusOf(ctx, m)
			Expect(s.Variant).To(Equal(status.VariantInfo))
			Expect(s.Message).To(Equal("Waiting for the Driver"))
			Expect(s.Details).
				To(Equal(master.StatusDetails{Rack: m.Rack, Master: m.Key}))
		})

		It("Should reject a master without an interface", func(ctx SpecContext) {
			m := newMaster()
			m.Interface = ""
			Expect(w.Create(ctx, &m)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a master whose key exists", func(ctx SpecContext) {
			m := create(ctx)
			again := newMaster()
			again.Key = m.Key
			again.Name = "Replaced"
			Expect(w.Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, m.Key).Name).To(Equal(m.Name))
		})

		It("Should reject a bus order that repeats a slave", func(ctx SpecContext) {
			m := newMaster()
			k := uuid.New()
			m.Slaves = []uuid.UUID{k, k}
			Expect(w.Create(ctx, &m)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("slaves: must not repeat a key")),
			))
		})

		It("Should refuse a master on a rack that does not exist", func(
			ctx SpecContext,
		) {
			m := newMaster()
			m.Rack = rack.NewKey(9, 9)
			Expect(w.Create(ctx, &m)).To(MatchError(validate.ErrValidation))
		})
	})

	set := func(ctx context.Context, key master.Key, path string, value any) error {
		return w.Apply(ctx, key, master.NewSetAction(master.SetPayload{
			Path:  []string{path},
			Value: value,
		}))
	}

	Describe("Status", func() {
		It("Should rename the status with the master", func(ctx SpecContext) {
			m := create(ctx)
			Expect(set(ctx, m.Key, "name", "Renamed")).To(Succeed())
			Expect(statusOf(ctx, m).Name).To(Equal("Renamed"))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			m := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(set(ctx, m.Key, "rack", other.Key)).To(Succeed())
			Expect(statusOf(ctx, m).Details.Rack).To(Equal(other.Key))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			m := create(ctx)
			Expect(
				env.Status.NewWriter(tx).DeleteOwned(ctx, m.ResourceID()),
			).To(Succeed())
			Expect(set(ctx, m.Key, "name", "Renamed")).To(Succeed())
			s := statusOf(ctx, m)
			Expect(s.Message).To(Equal("Waiting for the Driver"))
			Expect(s.Name).To(Equal("Renamed"))
		})
	})

	Describe("Delete", func() {
		It("Should remove the master with only its own slaves and status", func(
			ctx SpecContext,
		) {
			m := create(ctx)
			other := create(ctx)
			newSlave := func(owner master.Key) slave.Slave {
				GinkgoHelper()
				s := slave.Slave{
					Key:         uuid.New(),
					Rack:        m.Rack,
					Name:        "EL3102",
					VendorID:    2,
					ProductCode: 0x0C1E3052,
					Master:      owner,
				}
				Expect(
					gorp.NewCreate[slave.Key, *slave.Slave]().Entry(&s).Exec(ctx, tx),
				).
					To(Succeed())
				return s
			}
			s := newSlave(m.Key)
			kept := newSlave(other.Key)
			Expect(w.Delete(ctx, m.Key)).To(Succeed())
			Expect(
				slaves.NewRetrieve().Where(slave.MatchKeys(kept.Key)).Exists(ctx, tx),
			).
				To(BeTrue())
			Expect(svc.NewRetrieve().Where(master.MatchKeys(m.Key)).Exists(ctx, tx)).
				To(BeFalse())
			Expect(slaves.NewRetrieve().Where(slave.MatchKeys(s.Key)).Exists(ctx, tx)).
				To(BeFalse())
			var statuses []master.Status
			Expect(env.Status.NewRetrieve[master.StatusDetails]().
				Where(status.MatchOwners[master.StatusDetails](m.ResourceID())).
				Entries(&statuses).
				Exec(ctx, tx)).To(Succeed())
			Expect(statuses).To(BeEmpty())
		})

		It("Should succeed for a missing master", func(ctx SpecContext) {
			Expect(w.Delete(ctx, uuid.New())).To(Succeed())
		})
	})
})
