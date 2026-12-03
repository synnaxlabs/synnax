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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Dispatch", func() {
	var (
		stat *status.Service
		svc  *master.Service
		m    master.Master
	)
	set := func(path []string, value any) master.Action {
		return master.NewSetAction(master.SetPayload{Path: path, Value: value})
	}
	dispatch := func(ctx context.Context, key master.Key, acts ...master.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, key, acts...)
		})
	}
	retrieve := func(ctx context.Context) master.Master {
		GinkgoHelper()
		var got master.Master
		Expect(svc.NewRetrieve().
			Where(master.MatchKeys(m.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got
	}
	// Dispatch commits on its own, so the master commits too and is deleted after each
	// spec.
	BeforeEach(func(ctx SpecContext) {
		MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		svc = MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		m = master.Master{
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
			Slaves:    []uuid.UUID{uuid.New(), uuid.New()},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &m)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
	})

	It("Should rename the status when a dispatch renames the master", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, m.Key, set([]string{"name"}, "Bench"))).To(Succeed())
		var s master.Status
		Expect(stat.NewRetrieve[master.StatusDetails]().
			Where(status.MatchOwners[master.StatusDetails](m.ResourceID())).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		Expect(s.Name).To(Equal("Bench"))
	})

	It("Should keep edits to different fields from separate dispatches", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, m.Key, set([]string{"name"}, "Bench"))).To(Succeed())
		Expect(dispatch(ctx, m.Key, set([]string{"network_name"}, "Ethernet 2"))).
			To(Succeed())
		got := retrieve(ctx)
		Expect(got.Name).To(Equal("Bench"))
		Expect(got.NetworkName).To(Equal("Ethernet 2"))
		Expect(got.Interface).To(Equal(m.Interface))
	})

	It("Should write the bus order of the slaves", func(ctx SpecContext) {
		added := uuid.New()
		Expect(dispatch(ctx, m.Key, set([]string{"slaves"}, []uuid.UUID{
			m.Slaves[1],
			added,
			m.Slaves[0],
		}))).To(Succeed())
		Expect(retrieve(ctx).Slaves).To(Equal([]uuid.UUID{
			m.Slaves[1],
			added,
			m.Slaves[0],
		}))
	})

	It("Should refuse a bus order that repeats a slave", func(ctx SpecContext) {
		Expect(dispatch(ctx, m.Key, set([]string{"slaves"}, []uuid.UUID{
			m.Slaves[0],
			m.Slaves[0],
		}))).To(MatchError(ContainSubstring("must not repeat a key")))
		Expect(retrieve(ctx).Slaves).To(Equal(m.Slaves))
	})

	It("Should insert a slave into the bus order", func(ctx SpecContext) {
		added := uuid.New()
		after := m.Slaves[0].String()
		Expect(dispatch(ctx, m.Key, master.NewInsertAction(master.InsertPayload{
			Path:  []string{"slaves"},
			Value: added.String(),
			After: &after,
		}))).To(Succeed())
		Expect(retrieve(ctx).Slaves).To(Equal([]uuid.UUID{
			m.Slaves[0],
			added,
			m.Slaves[1],
		}))
	})

	It("Should move a slave in the bus order", func(ctx SpecContext) {
		after := m.Slaves[1].String()
		Expect(dispatch(ctx, m.Key, master.NewMoveAction(master.MovePayload{
			Path:  []string{"slaves"},
			Key:   m.Slaves[0].String(),
			After: &after,
		}))).To(Succeed())
		Expect(retrieve(ctx).Slaves).To(Equal([]uuid.UUID{m.Slaves[1], m.Slaves[0]}))
	})

	It("Should remove a slave from the bus order", func(ctx SpecContext) {
		Expect(dispatch(ctx, m.Key, master.NewRemoveAction(master.RemovePayload{
			Path: []string{"slaves"},
			Key:  m.Slaves[0].String(),
		}))).To(Succeed())
		Expect(retrieve(ctx).Slaves).To(Equal([]uuid.UUID{m.Slaves[1]}))
	})

	It("Should ignore an insert of a slave on the bus", func(ctx SpecContext) {
		Expect(dispatch(ctx, m.Key, master.NewInsertAction(master.InsertPayload{
			Path:  []string{"slaves"},
			Value: m.Slaves[1].String(),
		}))).To(Succeed())
		Expect(retrieve(ctx).Slaves).To(Equal(m.Slaves))
	})

	It("Should refuse a remove of a required field", func(ctx SpecContext) {
		Expect(dispatch(ctx, m.Key, master.NewRemoveAction(master.RemovePayload{
			Key: "name",
		}))).To(MatchError(validate.ErrValidation))
		Expect(retrieve(ctx).Name).To(Equal(m.Name))
	})

	It("Should apply none of the actions when one fails", func(ctx SpecContext) {
		Expect(dispatch(
			ctx,
			m.Key,
			set([]string{"network_name"}, "Ethernet 2"),
			set([]string{"name"}, ""),
		)).To(MatchError(ContainSubstring("name: required")))
		Expect(retrieve(ctx).NetworkName).To(BeEmpty())
	})

	DescribeTable("Should refuse an action that the master cannot hold", func(
		ctx SpecContext,
		action func() master.Action,
	) {
		Expect(dispatch(ctx, m.Key, action())).To(MatchError(validate.ErrValidation))
	},
		Entry("an interface that is not a network interface", func() master.Action {
			return set([]string{"interface"}, "not an interface")
		}),
		Entry("a path that is not editable", func() master.Action {
			return set([]string{"key"}, uuid.New().String())
		}),
		Entry("a create action", func() master.Action {
			return master.NewCreateAction(master.CreatePayload{Master: m})
		}),
	)

	It("Should refuse a master that does not exist", func(ctx SpecContext) {
		Expect(dispatch(ctx, uuid.New(), set([]string{"name"}, "Renamed"))).
			To(MatchError(query.ErrNotFound))
	})
})
