// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Paths over a stored folder cycle", func() {
	// A v0.62 Core moved a folder with no check of its own chain, so an upgraded store
	// can hold a chain that comes back to a folder it passed.
	It("Should return the path of a folder whose chain comes back to itself", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		first, second := uuid.New(), uuid.New()
		loop := []group.Group{
			{
				Key:    first,
				Name:   "plant",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(second)),
			},
			{
				Key:    second,
				Name:   "rig",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(first)),
			},
		}
		Expect(
			gorp.WrapWriter[group.Key, *group.Group](
				db,
			).Set(ctx, lo.ToSlicePtr(loop)...),
		).
			To(Succeed())
		done := make(chan error, 1)
		go func() {
			_, err := group.Paths(ctx, db, first)
			done <- err
		}()
		Eventually(done).WithTimeout(time.Second).Should(Receive(Succeed()))
	})
})

var _ = Describe("Writes over a stored folder cycle", func() {
	var (
		db            *gorp.DB
		svc           *group.Service
		first, second group.Key
	)

	// within runs f and fails the spec when f does not return in time.
	within := func(f func() error) error {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		var err error
		Eventually(done).WithTimeout(time.Second).Should(Receive(&err))
		return err
	}

	open := func(ctx SpecContext, scope resource.Type) {
		GinkgoHelper()
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		first, second = uuid.New(), uuid.New()
		// The open runs the migrations, which would place the cycle.
		Expect(MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: nameRules,
			DB:        db,
		})).Close()).To(Succeed())
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(
			ctx,
			&group.Group{
				Key:    first,
				Name:   "plant",
				Scope:  scope,
				Parent: new(group.ResourceID(second)),
			},
			&group.Group{
				Key:    second,
				Name:   "rig",
				Scope:  scope,
				Parent: new(group.ResourceID(first)),
			},
		)).To(Succeed())
		svc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: nameRules,
			DB:        db,
		}))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *rack]{
			DB:   db,
			Name: "rack",
		}))
		Expect(gorp.NewCreate[string, *rack]().
			Entry(&rack{Key: "r1"}).
			Exec(ctx, db)).To(Succeed())
	}

	It("Should return no top parent for a folder in the cycle", func(ctx SpecContext) {
		open(ctx, resource.TypeChannel)
		Expect(within(func() error {
			top, err := group.TopParent(ctx, db, first)
			if top != nil {
				return errors.Newf("unexpected top parent %v", *top)
			}
			return err
		})).To(Succeed())
	})

	It("Should move a folder of the cycle to the top", func(ctx SpecContext) {
		open(ctx, resource.TypeChannel)
		Expect(within(func() error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetParent(ctx, nil, first)
			})
		})).To(Succeed())
		Expect(group.TopParent(ctx, db, second)).To(BeNil())
	})

	It("Should move a folder of the cycle under a new top parent", func(
		ctx SpecContext,
	) {
		open(ctx, resource.TypeDevice)
		Expect(within(func() error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetParent(ctx, new(rackID("r1")), first)
			})
		})).To(Succeed())
		Expect(group.TopParent(ctx, db, second)).To(Equal(new(rackID("r1"))))
	})
})
