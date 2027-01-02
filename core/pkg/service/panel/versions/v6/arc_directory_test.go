// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v6 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v6"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("ArcDirectoryTabsMigration", func() {
	It("Should give the Arc folder that a tab shows its new type at every depth", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		folder, log := resourceTab("arc_directory"), resourceTab(resource.TypeLog)
		tree := func(tabs ...v6.Tab) v6.Node {
			return v6.Node{Variant: v6.SplitNode{
				Direction: spatial.DirectionX,
				Size:      0.5,
				First:     v6.Node{Variant: v6.LeafNode{Tabs: []v6.Tab{log}}},
				Last:      v6.Node{Variant: v6.LeafNode{Tabs: tabs}},
			}}
		}
		p := v6.Panel{Key: uuid.New(), Name: "Ops", Root: tree(folder, log)}
		Expect(gorp.WrapWriter[v6.Key, *v6.Panel](db).Set(ctx, &p)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Panel",
			Migrations: []gorp.Migration{v6.ArcDirectoryTabsMigration},
		})).To(Succeed())
		var out v6.Panel
		Expect(gorp.BindValue(gorp.NewRetrieve[v6.Key, *v6.Panel]().
			Where(gorp.MatchKeys[v6.Key, *v6.Panel](p.Key)), &out).
			Exec(ctx, db)).To(Succeed())
		renamed, ok := folder.Variant.(v6.ResourceTab)
		Expect(ok).To(BeTrue())
		renamed.Resource.Type = resource.TypeArcFolder
		Expect(out.Root).To(Equal(tree(v6.Tab{Variant: renamed}, log)))
	})
})
