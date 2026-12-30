// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	statusv2 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
	v4 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("ArcDirectoryMigration", func() {
	It("Should give each Arc folder that a view filters by its new type at every depth",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			task := resource.ID{Type: resource.TypeTask, Key: "task"}
			where := func(t resource.Type) *statusv2.Where {
				owners := []resource.ID{task, {Type: t, Key: "lib"}}
				return &statusv2.Where{
					Owners: owners,
					And:    []statusv2.Where{{Owners: owners}},
					Or:     []statusv2.Where{{Owners: owners}},
					Not:    &statusv2.Where{Owners: owners},
				}
			}
			view := v4.View{Variant: v4.StatusView{
				Base:  v4.Base{Key: uuid.New(), Name: "Statuses"},
				Where: where("arc_directory"),
			}}
			Expect(gorp.WrapWriter[v4.Key, *v4.View](db).Set(ctx, &view)).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "View",
				Migrations: []gorp.Migration{v4.ArcDirectoryMigration},
			})).To(Succeed())
			var out v4.View
			Expect(gorp.BindValue(gorp.NewRetrieve[v4.Key, *v4.View]().
				Where(gorp.MatchKeys[v4.Key, *v4.View](view.GorpKey())), &out).
				Exec(ctx, db)).To(Succeed())
			s, ok := out.Variant.(v4.StatusView)
			Expect(ok).To(BeTrue())
			Expect(s.Where).To(Equal(where(resource.TypeArcFolder)))
		})
})
