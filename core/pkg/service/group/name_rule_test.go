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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Name rule", func() {
	errRefused := errors.New("the rule refuses the name")
	var (
		db  *gorp.DB
		svc *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB: db,
			NameRules: map[resource.Type]group.NameRule{
				resource.TypeChannel: func(name string) (string, error) {
					if strings.Contains(name, "!") {
						return "", errRefused
					}
					return name, nil
				},
			},
		}))
	})
	retrieve := func(ctx SpecContext) []group.Group {
		GinkgoHelper()
		var groups []group.Group
		Expect(svc.NewRetrieve().Entries(&groups).Exec(ctx, db)).To(Succeed())
		return groups
	}

	It("Should refuse a rename that the rule refuses, with no write and no broadcast",
		func(ctx SpecContext) {
			g := group.Group{Name: "Stand", Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			rec := &Recorder[group.Key, group.Action]{}
			DeferCleanup(svc.Actions().OnChange(rec.Record))
			tx := DeferClose(db.OpenTx())
			Expect(svc.NewWriter(tx).Rename(ctx, g.Key, "Stand!")).
				To(MatchError(errRefused))
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(retrieve(ctx)).To(Equal([]group.Group{g}))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

	It("Should return the error of the rule from CheckRename", func(ctx SpecContext) {
		g := group.Group{Name: "Stand", Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		Expect(
			svc.CheckRename(ctx, db, g.Key, "Stand!", nil),
		).To(MatchError(errRefused))
	})

	It("Should return the error of the rule from CreateOrRetrieve and create nothing",
		func(ctx SpecContext) {
			Expect(svc.CreateOrRetrieve(ctx, "Stand!", resource.TypeChannel)).Error().
				To(MatchError(errRefused))
			Expect(retrieve(ctx)).To(BeEmpty())
		})
})
