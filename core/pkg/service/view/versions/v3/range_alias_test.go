// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	statusv2 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v3"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("RangeAliasMigration", func() {
	var (
		alias = resource.ID{Type: "range-alias", Key: "alias"}
		task  = resource.ID{Type: resource.TypeTask, Key: "task"}
	)
	migrate := func(ctx SpecContext, where *statusv2.Where) *statusv2.Where {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		view := v3.View{Variant: v3.StatusView{
			Base:  v3.Base{Key: uuid.New(), Name: "Statuses"},
			Where: where,
		}}
		Expect(gorp.WrapWriter[v3.Key, v3.View](db).Set(ctx, view)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "View",
			Migrations: []gorp.Migration{v3.RangeAliasMigration},
		})).To(Succeed())
		var out v3.View
		Expect(gorp.NewRetrieve[v3.Key, v3.View]().
			Where(gorp.MatchKeys[v3.Key, v3.View](view.GorpKey())).
			Entry(&out).
			Exec(ctx, db)).To(Succeed())
		return out.Variant.(v3.StatusView).Where
	}

	It("Should remove each range alias owner at every depth", func(ctx SpecContext) {
		Expect(migrate(ctx, &statusv2.Where{
			Owners: []resource.ID{alias, task},
			Or:     []statusv2.Where{{Owners: []resource.ID{task, alias}}},
			Not:    &statusv2.Where{Owners: []resource.ID{alias, task}},
		})).To(Equal(&statusv2.Where{
			Owners: []resource.ID{task},
			Or:     []statusv2.Where{{Owners: []resource.ID{task}}},
			Not:    &statusv2.Where{Owners: []resource.ID{task}},
		}))
	})

	It("Should drop an owners filter that holds only range aliases", func(
		ctx SpecContext,
	) {
		Expect(migrate(ctx, &statusv2.Where{
			And: []statusv2.Where{{Owners: []resource.ID{alias}}},
		})).To(Equal(&statusv2.Where{And: []statusv2.Where{{}}}))
	})

	It("Should keep a view with no where", func(ctx SpecContext) {
		Expect(migrate(ctx, nil)).To(BeNil())
	})
})
