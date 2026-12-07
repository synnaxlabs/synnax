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
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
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
		svc  *slave.Service
		s    slave.Slave
	)
	set := func(path []string, value any) slave.Action {
		return slave.NewSetAction(slave.SetPayload{Path: path, Value: value})
	}
	dispatch := func(ctx context.Context, key slave.Key, acts ...slave.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, key, acts...)
		})
	}
	retrieve := func(ctx context.Context) slave.Slave {
		GinkgoHelper()
		var got slave.Slave
		Expect(svc.NewRetrieve().
			Where(slave.MatchKeys(s.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got
	}
	// Dispatch commits on its own, so the master and slave commit too. Deleting the
	// master after each spec deletes the slave.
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
		masters := MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		svc = MustOpen(slave.OpenService(ctx, slave.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		m := master.Master{
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
		}
		s = slave.Slave{
			Rack:        rackSvc.EmbeddedKey,
			Name:        "EL3102",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := masters.NewWriter(tx).Create(ctx, &m); err != nil {
				return err
			}
			s.Master = m.Key
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return masters.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
	})

	It("Should rename the status when a dispatch renames the slave", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, s.Key, set([]string{"name"}, "Inlet"))).To(Succeed())
		var st slave.Status
		Expect(stat.NewRetrieve[slave.StatusDetails]().
			Where(status.MatchOwners[slave.StatusDetails](s.ResourceID())).
			Entry(&st).
			Exec(ctx, db)).To(Succeed())
		Expect(st.Name).To(Equal("Inlet"))
	})

	It("Should keep edits to different fields from separate dispatches", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, s.Key, set([]string{"name"}, "Inlet"))).To(Succeed())
		Expect(dispatch(ctx, s.Key, set([]string{"disabled"}, true))).To(Succeed())
		got := retrieve(ctx)
		Expect(got.Name).To(Equal("Inlet"))
		Expect(got.Disabled).To(BeTrue())
		Expect(got.Serial).To(Equal(s.Serial))
	})

	It("Should clear an optional field on a remove", func(ctx SpecContext) {
		Expect(dispatch(ctx, s.Key, set([]string{"op_mode"}, slave.OpModeChoice{
			Index: 0,
		}))).To(Succeed())
		Expect(retrieve(ctx).OpMode).ToNot(BeNil())
		Expect(dispatch(ctx, s.Key, slave.NewRemoveAction(slave.RemovePayload{
			Key: "op_mode",
		}))).To(Succeed())
		Expect(retrieve(ctx).OpMode).To(BeNil())
	})

	It("Should set the catalog settings and refuse an invalid bus", func(
		ctx SpecContext,
	) {
		settings := slave.Settings{
			Mode: &slave.CatalogMode{Value: 1, Bus: new(uint8(2))},
		}
		Expect(dispatch(ctx, s.Key, set([]string{"settings"}, settings))).To(Succeed())
		Expect(retrieve(ctx).Settings.Mode.Bus).To(Equal(new(uint8(2))))
		settings.Mode.Bus = new(uint8(3))
		Expect(dispatch(ctx, s.Key, set([]string{"settings"}, settings))).
			To(MatchError(validate.ErrValidation))
		Expect(retrieve(ctx).Settings.Mode.Bus).To(Equal(new(uint8(2))))
	})

	It("Should refuse a remove of a required field", func(ctx SpecContext) {
		Expect(dispatch(ctx, s.Key, slave.NewRemoveAction(slave.RemovePayload{
			Key: "name",
		}))).To(MatchError(validate.ErrValidation))
		Expect(retrieve(ctx).Name).To(Equal(s.Name))
	})

	It("Should refuse an insert or a move into the bindings", func(ctx SpecContext) {
		Expect(dispatch(ctx, s.Key, slave.NewInsertAction(slave.InsertPayload{
			Path:  []string{"read_bindings"},
			Value: map[string]any{"index": 0x6000},
		}))).To(MatchError(validate.ErrValidation))
		Expect(dispatch(ctx, s.Key, slave.NewMoveAction(slave.MovePayload{
			Path: []string{"read_bindings"},
			Key:  "0",
		}))).To(MatchError(validate.ErrValidation))
	})

	It("Should apply none of the actions when one fails", func(ctx SpecContext) {
		Expect(dispatch(
			ctx,
			s.Key,
			set([]string{"identifier"}, "inlet"),
			set([]string{"name"}, ""),
		)).To(MatchError(ContainSubstring("name: required")))
		Expect(retrieve(ctx).Identifier).To(BeEmpty())
	})

	It("Should refuse a binding that is not an entry of the PDOs", func(
		ctx SpecContext,
	) {
		bindings := []slave.ReadBinding{{
			Index:    0x6000,
			SubIndex: 1,
			Samples:  slave.SamplesRaw,
			Channel:  1,
		}}
		Expect(dispatch(ctx, s.Key, set([]string{"read_bindings"}, bindings))).
			To(MatchError(validate.ErrValidation))
	})

	It("Should refuse a path that is not editable", func(ctx SpecContext) {
		Expect(dispatch(ctx, s.Key, set([]string{"key"}, uuid.New().String()))).
			To(MatchError(validate.ErrValidation))
	})

	It("Should refuse a create action", func(ctx SpecContext) {
		Expect(dispatch(
			ctx,
			s.Key,
			slave.NewCreateAction(slave.CreatePayload{Slave: s}),
		)).To(MatchError(validate.ErrValidation))
	})

	It("Should refuse a slave that does not exist", func(ctx SpecContext) {
		Expect(dispatch(ctx, uuid.New(), set([]string{"name"}, "Renamed"))).
			To(MatchError(query.ErrNotFound))
	})
})
